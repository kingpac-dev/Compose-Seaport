package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/agent/hostops"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// backupCredentials are write-only: the API accepts them, stores them sealed and only reports whether they exist.
type backupCredentials struct {
	S3AccessKey    string `json:"s3_access_key"`
	S3SecretKey    string `json:"s3_secret_key"`
	ResticPassword string `json:"restic_password"`
}

// saveBackupCredentials seals and stores the given credentials. Blank fields keep what is already stored.
func (s *Server) saveBackupCredentials(ctx context.Context, configID string, in backupCredentials) error {
	if in.S3AccessKey == "" && in.S3SecretKey == "" && in.ResticPassword == "" {
		return nil
	}
	if (in.S3AccessKey == "") != (in.S3SecretKey == "") {
		return fmt.Errorf("the S3 access key and secret key must be given together")
	}
	var accessEnc, secretEnc, passwordEnc string
	err := s.Store.QueryRow(ctx, `SELECT s3_access_key_enc, s3_secret_key_enc, restic_password_enc FROM backup_config_secrets WHERE config_id = ?`, configID).
		Scan(&accessEnc, &secretEnc, &passwordEnc)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	seal := func(plain string, target *string) error {
		if plain == "" {
			return nil
		}
		s.Vault.Redactor().Add(plain)
		sealed, serr := s.Vault.SealString(plain)
		if serr != nil {
			return fmt.Errorf("seal backup credentials: %w", serr)
		}
		*target = sealed
		return nil
	}
	if err := errors.Join(seal(in.S3AccessKey, &accessEnc), seal(in.S3SecretKey, &secretEnc), seal(in.ResticPassword, &passwordEnc)); err != nil {
		return err
	}
	_, err = s.Store.Exec(ctx,
		`INSERT INTO backup_config_secrets (config_id, s3_access_key_enc, s3_secret_key_enc, restic_password_enc, updated_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(config_id) DO UPDATE SET s3_access_key_enc = excluded.s3_access_key_enc, s3_secret_key_enc = excluded.s3_secret_key_enc,
		   restic_password_enc = excluded.restic_password_enc, updated_at = excluded.updated_at`,
		configID, accessEnc, secretEnc, passwordEnc, db.NowMillis(),
	)
	return err
}

// loadBackupCredentials decrypts the stored credentials of a backup policy for one run.
func (s *Server) loadBackupCredentials(ctx context.Context, configID string) (backupCredentials, error) {
	var out backupCredentials
	var accessEnc, secretEnc, passwordEnc string
	err := s.Store.QueryRow(ctx, `SELECT s3_access_key_enc, s3_secret_key_enc, restic_password_enc FROM backup_config_secrets WHERE config_id = ?`, configID).
		Scan(&accessEnc, &secretEnc, &passwordEnc)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	open := func(sealed string, target *string) error {
		if sealed == "" {
			return nil
		}
		plain, oerr := s.Vault.OpenString(sealed)
		if oerr != nil {
			return fmt.Errorf("decrypt backup credentials: %w", oerr)
		}
		s.Vault.Redactor().Add(plain)
		*target = plain
		return nil
	}
	if err := errors.Join(open(accessEnc, &out.S3AccessKey), open(secretEnc, &out.S3SecretKey), open(passwordEnc, &out.ResticPassword)); err != nil {
		return backupCredentials{}, err
	}
	return out, nil
}

func (s *Server) backupCredentialFlags(ctx context.Context, configID string) (hasS3, hasPassword bool) {
	var accessEnc, passwordEnc string
	if err := s.Store.QueryRow(ctx, `SELECT s3_access_key_enc, restic_password_enc FROM backup_config_secrets WHERE config_id = ?`, configID).Scan(&accessEnc, &passwordEnc); err != nil {
		return false, false
	}
	return accessEnc != "", passwordEnc != ""
}

// handleUpdateBackupCredentials sets, replaces or clears the credentials of an existing backup policy.
func (s *Server) handleUpdateBackupCredentials(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	configID := r.PathValue("id")
	var stackID string
	if err := s.Store.QueryRow(r.Context(), `SELECT stack_id FROM backup_configs WHERE id = ?`, configID).Scan(&stackID); err != nil {
		writeError(w, http.StatusNotFound, "backup config not found")
		return
	}
	ok, orgID, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, stackID, "write")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var req struct {
		backupCredentials
		Clear bool `json:"clear"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Clear {
		if _, err := s.Store.Exec(r.Context(), `DELETE FROM backup_config_secrets WHERE config_id = ?`, configID); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if err := s.saveBackupCredentials(r.Context(), configID, req.backupCredentials); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "backup.credentials", ResourceType: "backup_config", ResourceID: configID,
	})
	hasS3, hasPassword := s.backupCredentialFlags(r.Context(), configID)
	writeJSON(w, http.StatusOK, map[string]any{"id": configID, "has_s3_credentials": hasS3, "has_restic_password": hasPassword})
}

// enqueueBackupRun records a run and queues it. The job only carries identifiers: credentials are read and
// decrypted when the job executes, so they never rest in the queue table. A failed run is not repeated
// automatically, because every attempt may already have written a snapshot.
func (s *Server) enqueueBackupRun(ctx context.Context, configID string, st *types.Stack, kind string) (string, error) {
	nodeID := st.NodeID
	if nodeID == "" {
		nodeID = "local-node"
	}
	runID := db.NewID()
	if _, err := s.Store.Exec(ctx,
		`INSERT INTO backup_runs (id, config_id, kind, status, snapshot_id, message, created_at) VALUES (?, ?, ?, 'queued', '', 'Waiting for the node to start the backup', ?)`,
		runID, configID, kind, db.NowMillis(),
	); err != nil {
		return "", err
	}
	if _, err := s.Queue.Enqueue(ctx, queue.EnqueueRequest{
		ServerPartition: nodeID,
		ServiceFIFOKey:  nodeID + ":backup:" + st.ID,
		JobType:         "backup_run",
		Payload:         map[string]string{"run_id": runID, "config_id": configID},
		MaxAttempts:     1,
	}); err != nil {
		_, _ = s.Store.Exec(ctx, `UPDATE backup_runs SET status = 'failed', message = ? WHERE id = ?`, "could not queue the backup: "+err.Error(), runID)
		return "", err
	}
	return runID, nil
}

// backupRunTimeout bounds one backup run, including the upload of a first full snapshot.
const backupRunTimeout = 2 * time.Hour

func (s *Server) executeBackupJob(ctx context.Context, job *queue.Job) error {
	var p struct {
		RunID    string `json:"run_id"`
		ConfigID string `json:"config_id"`
	}
	_ = json.Unmarshal(job.Payload, &p)
	if p.RunID == "" {
		return nil
	}
	start := db.NowMillis()
	finish := func(res hostops.BackupResult) error {
		status, msg := "completed", strings.Join(res.Messages, "; ")
		var runErr error
		if !res.OK {
			status = "failed"
			if msg != "" {
				msg = res.Error + " | " + msg
			} else {
				msg = res.Error
			}
			runErr = errors.New(s.Vault.Redactor().Redact(res.Error))
		}
		msg = s.Vault.Redactor().Redact(msg)
		if len(msg) > 4000 {
			msg = msg[:4000]
		}
		_, _ = s.Store.Exec(ctx,
			`UPDATE backup_runs SET status = ?, snapshot_id = ?, size_bytes = ?, duration_ms = ?, message = ? WHERE id = ?`,
			status, res.SnapshotID, res.SizeBytes, db.NowMillis()-start, msg, p.RunID,
		)
		if details, merr := json.Marshal(res); merr == nil {
			_, _ = s.Store.Exec(ctx,
				`INSERT INTO backup_run_details (run_id, details_json, created_at) VALUES (?, ?, ?)
				 ON CONFLICT(run_id) DO UPDATE SET details_json = excluded.details_json`,
				p.RunID, s.Vault.Redactor().Redact(string(details)), db.NowMillis(),
			)
		}
		return runErr
	}
	fail := func(format string, args ...any) error {
		return finish(hostops.BackupResult{Error: fmt.Sprintf(format, args...)})
	}

	var stackID, dbType, dbService, s3Endpoint, s3Bucket string
	if err := s.Store.QueryRow(ctx, `SELECT stack_id, db_type, db_service, COALESCE(s3_endpoint, ''), s3_bucket FROM backup_configs WHERE id = ?`, p.ConfigID).
		Scan(&stackID, &dbType, &dbService, &s3Endpoint, &s3Bucket); err != nil {
		return fail("backup policy no longer exists")
	}
	st, err := s.Store.GetStack(ctx, stackID)
	if err != nil {
		return fail("stack no longer exists")
	}
	creds, err := s.loadBackupCredentials(ctx, p.ConfigID)
	if err != nil {
		return fail("%v", err)
	}
	_, _ = s.Store.Exec(ctx, `UPDATE backup_runs SET status = 'running', message = 'Backup is running on the node' WHERE id = ?`, p.RunID)

	runCtx, cancel := context.WithTimeout(ctx, backupRunTimeout)
	defer cancel()
	var res hostops.BackupResult
	err = s.callAgent(runCtx, st.NodeID, "backup.snapshot", map[string]any{
		"run_id":          p.RunID,
		"node_id":         st.NodeID,
		"stack_name":      st.Name,
		"project_slug":    st.ProjectSlug,
		"db_type":         dbType,
		"db_service":      dbService,
		"s3_endpoint":     s3Endpoint,
		"s3_bucket":       s3Bucket,
		"s3_access_key":   creds.S3AccessKey,
		"s3_secret_key":   creds.S3SecretKey,
		"restic_password": creds.ResticPassword,
	}, &res)
	if err != nil {
		if strings.Contains(err.Error(), "unknown agent rpc method") {
			return fail("the agent on node %s is too old to run backups; upgrade it to the current release", st.NodeID)
		}
		return fail("backup did not finish on node %s: %v", st.NodeID, err)
	}
	return finish(res)
}

var resticSnapshotIDPattern = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

// restoredPath returns where Restic puts an absolute path below a restore target.
func restoredPath(target, original string) string {
	p := filepath.ToSlash(original)
	if len(p) >= 2 && p[1] == ':' {
		p = "/" + p[:1] + p[2:]
	}
	return target + "/" + strings.TrimLeft(p, "/")
}

func (s *Server) handleBackupRestorePlan(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	runID := r.PathValue("id")
	var stackID, stackName, projectSlug, diskPath, snapshotID, s3Endpoint, s3Bucket, dbType, dbService, status string
	err := s.Store.QueryRow(r.Context(),
		`SELECT bc.stack_id, st.name, st.project_slug, st.disk_path, br.snapshot_id, bc.s3_endpoint, bc.s3_bucket, bc.db_type, bc.db_service, br.status
		 FROM backup_runs br
		 JOIN backup_configs bc ON bc.id = br.config_id
		 JOIN stacks st ON st.id = bc.stack_id
		 WHERE br.id = ?`,
		runID,
	).Scan(&stackID, &stackName, &projectSlug, &diskPath, &snapshotID, &s3Endpoint, &s3Bucket, &dbType, &dbService, &status)
	if err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "backup run not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ok, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, stackID, "read")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var details hostops.BackupResult
	var detailsJSON string
	if s.Store.QueryRow(r.Context(), `SELECT details_json FROM backup_run_details WHERE run_id = ?`, runID).Scan(&detailsJSON) == nil {
		_ = json.Unmarshal([]byte(detailsJSON), &details)
	}
	if diskPath == "" {
		diskPath = filepath.Join(s.Cfg.StacksDir, projectSlug, stackName)
	}
	resp := map[string]any{
		"run_id": runID, "stack_id": stackID, "stack_name": stackName, "status": status,
		"db_type": dbType, "db_service": dbService, "snapshot_id": "", "restorable": false,
		"restore_target_dir": "", "env_setup_cmd": "", "restic_restore_cmd": "", "db_restore_cmd": "", "verify_cmd": "",
	}
	snapshotID = strings.TrimSpace(snapshotID)
	// Runs recorded before real snapshot IDs were stored carry placeholders such as "snap-1a2b3c4d".
	if !resticSnapshotIDPattern.MatchString(snapshotID) {
		resp["note"] = "This run did not store a snapshot, so there is nothing to restore from it. Pick a run that shows a snapshot ID."
		if details.LocalDumpDir != "" {
			resp["note"] = fmt.Sprintf("This run stored no snapshot. Its database dump was kept on the node in %s.", details.LocalDumpDir)
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}
	repo := details.Repository
	if repo == "" {
		if repo, err = hostops.ResticRepository(s3Endpoint, s3Bucket); err != nil {
			repo = "<repository>"
		}
	}
	target := "/tmp/seaport-restore-" + stackName
	if len(runID) >= 8 {
		target += "-" + runID[:8]
	}
	stackFiles := restoredPath(target, diskPath)
	dumpDir := restoredPath(target, filepath.Join(filepath.Dir(filepath.Dir(diskPath)), ".backups", projectSlug, stackName))
	container := details.DBContainer
	if container == "" {
		container = dbService
	}
	if container == "" {
		container = "<database-container>"
	}

	var steps []string
	steps = append(steps,
		fmt.Sprintf("# Stack files (compose file, .env, folders next to them) are restored to %s", stackFiles),
		fmt.Sprintf("# Compare them with %s and copy what you need; nothing is overwritten automatically.", diskPath),
	)
	dbUser := details.DBUser
	switch strings.ToLower(dbType) {
	case "postgres", "postgresql":
		if dbUser == "" {
			dbUser = "<database-user>"
		}
		steps = append(steps, "# Stop the application containers first so nothing writes during the restore; keep the database running.")
		var databases []hostops.DumpFile
		for _, d := range details.Dumps {
			switch d.Kind {
			case "globals":
				steps = append(steps, fmt.Sprintf("docker exec -i %s psql -U %s -d postgres < %s", container, dbUser, restoredPath(target, d.Path)))
			case "database":
				databases = append(databases, d)
			}
		}
		if len(details.Dumps) == 0 {
			steps = append(steps, fmt.Sprintf("docker exec -i %s pg_restore -U %s --clean --if-exists --create -d postgres < %s/postgres-<database>.dump", container, dbUser, dumpDir))
		}
		for _, d := range databases {
			if d.Database == "postgres" {
				// The maintenance database cannot be dropped while connected to it.
				steps = append(steps, fmt.Sprintf("docker exec -i %s pg_restore -U %s --clean --if-exists -d postgres < %s", container, dbUser, restoredPath(target, d.Path)))
				continue
			}
			steps = append(steps, fmt.Sprintf("docker exec -i %s pg_restore -U %s --clean --if-exists --create -d postgres < %s", container, dbUser, restoredPath(target, d.Path)))
		}
	case "mariadb", "mysql":
		client, rootVar, userVar := "mariadb", "MARIADB_ROOT_PASSWORD", "MARIADB_PASSWORD"
		if strings.EqualFold(dbType, "mysql") {
			client, rootVar, userVar = "mysql", "MYSQL_ROOT_PASSWORD", "MYSQL_PASSWORD"
		}
		login := fmt.Sprintf(`-u root -p"$%s"`, rootVar)
		if dbUser != "" && dbUser != "root" {
			login = fmt.Sprintf(`-u %s -p"$%s"`, dbUser, userVar)
		}
		file := dumpDir + "/mysql-all-databases.sql"
		if len(details.Dumps) > 0 {
			file = restoredPath(target, details.Dumps[0].Path)
		}
		steps = append(steps,
			"# The password variable below is read inside the container.",
			fmt.Sprintf("docker exec -i %s sh -c 'exec %s %s' < %s", container, client, login, file),
		)
	case "mongodb", "mongo":
		file := dumpDir + "/mongodb.archive.gz"
		if len(details.Dumps) > 0 {
			file = restoredPath(target, details.Dumps[0].Path)
		}
		if len(details.Dumps) > 0 && dbUser == "" {
			steps = append(steps, fmt.Sprintf("docker exec -i %s mongorestore --archive --gzip --drop < %s", container, file))
		} else {
			steps = append(steps,
				"# The credential variables below are read inside the container.",
				fmt.Sprintf(`docker exec -i %s sh -c 'exec mongorestore --archive --gzip --drop -u "$MONGO_INITDB_ROOT_USERNAME" -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin' < %s`, container, file),
			)
		}
	}
	note := "The snapshot is restored into a separate folder first, so running data is never overwritten automatically. Named Docker volumes are not part of a snapshot."
	if len(details.SkippedVolumes) > 0 {
		note += " Not included in this snapshot: " + strings.Join(details.SkippedVolumes, ", ") + "."
	}
	if status != "completed" && status != "success" {
		note = "This run did not finish cleanly, so the snapshot may be incomplete. " + note
	}
	resp["restorable"] = true
	resp["snapshot_id"] = snapshotID
	resp["restore_target_dir"] = target
	resp["env_setup_cmd"] = "export RESTIC_PASSWORD='<repository password>' AWS_ACCESS_KEY_ID='<S3 access key>' AWS_SECRET_ACCESS_KEY='<S3 secret key>'"
	resp["restic_restore_cmd"] = fmt.Sprintf("restic -r %s restore %s --target %s", repo, snapshotID, target)
	resp["db_restore_cmd"] = strings.Join(steps, "\n")
	resp["verify_cmd"] = fmt.Sprintf("restic -r %s snapshots %s && ls -la %s", repo, snapshotID, stackFiles)
	resp["note"] = note
	writeJSON(w, http.StatusOK, resp)
}
