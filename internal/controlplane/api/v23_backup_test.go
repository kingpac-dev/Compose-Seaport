package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/agent/hostops"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
)

const v23Snapshot = "4f3c2a1b9d8e7f60aabbccddeeff00112233445566778899aabbccddeeff0011"

// v23RunBackup triggers a backup over the API and executes the queued job like a worker would.
func v23RunBackup(t *testing.T, e *v23Env, configID string) (runID string, run map[string]any) {
	t.Helper()
	rec := v22Do(t, e.h, http.MethodPost, "/api/v1/backups/"+configID+"/run", e.tok, nil)
	var out struct {
		RunID string `json:"run_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusAccepted || out.RunID == "" {
		t.Fatalf("trigger backup: %d %s", rec.Code, rec.Body.String())
	}
	var jobID, payload string
	var maxAttempts int
	if err := e.srv.Store.QueryRow(t.Context(), `SELECT id, payload_json, max_attempts FROM job_queue_leases WHERE job_type = 'backup_run' ORDER BY created_at DESC, id DESC LIMIT 1`).Scan(&jobID, &payload, &maxAttempts); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, out.RunID) || maxAttempts != 1 {
		t.Fatalf("unexpected backup job: attempts=%d payload=%s", maxAttempts, payload)
	}
	for _, secret := range []string{"repo-pass-123", "AKIAEXAMPLE", "s3-secret-456", "restic_password", "s3_secret_key"} {
		if strings.Contains(payload, secret) {
			t.Fatalf("queued job carries credentials (%s): %s", secret, payload)
		}
	}
	_ = e.srv.ExecuteJob(t.Context(), &queue.Job{ID: jobID, JobType: "backup_run", Payload: json.RawMessage(payload)})
	runs := v22Do(t, e.h, http.MethodGet, "/api/v1/backups/runs", e.tok, nil)
	var list []map[string]any
	_ = json.Unmarshal(runs.Body.Bytes(), &list)
	for _, r := range list {
		if r["id"] == out.RunID {
			return out.RunID, r
		}
	}
	t.Fatalf("run %s not listed: %s", out.RunID, runs.Body.String())
	return "", nil
}

func v23RestorePlan(t *testing.T, e *v23Env, runID string) map[string]any {
	t.Helper()
	rec := v22Do(t, e.h, http.MethodGet, "/api/v1/backups/runs/"+runID+"/restore-plan", e.tok, nil)
	var plan map[string]any
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &plan) != nil {
		t.Fatalf("restore plan: %d %s", rec.Code, rec.Body.String())
	}
	return plan
}

func TestV23BackupStoresCredentialsAndReportsWhatReallyHappened(t *testing.T) {
	e := newV23Env(t, false)

	create := v22Do(t, e.h, http.MethodPost, "/api/v1/backups/configs", e.tok, map[string]any{
		"stack_id": e.stackID, "schedule_cron": "0 3 * * *", "s3_endpoint": "https://s3.example.com", "s3_bucket": "dr-bucket",
		"db_type": "postgres", "db_service": "db",
		"s3_access_key": "AKIAEXAMPLE", "s3_secret_key": "s3-secret-456", "restic_password": "repo-pass-123",
	})
	var cfg struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(create.Body.Bytes(), &cfg)
	if create.Code != http.StatusCreated || cfg.ID == "" {
		t.Fatalf("create policy: %d %s", create.Code, create.Body.String())
	}
	list := v22Do(t, e.h, http.MethodGet, "/api/v1/backups/configs", e.tok, nil)
	for _, body := range []string{create.Body.String(), list.Body.String()} {
		if strings.Contains(body, "repo-pass-123") || strings.Contains(body, "s3-secret-456") || strings.Contains(body, "AKIAEXAMPLE") {
			t.Fatalf("credentials are write-only but were returned: %s", body)
		}
		if !strings.Contains(body, `"has_restic_password":true`) || !strings.Contains(body, `"has_s3_credentials":true`) {
			t.Fatalf("policy must report that credentials are stored: %s", body)
		}
	}
	var accessEnc, secretEnc, passwordEnc string
	_ = e.srv.Store.QueryRow(t.Context(), `SELECT s3_access_key_enc, s3_secret_key_enc, restic_password_enc FROM backup_config_secrets WHERE config_id = ?`, cfg.ID).Scan(&accessEnc, &secretEnc, &passwordEnc)
	for _, sealed := range []string{accessEnc, secretEnc, passwordEnc} {
		if !strings.HasPrefix(sealed, "gcm:") {
			t.Fatalf("credentials must be sealed at rest, got %q", sealed)
		}
	}
	if rec := v22Do(t, e.h, http.MethodPost, "/api/v1/backups/configs", e.tok, map[string]any{"stack_id": e.stackID, "s3_bucket": "b", "s3_access_key": "only-one-half"}); rec.Code != http.StatusInternalServerError && rec.Code != http.StatusBadRequest {
		t.Fatalf("half an S3 key pair must be rejected: %d %s", rec.Code, rec.Body.String())
	}

	// 1. The node reports a real snapshot: the run shows it and the runbook is built from what was stored.
	var got hostops.BackupRequest
	e.srv.LocalAgent.Backup = func(_ context.Context, req hostops.BackupRequest) hostops.BackupResult {
		got = req
		return hostops.BackupResult{
			OK: true, SnapshotID: v23Snapshot, SizeBytes: 4096, Files: 3, Repository: "s3:https://s3.example.com/dr-bucket",
			DBType: "postgres", DBContainer: "prod-web-db-1", DBUser: "app",
			Paths: []string{req.StackDir, req.DumpDir},
			Dumps: []hostops.DumpFile{
				{Path: req.DumpDir + "/postgres-globals.sql", Kind: "globals"},
				{Path: req.DumpDir + "/postgres-app.dump", Kind: "database", Database: "app"},
			},
			SkippedVolumes: []string{"prod-web_uploads"},
			Messages:       []string{"dumped 1 PostgreSQL database(s)", "snapshot 4f3c2a1b saved"},
		}
	}
	runID, run := v23RunBackup(t, e, cfg.ID)
	if got.ResticPassword != "repo-pass-123" || got.S3AccessKey != "AKIAEXAMPLE" || got.S3SecretKey != "s3-secret-456" {
		t.Fatalf("the node must receive the decrypted credentials: %+v", got)
	}
	if got.StackName != "prod-web" || got.DBService != "db" || !strings.HasSuffix(strings.ReplaceAll(got.StackDir, "\\", "/"), "/core/prod-web") ||
		!strings.HasSuffix(strings.ReplaceAll(got.DumpDir, "\\", "/"), "/.backups/core/prod-web") {
		t.Fatalf("the agent must derive the folders from the stack's names: %+v", got)
	}
	if run["status"] != "completed" || run["snapshot_id"] != v23Snapshot || run["size_bytes"] != float64(4096) {
		t.Fatalf("run must show the real snapshot: %+v", run)
	}
	plan := v23RestorePlan(t, e, runID)
	if plan["restorable"] != true {
		t.Fatalf("plan must be restorable: %+v", plan)
	}
	script := plan["env_setup_cmd"].(string) + "\n" + plan["restic_restore_cmd"].(string) + "\n" + plan["db_restore_cmd"].(string) + "\n" + plan["verify_cmd"].(string)
	target := plan["restore_target_dir"].(string)
	for _, want := range []string{
		"RESTIC_PASSWORD=", "AWS_SECRET_ACCESS_KEY=",
		"restic -r s3:https://s3.example.com/dr-bucket restore " + v23Snapshot + " --target " + target,
		"docker exec -i prod-web-db-1 psql -U app -d postgres < " + target,
		"docker exec -i prod-web-db-1 pg_restore -U app --clean --if-exists --create -d postgres < " + target,
		"/.backups/core/prod-web/postgres-app.dump",
		"/core/prod-web",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("runbook lacks %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "repo-pass-123") || strings.Contains(script, "s3-secret-456") {
		t.Fatalf("runbook must not print stored credentials:\n%s", script)
	}
	if note, _ := plan["note"].(string); !strings.Contains(note, "prod-web_uploads") {
		t.Fatalf("runbook must name what the snapshot does not contain: %q", note)
	}

	// 2. A failure is a failure: no snapshot ID, and secrets in the node's error text are masked.
	e.srv.LocalAgent.Backup = func(context.Context, hostops.BackupRequest) hostops.BackupResult {
		return hostops.BackupResult{Error: "restic backup failed: bad credentials repo-pass-123", Messages: []string{}}
	}
	failedID, failed := v23RunBackup(t, e, cfg.ID)
	if failed["status"] != "failed" || failed["snapshot_id"] != "" || strings.Contains(failed["message"].(string), "repo-pass-123") || !strings.Contains(failed["message"].(string), "restic backup failed") {
		t.Fatalf("failed run must be reported as failed without leaking secrets: %+v", failed)
	}
	if plan := v23RestorePlan(t, e, failedID); plan["restorable"] != false || plan["restic_restore_cmd"] != "" {
		t.Fatalf("a run without a snapshot has no restore commands: %+v", plan)
	}

	// 3. The real routine on a node without restic must fail too (this used to be recorded as completed).
	e.srv.LocalAgent.Backup = nil
	t.Setenv("PATH", t.TempDir())
	_, noRestic := v23RunBackup(t, e, cfg.ID)
	if noRestic["status"] != "failed" || noRestic["snapshot_id"] != "" {
		t.Fatalf("a node without restic must not report a snapshot: %+v", noRestic)
	}

	// 4. Runs recorded before this fix carry placeholder IDs; they are not offered as restorable.
	legacy := db.NewID()
	if _, err := e.srv.Store.Exec(t.Context(), `INSERT INTO backup_runs (id, config_id, kind, status, snapshot_id, message, created_at) VALUES (?, ?, 'scheduled', 'completed', 'cron-1a2b3c4d', 'old', ?)`, legacy, cfg.ID, db.NowMillis()); err != nil {
		t.Fatal(err)
	}
	if plan := v23RestorePlan(t, e, legacy); plan["restorable"] != false {
		t.Fatalf("placeholder snapshot IDs are not restorable: %+v", plan)
	}

	// 5. Credentials of an existing policy can be replaced or cleared, by members of the stack's organization only.
	credsPath := "/api/v1/backups/configs/" + cfg.ID + "/credentials"
	if rec := v22Do(t, e.h, http.MethodPut, credsPath, e.otherTok, map[string]any{"restic_password": "stolen"}); rec.Code != http.StatusForbidden {
		t.Fatalf("another organization changed backup credentials: %d", rec.Code)
	}
	if rec := v22Do(t, e.h, http.MethodPut, credsPath, e.tok, map[string]any{"restic_password": "new-repo-pass"}); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"has_s3_credentials":true`) {
		t.Fatalf("replace password must keep the S3 keys: %d %s", rec.Code, rec.Body.String())
	}
	e.srv.LocalAgent.Backup = func(_ context.Context, req hostops.BackupRequest) hostops.BackupResult {
		got = req
		return hostops.BackupResult{OK: true, SnapshotID: v23Snapshot, Messages: []string{}}
	}
	if v23RunBackup(t, e, cfg.ID); got.ResticPassword != "new-repo-pass" || got.S3AccessKey != "AKIAEXAMPLE" {
		t.Fatalf("updated credentials not used: %+v", got)
	}
	if rec := v22Do(t, e.h, http.MethodPut, credsPath, e.tok, map[string]any{"clear": true}); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"has_restic_password":false`) {
		t.Fatalf("clear credentials: %d %s", rec.Code, rec.Body.String())
	}
}
