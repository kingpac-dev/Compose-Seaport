package hostops

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The tests in this file prove that a backup can really be restored. They start database containers, so they
// only run with SEAPORT_DOCKER_TESTS=1 on a machine that has both docker and restic (the Compose Seaport images
// do). Every container carries a unique name and is removed afterwards.

func requireBackupTools(t *testing.T) {
	t.Helper()
	if os.Getenv("SEAPORT_DOCKER_TESTS") != "1" {
		t.Skip("set SEAPORT_DOCKER_TESTS=1 to run backup tests against real databases")
	}
	if _, err := exec.LookPath("restic"); err != nil {
		t.Skip("restic is not installed")
	}
	if out, err := exec.Command("docker", "version", "--format", "{{.Server.Version}}").CombinedOutput(); err != nil {
		t.Skipf("docker engine not reachable: %v %s", err, out)
	}
}

func dockerTry(stdin string, args ...string) (string, error) {
	cmd := exec.Command("docker", args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func dockerMust(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	out, err := dockerTry(stdin, args...)
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func testProject(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "sptest-" + hex.EncodeToString(b)
}

// startDB starts a database container labelled like a Compose service of the given project.
func startDB(t *testing.T, project, image string, env ...string) string {
	t.Helper()
	name := project + "-db-1"
	args := []string{"run", "-d", "--name", name, "--label", "com.docker.compose.project=" + project, "--label", "com.docker.compose.service=db"}
	for _, kv := range env {
		args = append(args, "-e", kv)
	}
	dockerMust(t, "", append(args, image)...)
	t.Cleanup(func() { _, _ = dockerTry("", "rm", "-f", "-v", name) })
	return name
}

// waitReady waits until a probe succeeds three times in a row: database images restart once while initializing.
func waitReady(t *testing.T, args ...string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	streak := 0
	var last string
	for time.Now().Before(deadline) {
		out, err := dockerTry("", args...)
		if err == nil {
			if streak++; streak >= 3 {
				return
			}
		} else {
			streak, last = 0, out
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("database did not become ready: %s", last)
}

type backupFixture struct {
	req      BackupRequest
	repo     string
	password string
}

func newBackupFixture(t *testing.T, project, dbType string) backupFixture {
	t.Helper()
	root := t.TempDir()
	stackDir := filepath.Join(root, "stacks", "core", project)
	if err := os.MkdirAll(stackDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stackDir, "compose.yaml"), []byte("services:\n  db:\n    image: example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return backupFixture{
		req: BackupRequest{
			RunID: "run-" + project, NodeID: "node-test", StackName: project, StackDir: stackDir,
			DumpDir: filepath.Join(root, "stacks", ".backups", "core", project), DBType: dbType, DBService: "db", ResticPassword: "repo-pass",
		},
		repo:     filepath.Join(root, "repo"),
		password: "repo-pass",
	}
}

var fullSnapshotID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// backupAndRestoreFiles runs a backup, checks its report and restores the snapshot into a fresh folder.
func backupAndRestoreFiles(t *testing.T, fx backupFixture) (BackupResult, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res := runBackup(ctx, fx.req, fx.repo)
	if !res.OK || !fullSnapshotID.MatchString(res.SnapshotID) || res.SizeBytes <= 0 || len(res.Dumps) == 0 {
		t.Fatalf("backup must succeed with a real snapshot and a dump: %+v", res)
	}
	if _, err := os.Stat(fx.req.DumpDir); !os.IsNotExist(err) {
		t.Fatalf("the plaintext dump must not stay on disk after a successful snapshot: %v", err)
	}

	// A wrong password must fail and must never create a second repository.
	wrong := fx.req
	wrong.ResticPassword = "not-the-password"
	if bad := runBackup(ctx, wrong, fx.repo); bad.OK || bad.SnapshotID != "" || !strings.Contains(bad.Error, "does not open") {
		t.Fatalf("wrong repository password must fail clearly: %+v", bad)
	}

	target := filepath.Join(t.TempDir(), "restore")
	cmd := exec.Command("restic", "-r", fx.repo, "restore", res.SnapshotID, "--target", target)
	cmd.Env = append(os.Environ(), "RESTIC_PASSWORD="+fx.password)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restic restore: %v\n%s", err, out)
	}
	compose, err := os.ReadFile(filepath.Join(target, fx.req.StackDir, "compose.yaml"))
	if err != nil || !bytes.Contains(compose, []byte("image: example")) {
		t.Fatalf("stack files missing from the snapshot: %v %q", err, compose)
	}
	for _, d := range res.Dumps {
		if info, err := os.Stat(filepath.Join(target, d.Path)); err != nil || info.Size() != d.Bytes || d.Bytes == 0 {
			t.Fatalf("dump %s missing from the snapshot or empty: %v", d.Path, err)
		}
	}
	return res, target
}

// restoreInto feeds a restored dump file to a command inside a container, as the restore runbook does.
func restoreInto(t *testing.T, file string, args ...string) string {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cmd := exec.Command("docker", args...)
	cmd.Stdin = f
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s < %s: %v\n%s", strings.Join(args, " "), file, err, out)
	}
	return string(out)
}

func TestDockerBackupRestorePostgres(t *testing.T) {
	requireBackupTools(t)
	t.Parallel()
	project := testProject(t)
	src := startDB(t, project, "postgres:16", "POSTGRES_USER=app", "POSTGRES_PASSWORD=s3cr3t", "POSTGRES_DB=shop")
	dst := startDB(t, project+"-restored", "postgres:16", "POSTGRES_USER=app", "POSTGRES_PASSWORD=other")
	for _, c := range []string{src, dst} {
		waitReady(t, "exec", c, "psql", "-U", "app", "-d", "postgres", "-c", "SELECT 1")
	}
	dockerMust(t, "", "exec", src, "psql", "-U", "app", "-d", "shop", "-v", "ON_ERROR_STOP=1", "-c",
		"CREATE TABLE orders(id int primary key, note text); INSERT INTO orders VALUES (1,'first'),(2,'second'); CREATE ROLE reporter LOGIN;")
	dockerMust(t, "", "exec", src, "psql", "-U", "app", "-d", "shop", "-c", "CREATE DATABASE extra")
	dockerMust(t, "", "exec", src, "psql", "-U", "app", "-d", "extra", "-c", "CREATE TABLE t(v text); INSERT INTO t VALUES ('extra-row')")

	fx := newBackupFixture(t, project, "postgres")
	// A container of another stack can never be picked, even by its exact name.
	if got, err := resolveProjectContainer(context.Background(), project, dst); err == nil {
		t.Fatalf("selected a container of another project: %s", got)
	}
	res, target := backupAndRestoreFiles(t, fx)
	if res.DBContainer != src || res.DBUser != "app" {
		t.Fatalf("wrong database container or user: %+v", res)
	}
	dumped := map[string]bool{}
	for _, d := range res.Dumps {
		dumped[d.Kind+":"+d.Database] = true
	}
	for _, want := range []string{"database:shop", "database:extra", "globals:"} {
		if !dumped[want] {
			t.Fatalf("missing dump %s in %+v", want, res.Dumps)
		}
	}

	// Restore into an empty server with the commands the runbook prints.
	for _, d := range res.Dumps {
		file := filepath.Join(target, d.Path)
		switch {
		case d.Kind == "globals":
			restoreInto(t, file, "exec", "-i", dst, "psql", "-U", "app", "-d", "postgres")
		case d.Database == "postgres":
			restoreInto(t, file, "exec", "-i", dst, "pg_restore", "-U", "app", "--clean", "--if-exists", "-d", "postgres")
		default:
			restoreInto(t, file, "exec", "-i", dst, "pg_restore", "-U", "app", "--clean", "--if-exists", "--create", "-d", "postgres")
		}
	}
	if got := dockerMust(t, "", "exec", dst, "psql", "-U", "app", "-d", "shop", "-At", "-c", "SELECT note FROM orders ORDER BY id"); got != "first\nsecond" {
		t.Fatalf("restored rows differ: %q", got)
	}
	if got := dockerMust(t, "", "exec", dst, "psql", "-U", "app", "-d", "extra", "-At", "-c", "SELECT v FROM t"); got != "extra-row" {
		t.Fatalf("second database not restored: %q", got)
	}
	if got := dockerMust(t, "", "exec", dst, "psql", "-U", "app", "-d", "postgres", "-At", "-c", "SELECT count(*) FROM pg_roles WHERE rolname = 'reporter'"); got != "1" {
		t.Fatalf("roles not restored: %q", got)
	}
}

func TestDockerBackupRestoreMariaDB(t *testing.T) {
	requireBackupTools(t)
	t.Parallel()
	project := testProject(t)
	src := startDB(t, project, "mariadb:11", "MARIADB_ROOT_PASSWORD=rootpw", "MARIADB_DATABASE=shop", "MARIADB_USER=app", "MARIADB_PASSWORD=apppw")
	dst := startDB(t, project+"-restored", "mariadb:11", "MARIADB_ROOT_PASSWORD=rootpw")
	appOnly := startDB(t, project+"-apponly", "mariadb:11", "MARIADB_RANDOM_ROOT_PASSWORD=1", "MARIADB_DATABASE=shop", "MARIADB_USER=app", "MARIADB_PASSWORD=apppw")
	for _, c := range []string{src, dst} {
		waitReady(t, "exec", c, "mariadb", "-uroot", "-prootpw", "-e", "SELECT 1")
	}
	waitReady(t, "exec", appOnly, "mariadb", "-uapp", "-papppw", "shop", "-e", "SELECT 1")
	seed := "CREATE TABLE orders(id int primary key, note varchar(20)); INSERT INTO orders VALUES (1,'first'),(2,'second');"
	dockerMust(t, "", "exec", src, "mariadb", "-uroot", "-prootpw", "shop", "-e", seed)
	dockerMust(t, "", "exec", appOnly, "mariadb", "-uapp", "-papppw", "shop", "-e", seed)

	fx := newBackupFixture(t, project, "mariadb")
	res, target := backupAndRestoreFiles(t, fx)
	if res.DBUser != "root" || res.Dumps[0].Kind != "all-databases" {
		t.Fatalf("expected a full dump as root: %+v", res)
	}
	restoreInto(t, filepath.Join(target, res.Dumps[0].Path), "exec", "-i", dst, "sh", "-c", `exec mariadb -u root -p"$MARIADB_ROOT_PASSWORD"`)
	if got := dockerMust(t, "", "exec", dst, "mariadb", "-uroot", "-prootpw", "-N", "-B", "shop", "-e", "SELECT note FROM orders ORDER BY id"); got != "first\nsecond" {
		t.Fatalf("restored rows differ: %q", got)
	}

	// Without a known root password the application user's database is dumped instead.
	fxApp := newBackupFixture(t, project+"-apponly", "mariadb")
	resApp, targetApp := backupAndRestoreFiles(t, fxApp)
	if resApp.DBUser != "app" || resApp.Dumps[0].Database != "shop" {
		t.Fatalf("expected the application database as user app: %+v", resApp)
	}
	sqlDump, _ := os.ReadFile(filepath.Join(targetApp, resApp.Dumps[0].Path))
	if !bytes.Contains(sqlDump, []byte("'second'")) {
		t.Fatalf("application dump lacks the data")
	}
}

func TestDockerBackupRestoreMongoDB(t *testing.T) {
	requireBackupTools(t)
	t.Parallel()
	project := testProject(t)
	src := startDB(t, project, "mongo:7", "MONGO_INITDB_ROOT_USERNAME=root", "MONGO_INITDB_ROOT_PASSWORD=mongopw")
	dst := startDB(t, project+"-restored", "mongo:7", "MONGO_INITDB_ROOT_USERNAME=root", "MONGO_INITDB_ROOT_PASSWORD=mongopw")
	shell := func(c, script string) []string {
		return []string{"exec", c, "mongosh", "--quiet", "-u", "root", "-p", "mongopw", "--authenticationDatabase", "admin", "--eval", script}
	}
	for _, c := range []string{src, dst} {
		waitReady(t, shell(c, "db.runCommand({ping:1}).ok")...)
	}
	dockerMust(t, "", shell(src, `db.getSiblingDB("shop").orders.insertMany([{_id:1,note:"first"},{_id:2,note:"second"}])`)...)

	fx := newBackupFixture(t, project, "mongodb")
	res, target := backupAndRestoreFiles(t, fx)
	if res.DBUser != "root" || res.Dumps[0].Kind != "archive" {
		t.Fatalf("expected an authenticated archive dump: %+v", res)
	}
	restoreInto(t, filepath.Join(target, res.Dumps[0].Path), "exec", "-i", dst, "sh", "-c",
		`exec mongorestore --archive --gzip --drop -u "$MONGO_INITDB_ROOT_USERNAME" -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin`)
	if got := dockerMust(t, "", shell(dst, `db.getSiblingDB("shop").orders.find().sort({_id:1}).toArray().map(d => d.note).join(",")`)...); got != "first,second" {
		t.Fatalf("restored documents differ: %q", got)
	}
}

// TestDockerBackupToS3 runs the exported entry point against a real S3 API (for example MinIO). It needs
// SEAPORT_TEST_S3_ENDPOINT, SEAPORT_TEST_S3_ACCESS_KEY and SEAPORT_TEST_S3_SECRET_KEY in addition to the tools.
func TestDockerBackupToS3(t *testing.T) {
	requireBackupTools(t)
	endpoint, accessKey, secretKey := os.Getenv("SEAPORT_TEST_S3_ENDPOINT"), os.Getenv("SEAPORT_TEST_S3_ACCESS_KEY"), os.Getenv("SEAPORT_TEST_S3_SECRET_KEY")
	if endpoint == "" {
		t.Skip("set SEAPORT_TEST_S3_ENDPOINT to test against an S3 API")
	}
	project := testProject(t)
	fx := newBackupFixture(t, project, "none")
	req := fx.req
	req.S3Endpoint, req.S3Bucket, req.S3AccessKey, req.S3SecretKey = endpoint, project+"/team-a", accessKey, secretKey
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	first := RunBackup(ctx, req)
	if !first.OK || !fullSnapshotID.MatchString(first.SnapshotID) || first.Repository != "s3:"+endpoint+"/"+project+"/team-a" {
		t.Fatalf("first backup must create the repository and a snapshot: %+v", first)
	}
	if !strings.Contains(strings.Join(first.Messages, "\n"), "created a new Restic repository") {
		t.Fatalf("a new repository must be reported: %q", first.Messages)
	}
	second := RunBackup(ctx, req)
	if !second.OK || second.SnapshotID == first.SnapshotID || strings.Contains(strings.Join(second.Messages, "\n"), "created a new") {
		t.Fatalf("second backup must reuse the repository: %+v", second)
	}
	badKeys := req
	badKeys.S3SecretKey = "wrong-secret"
	if res := RunBackup(ctx, badKeys); res.OK || res.SnapshotID != "" {
		t.Fatalf("wrong S3 keys must fail: %+v", res)
	}
	badPassword := req
	badPassword.ResticPassword = "wrong-password"
	if res := RunBackup(ctx, badPassword); res.OK || !strings.Contains(res.Error, "does not open") {
		t.Fatalf("wrong repository password must fail clearly: %+v", res)
	}

	target := filepath.Join(t.TempDir(), "restore")
	cmd := exec.Command("restic", "-r", first.Repository, "restore", second.SnapshotID, "--target", target)
	cmd.Env = append(os.Environ(), "RESTIC_PASSWORD="+req.ResticPassword, "AWS_ACCESS_KEY_ID="+accessKey, "AWS_SECRET_ACCESS_KEY="+secretKey)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("restore from S3: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(target, req.StackDir, "compose.yaml")); err != nil {
		t.Fatalf("stack files not restored from S3: %v", err)
	}
}
