package hostops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResticRepositoryAddress(t *testing.T) {
	for _, tc := range []struct{ endpoint, bucket, want string }{
		{"https://s3.example.com/", "dr-bucket", "s3:https://s3.example.com/dr-bucket"},
		{"", "backups", "s3:s3.amazonaws.com/backups"},
		{"http://minio:9000", "/seaport/team-a/", "s3:http://minio:9000/seaport/team-a"},
	} {
		got, err := ResticRepository(tc.endpoint, tc.bucket)
		if err != nil || got != tc.want {
			t.Errorf("ResticRepository(%q, %q) = %q, %v; want %q", tc.endpoint, tc.bucket, got, err, tc.want)
		}
	}
	for _, bucket := range []string{"", "  ", "my bucket"} {
		if got, err := ResticRepository("", bucket); err == nil {
			t.Errorf("bucket %q must be rejected, got %q", bucket, got)
		}
	}
}

func TestResticEnvUsesPolicyCredentialsOverHost(t *testing.T) {
	host := []string{
		"PATH=/usr/bin", "RESTIC_REPOSITORY=s3:other/repo", "RESTIC_PASSWORD_FILE=/run/secrets/pw",
		"AWS_ACCESS_KEY_ID=host-key", "AWS_SESSION_TOKEN=host-token",
	}
	joined := func(env []string) string { return "\n" + strings.Join(env, "\n") + "\n" }

	policy := joined(resticEnv(host, BackupRequest{ResticPassword: "pw", S3AccessKey: "AK", S3SecretKey: "SK"}))
	for _, want := range []string{"\nRESTIC_PASSWORD=pw\n", "\nAWS_ACCESS_KEY_ID=AK\n", "\nAWS_SECRET_ACCESS_KEY=SK\n", "\nPATH=/usr/bin\n"} {
		if !strings.Contains(policy, want) {
			t.Errorf("missing %q in %s", want, policy)
		}
	}
	for _, gone := range []string{"RESTIC_REPOSITORY=", "RESTIC_PASSWORD_FILE=", "host-key", "AWS_SESSION_TOKEN="} {
		if strings.Contains(policy, gone) {
			t.Errorf("%q must not reach restic when the policy has its own credentials: %s", gone, policy)
		}
	}

	fallback := joined(resticEnv(host, BackupRequest{}))
	if !strings.Contains(fallback, "RESTIC_PASSWORD_FILE=/run/secrets/pw") || !strings.Contains(fallback, "AWS_ACCESS_KEY_ID=host-key") || strings.Contains(fallback, "RESTIC_REPOSITORY=") {
		t.Errorf("without policy credentials the host ones are used, but never a host repository: %s", fallback)
	}
}

func TestParseResticBackupOutput(t *testing.T) {
	out := `{"message_type":"status","percent_done":0.5}
not json
{"message_type":"error","error":{"message":"permission denied"},"during":"archival","item":"/opt/stacks/x/secret"}
{"message_type":"summary","files_new":3,"total_files_processed":12,"total_bytes_processed":3456,"snapshot_id":"4f3c2a1b9d8e7f60aabbccddeeff00112233445566778899aabbccddeeff0011"}
`
	sum := parseResticBackupOutput(strings.NewReader(out))
	if sum.SnapshotID != "4f3c2a1b9d8e7f60aabbccddeeff00112233445566778899aabbccddeeff0011" || sum.TotalBytesProcessed != 3456 || sum.TotalFilesProcessed != 12 {
		t.Fatalf("summary not parsed: %+v", sum)
	}
	if len(sum.Errors) != 1 || !strings.Contains(sum.Errors[0], "permission denied") {
		t.Fatalf("errors not collected: %+v", sum.Errors)
	}
	if empty := parseResticBackupOutput(strings.NewReader("")); empty.SnapshotID != "" {
		t.Fatalf("no output must mean no snapshot: %+v", empty)
	}
}

// A run must fail, without a snapshot ID, when Restic is missing: reporting success here was the original bug.
func TestRunBackupFailsWithoutRestic(t *testing.T) {
	stackDir := filepath.Join(t.TempDir(), "core", "web")
	if err := os.MkdirAll(stackDir, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	res := RunBackup(context.Background(), BackupRequest{NodeID: "node-1", StackName: "web", StackDir: stackDir, S3Bucket: "bucket", ResticPassword: "pw"})
	if res.OK || res.SnapshotID != "" || !strings.Contains(res.Error, "restic is not installed on node node-1") {
		t.Fatalf("expected a clear failure, got %+v", res)
	}

	res = RunBackup(context.Background(), BackupRequest{StackName: "web", StackDir: stackDir})
	if res.OK || !strings.Contains(res.Error, "nothing to back up") {
		t.Fatalf("a policy with neither bucket nor database must fail: %+v", res)
	}
	res = RunBackup(context.Background(), BackupRequest{StackName: "web", StackDir: filepath.Join(stackDir, "missing"), S3Bucket: "bucket"})
	if res.OK || !strings.Contains(res.Error, "does not exist") {
		t.Fatalf("a missing stack folder must fail: %+v", res)
	}
}
