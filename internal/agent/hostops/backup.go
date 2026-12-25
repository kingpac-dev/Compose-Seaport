package hostops

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// BackupRequest describes one backup run of a stack: an optional logical database dump plus a Restic snapshot of
// the stack folder and that dump. Credentials arrive decrypted over the agent tunnel and are only ever handed to
// child processes through their environment or standard input, never on a command line.
type BackupRequest struct {
	RunID          string `json:"run_id"`
	NodeID         string `json:"node_id"`
	StackName      string `json:"stack_name"` // also the Compose project name
	StackDir       string `json:"stack_dir"`
	DumpDir        string `json:"dump_dir"`
	DBType         string `json:"db_type"`
	DBService      string `json:"db_service"`
	S3Endpoint     string `json:"s3_endpoint"`
	S3Bucket       string `json:"s3_bucket"`
	S3AccessKey    string `json:"s3_access_key,omitempty"`
	S3SecretKey    string `json:"s3_secret_key,omitempty"`
	ResticPassword string `json:"restic_password,omitempty"`
}

// DumpFile is one database dump file that was written for a backup run.
type DumpFile struct {
	Path     string `json:"path"`
	Kind     string `json:"kind"` // database, globals, all-databases, archive
	Database string `json:"database,omitempty"`
	Bytes    int64  `json:"bytes"`
}

// BackupResult reports what a backup run really did. A run is only OK when everything that was asked for is
// safely stored; SnapshotID is only set when Restic reported a snapshot.
type BackupResult struct {
	OK             bool       `json:"ok"`
	Error          string     `json:"error,omitempty"`
	SnapshotID     string     `json:"snapshot_id,omitempty"`
	SizeBytes      int64      `json:"size_bytes"`
	Files          int64      `json:"files"`
	Repository     string     `json:"repository,omitempty"`
	Paths          []string   `json:"paths,omitempty"`
	Dumps          []DumpFile `json:"dumps,omitempty"`
	DBType         string     `json:"db_type,omitempty"`
	DBContainer    string     `json:"db_container,omitempty"`
	DBUser         string     `json:"db_user,omitempty"`
	LocalDumpDir   string     `json:"local_dump_dir,omitempty"`
	SkippedVolumes []string   `json:"skipped_volumes,omitempty"`
	Messages       []string   `json:"messages"`
}

func (r *BackupResult) note(format string, args ...any) {
	r.Messages = append(r.Messages, fmt.Sprintf(format, args...))
}

// ResticRepository builds the Restic repository address of an S3 bucket. The bucket may carry a folder
// ("bucket/team-a"); an empty endpoint means Amazon S3.
func ResticRepository(endpoint, bucket string) (string, error) {
	bucket = strings.Trim(strings.TrimSpace(bucket), "/")
	if bucket == "" {
		return "", fmt.Errorf("no S3 bucket configured")
	}
	if strings.ContainsAny(bucket+endpoint, " \t\r\n") {
		return "", fmt.Errorf("S3 endpoint and bucket must not contain spaces")
	}
	endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if endpoint == "" {
		endpoint = "s3.amazonaws.com"
	}
	return "s3:" + endpoint + "/" + bucket, nil
}

// resticEnv prepares the environment of a restic process. Values from the backup policy replace whatever the host
// provides; without them restic falls back to the host (RESTIC_PASSWORD, AWS_* or an instance role).
func resticEnv(host []string, req BackupRequest) []string {
	drop := map[string]bool{"RESTIC_REPOSITORY": true, "RESTIC_REPOSITORY_FILE": true}
	if req.ResticPassword != "" {
		drop["RESTIC_PASSWORD"], drop["RESTIC_PASSWORD_FILE"], drop["RESTIC_PASSWORD_COMMAND"] = true, true, true
	}
	if req.S3AccessKey != "" {
		for _, name := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_SHARED_CREDENTIALS_FILE"} {
			drop[name] = true
		}
	}
	env := make([]string, 0, len(host)+4)
	for _, kv := range host {
		name, _, _ := strings.Cut(kv, "=")
		if !drop[strings.ToUpper(name)] {
			env = append(env, kv)
		}
	}
	if req.ResticPassword != "" {
		env = append(env, "RESTIC_PASSWORD="+req.ResticPassword)
	}
	if req.S3AccessKey != "" {
		env = append(env, "AWS_ACCESS_KEY_ID="+req.S3AccessKey, "AWS_SECRET_ACCESS_KEY="+req.S3SecretKey)
	}
	// One status line a minute is plenty; the default would flood the pipe during long backups.
	return append(env, "RESTIC_PROGRESS_FPS=0.0166")
}

func hostHasResticPassword(host []string) bool {
	for _, kv := range host {
		name, val, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(name) {
		case "RESTIC_PASSWORD", "RESTIC_PASSWORD_FILE", "RESTIC_PASSWORD_COMMAND":
			if val != "" {
				return true
			}
		}
	}
	return false
}

// RunBackup performs one backup run and never returns an error: the outcome, including the reason for a
// failure and everything that did succeed, is in the result.
func RunBackup(ctx context.Context, req BackupRequest) BackupResult {
	repo := ""
	if strings.TrimSpace(req.S3Bucket) != "" {
		r, err := ResticRepository(req.S3Endpoint, req.S3Bucket)
		if err != nil {
			return BackupResult{Error: err.Error(), Messages: []string{}}
		}
		repo = r
	}
	return runBackup(ctx, req, repo)
}

func runBackup(ctx context.Context, req BackupRequest, repo string) BackupResult {
	res := BackupResult{Messages: []string{}, Repository: repo}
	fail := func(format string, args ...any) BackupResult {
		res.OK = false
		res.Error = fmt.Sprintf(format, args...)
		return res
	}
	if info, err := os.Stat(req.StackDir); err != nil || !info.IsDir() {
		return fail("stack folder %s does not exist on this node", req.StackDir)
	}

	var dumpErr error
	wantDump := req.DBType != "" && !strings.EqualFold(req.DBType, "none")
	if wantDump {
		res.DBType = strings.ToLower(req.DBType)
		if err := os.RemoveAll(req.DumpDir); err != nil {
			return fail("clear dump folder %s: %v", req.DumpDir, err)
		}
		if err := os.MkdirAll(req.DumpDir, 0o700); err != nil {
			return fail("create dump folder %s: %v", req.DumpDir, err)
		}
		dumpErr = dumpDatabase(ctx, req, &res)
		if dumpErr != nil {
			res.note("database dump failed: %v", dumpErr)
		}
	}

	if repo == "" {
		switch {
		case dumpErr != nil:
			return fail("database dump failed: %v", dumpErr)
		case len(res.Dumps) == 0:
			return fail("nothing to back up: configure an S3 bucket for a snapshot of the stack files, or a database to dump")
		}
		res.OK = true
		res.LocalDumpDir = req.DumpDir
		res.note("no S3 bucket is configured: the database dump stays on this node in %s and the stack files were not saved anywhere", req.DumpDir)
		return res
	}

	resticBin, err := exec.LookPath("restic")
	if err != nil {
		return fail("restic is not installed on node %s, so no snapshot was created (the official Compose Seaport images include it)", req.NodeID)
	}
	if req.ResticPassword == "" && !hostHasResticPassword(os.Environ()) {
		return fail("no repository password: set one on the backup policy (it encrypts the snapshots and is needed to restore them)")
	}
	env := resticEnv(os.Environ(), req)
	if err := ensureResticRepository(ctx, resticBin, repo, env, &res); err != nil {
		return fail("%v", err)
	}

	paths := []string{req.StackDir}
	if len(res.Dumps) > 0 {
		paths = append(paths, req.DumpDir)
	}
	res.Paths = paths
	args := []string{"-r", repo, "backup", "--json", "--tag", "seaport", "--tag", "stack=" + req.StackName}
	if req.NodeID != "" {
		args = append(args, "--host", req.NodeID)
	}
	if req.RunID != "" {
		args = append(args, "--tag", "run="+req.RunID)
	}
	args = append(append(args, "--"), paths...)
	summary, exitCode, stderrTail, runErr := runResticBackup(ctx, resticBin, args, env)
	res.SnapshotID, res.SizeBytes, res.Files = summary.SnapshotID, summary.TotalBytesProcessed, summary.TotalFilesProcessed
	switch {
	case runErr != nil && res.SnapshotID == "":
		return fail("restic backup failed (exit code %d): %s", exitCode, firstNonEmpty(strings.Join(summary.Errors, "; "), stderrTail, runErr.Error()))
	case res.SnapshotID == "":
		return fail("restic finished without reporting a snapshot: %s", firstNonEmpty(stderrTail, "no summary in its output"))
	}
	res.note("snapshot %s saved to %s (%d files, %d bytes)", shortID(res.SnapshotID), repo, res.Files, res.SizeBytes)
	if vols := projectVolumes(ctx, req.StackName); len(vols) > 0 {
		res.SkippedVolumes = vols
		res.note("named volumes are not part of the snapshot: %s (only the stack folder and the database dump are saved)", strings.Join(vols, ", "))
	}
	if runErr != nil {
		// Exit code 3: the snapshot exists but some files could not be read.
		return fail("snapshot %s is incomplete, restic could not read some files: %s", shortID(res.SnapshotID), firstNonEmpty(strings.Join(summary.Errors, "; "), stderrTail))
	}
	if len(res.Dumps) > 0 {
		// The dump is inside the snapshot now; a plaintext copy on disk would only be a liability.
		if err := os.RemoveAll(req.DumpDir); err != nil {
			res.note("could not remove the local dump copy in %s: %v", req.DumpDir, err)
		}
	}
	if dumpErr != nil {
		return fail("database dump failed, the snapshot %s holds the stack files only: %v", shortID(res.SnapshotID), dumpErr)
	}
	res.OK = true
	return res
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// ensureResticRepository creates the repository when it does not exist yet and proves that the password opens it.
//
// `restic init` goes first because it is the one command that answers quickly in every case: it creates a missing
// bucket and repository, and it refuses at once, without changing anything, when a repository is already there.
// Asking an S3 bucket that does not exist for its repository first would make restic retry for many minutes.
func ensureResticRepository(ctx context.Context, resticBin, repo string, env []string, res *BackupResult) error {
	initOut, _, initErr := runCaptured(ctx, env, nil, resticBin, "-r", repo, "init")
	if initErr == nil {
		res.note("created a new Restic repository at %s", repo)
		return nil
	}
	if !strings.Contains(strings.ToLower(initOut), "already") {
		return fmt.Errorf("cannot open or create the repository %s: %s", repo, firstNonEmpty(tailText(initOut, 600), initErr.Error()))
	}
	out, code, err := runCaptured(ctx, env, nil, resticBin, "-r", repo, "cat", "config")
	if err == nil {
		return nil
	}
	if code == 12 || strings.Contains(strings.ToLower(out), "wrong password") {
		return fmt.Errorf("the repository password does not open %s (backup policies that use the same bucket share one repository and therefore one password)", repo)
	}
	return fmt.Errorf("cannot open the repository %s (exit code %d): %s", repo, code, firstNonEmpty(tailText(out, 600), err.Error()))
}

type resticSummary struct {
	SnapshotID          string
	TotalBytesProcessed int64
	TotalFilesProcessed int64
	Errors              []string
}

// parseResticBackupOutput reads `restic backup --json` output: one JSON object per line.
func parseResticBackupOutput(r io.Reader) resticSummary {
	var sum resticSummary
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var line struct {
			MessageType         string `json:"message_type"`
			SnapshotID          string `json:"snapshot_id"`
			TotalBytesProcessed int64  `json:"total_bytes_processed"`
			TotalFilesProcessed int64  `json:"total_files_processed"`
			Error               struct {
				Message string `json:"message"`
			} `json:"error"`
			During string `json:"during"`
			Item   string `json:"item"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil {
			continue
		}
		switch line.MessageType {
		case "summary":
			sum.SnapshotID, sum.TotalBytesProcessed, sum.TotalFilesProcessed = line.SnapshotID, line.TotalBytesProcessed, line.TotalFilesProcessed
		case "error":
			if len(sum.Errors) < 5 {
				sum.Errors = append(sum.Errors, strings.TrimSpace(line.Item+" "+line.Error.Message))
			}
		}
	}
	return sum
}

func runResticBackup(ctx context.Context, resticBin string, args, env []string) (resticSummary, int, string, error) {
	cmd := exec.CommandContext(ctx, resticBin, args...)
	cmd.Env = env
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return resticSummary{}, -1, "", err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &limitedWriter{buf: &stderr, max: 16 << 10}
	if err := cmd.Start(); err != nil {
		return resticSummary{}, -1, "", err
	}
	summary := parseResticBackupOutput(stdout)
	err = cmd.Wait()
	return summary, exitCodeOf(err), tailText(stderr.String(), 600), err
}

// limitedWriter keeps the first max bytes and silently drops the rest.
type limitedWriter struct {
	buf *bytes.Buffer
	max int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); room > 0 {
		if len(p) > room {
			w.buf.Write(p[:room])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

func exitCodeOf(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

func tailText(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) > max {
		s = "..." + s[len(s)-max:]
	}
	return s
}

// runCaptured runs a command without a shell and returns its combined output and exit code.
func runCaptured(ctx context.Context, env []string, stdin io.Reader, bin string, args ...string) (string, int, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	if env != nil {
		cmd.Env = env
	}
	cmd.Stdin = stdin
	var out bytes.Buffer
	lw := &limitedWriter{buf: &out, max: 64 << 10}
	cmd.Stdout, cmd.Stderr = lw, lw
	err := cmd.Run()
	return out.String(), exitCodeOf(err), err
}

// projectVolumes lists the named volumes that belong to a Compose project.
func projectVolumes(ctx context.Context, project string) []string {
	out, _, err := runCaptured(ctx, nil, nil, "docker", "volume", "ls", "--filter", "label=com.docker.compose.project="+project, "--format", "{{.Name}}")
	if err != nil {
		return nil
	}
	vols := strings.Fields(out)
	sort.Strings(vols)
	return vols
}

// resolveProjectContainer finds the running container of a database service inside the stack's own Compose
// project. A container of another stack can never be selected, whatever name the backup policy carries.
func resolveProjectContainer(ctx context.Context, project, service string) (string, error) {
	out, _, err := runCaptured(ctx, nil, nil, "docker", "ps", "--filter", "label=com.docker.compose.project="+project,
		"--format", `{{.Names}}|{{.Label "com.docker.compose.service"}}`)
	if err != nil {
		return "", fmt.Errorf("list containers of stack %s: %s", project, firstNonEmpty(tailText(out, 300), err.Error()))
	}
	var matches, services []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		name, svc, ok := strings.Cut(strings.TrimSpace(line), "|")
		if !ok || name == "" {
			continue
		}
		services = append(services, svc)
		if svc == service || name == service {
			matches = append(matches, name)
		}
	}
	if len(matches) == 0 {
		if len(services) == 0 {
			return "", fmt.Errorf("stack %s has no running containers, so its database cannot be dumped", project)
		}
		sort.Strings(services)
		return "", fmt.Errorf("stack %s has no running service or container named %q (running services: %s)", project, service, strings.Join(services, ", "))
	}
	sort.Strings(matches)
	return matches[0], nil
}

// containerEnv returns the environment a container was created with.
func containerEnv(ctx context.Context, container string) (map[string]string, error) {
	out, _, err := runCaptured(ctx, nil, nil, "docker", "inspect", "--format", "{{json .Config.Env}}", container)
	if err != nil {
		return nil, fmt.Errorf("inspect container %s: %s", container, firstNonEmpty(tailText(out, 300), err.Error()))
	}
	var list []string
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &list); err != nil {
		return nil, fmt.Errorf("read environment of container %s: %w", container, err)
	}
	env := make(map[string]string, len(list))
	for _, kv := range list {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	return env, nil
}

// envSecret returns the first of the named variables that is set, following NAME_FILE (Docker secrets) by reading
// that file inside the container.
func envSecret(ctx context.Context, container string, env map[string]string, names ...string) (string, bool) {
	for _, name := range names {
		if v, ok := env[name]; ok && v != "" {
			return v, true
		}
		if file := env[name+"_FILE"]; file != "" {
			if out, _, err := runCaptured(ctx, nil, nil, "docker", "exec", container, "cat", file); err == nil {
				return strings.TrimRight(out, "\r\n"), true
			}
		}
	}
	return "", false
}

var unsafeFileChars = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

// dumpToFile runs a command and streams its standard output into outPath. The file only appears under its final
// name when the command succeeded, so a failed dump can never be mistaken for a complete one.
func dumpToFile(ctx context.Context, env []string, stdin io.Reader, outPath string, bin string, args ...string) (int64, error) {
	partial := outPath + ".partial"
	f, err := os.OpenFile(partial, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	if env != nil {
		cmd.Env = env
	}
	cmd.Stdin = stdin
	cmd.Stdout = f
	var stderr bytes.Buffer
	cmd.Stderr = &limitedWriter{buf: &stderr, max: 16 << 10}
	runErr := cmd.Run()
	closeErr := f.Close()
	if runErr != nil || closeErr != nil {
		_ = os.Remove(partial)
		if runErr != nil {
			return 0, fmt.Errorf("%s", firstNonEmpty(tailText(stderr.String(), 400), runErr.Error()))
		}
		return 0, closeErr
	}
	info, err := os.Stat(partial)
	if err != nil {
		return 0, err
	}
	if err := os.Rename(partial, outPath); err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func dumpDatabase(ctx context.Context, req BackupRequest, res *BackupResult) error {
	if strings.TrimSpace(req.DBService) == "" {
		return fmt.Errorf("the backup policy names no database service")
	}
	container, err := resolveProjectContainer(ctx, req.StackName, req.DBService)
	if err != nil {
		return err
	}
	res.DBContainer = container
	env, err := containerEnv(ctx, container)
	if err != nil {
		return err
	}
	switch strings.ToLower(req.DBType) {
	case "postgres", "postgresql":
		return dumpPostgres(ctx, req, container, env, res)
	case "mariadb", "mysql":
		return dumpMySQL(ctx, req, container, env, res)
	case "mongodb", "mongo":
		return dumpMongo(ctx, req, container, env, res)
	default:
		return fmt.Errorf("unsupported database type %q", req.DBType)
	}
}

func dumpPostgres(ctx context.Context, req BackupRequest, container string, env map[string]string, res *BackupResult) error {
	user := firstNonEmpty(env["POSTGRES_USER"], env["POSTGRESQL_USERNAME"], "postgres")
	res.DBUser = user
	password, _ := envSecret(ctx, container, env, "POSTGRES_PASSWORD", "POSTGRESQL_PASSWORD")
	// `docker exec -e NAME` copies NAME from this process, so the password never appears on a command line.
	childEnv := append(os.Environ(), "PGPASSWORD="+password)
	dockerExec := func(args ...string) []string {
		return append([]string{"exec", "-e", "PGPASSWORD", container}, args...)
	}

	fallbackDB := firstNonEmpty(env["POSTGRES_DB"], env["POSTGRESQL_DATABASE"], user)
	var databases []string
	for _, maintenance := range []string{"postgres", fallbackDB} {
		out, _, lerr := runCaptured(ctx, childEnv, nil, "docker", dockerExec("psql", "-U", user, "--dbname="+maintenance, "-At", "-c",
			"SELECT datname FROM pg_database WHERE datallowconn AND NOT datistemplate ORDER BY datname")...)
		if lerr == nil {
			for _, line := range strings.Split(out, "\n") {
				if name := strings.TrimRight(line, "\r"); name != "" {
					databases = append(databases, name)
				}
			}
			break
		}
	}
	if len(databases) == 0 {
		databases = []string{fallbackDB}
		res.note("could not list the databases of %s; dumping %s only", container, fallbackDB)
	}
	var failed []string
	for _, dbName := range databases {
		file := filepath.Join(req.DumpDir, "postgres-"+unsafeFileChars.ReplaceAllString(dbName, "_")+".dump")
		size, derr := dumpToFile(ctx, childEnv, nil, file, "docker", dockerExec("pg_dump", "-U", user, "-Fc", "--dbname="+dbName)...)
		if derr != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", dbName, derr))
			continue
		}
		res.Dumps = append(res.Dumps, DumpFile{Path: file, Kind: "database", Database: dbName, Bytes: size})
	}
	globals := filepath.Join(req.DumpDir, "postgres-globals.sql")
	if size, gerr := dumpToFile(ctx, childEnv, nil, globals, "docker", dockerExec("pg_dumpall", "-U", user, "--globals-only")...); gerr == nil {
		res.Dumps = append(res.Dumps, DumpFile{Path: globals, Kind: "globals", Bytes: size})
	} else {
		res.note("roles were not dumped (needs a superuser): %v", gerr)
	}
	if len(failed) > 0 {
		return fmt.Errorf("pg_dump failed for %s", strings.Join(failed, "; "))
	}
	res.note("dumped %d PostgreSQL database(s) from %s as user %s", len(databases), container, user)
	return nil
}

func dumpMySQL(ctx context.Context, req BackupRequest, container string, env map[string]string, res *BackupResult) error {
	tools := []string{"mariadb-dump", "mysqldump"}
	if strings.EqualFold(req.DBType, "mysql") {
		tools = []string{"mysqldump", "mariadb-dump"}
	}
	rootPassword, rootKnown := envSecret(ctx, container, env, "MARIADB_ROOT_PASSWORD", "MYSQL_ROOT_PASSWORD")
	emptyRoot := env["MARIADB_ALLOW_EMPTY_ROOT_PASSWORD"] != "" || env["MYSQL_ALLOW_EMPTY_PASSWORD"] != ""
	appUser := firstNonEmpty(env["MARIADB_USER"], env["MYSQL_USER"])
	appPassword, appKnown := envSecret(ctx, container, env, "MARIADB_PASSWORD", "MYSQL_PASSWORD")
	appDB := firstNonEmpty(env["MARIADB_DATABASE"], env["MYSQL_DATABASE"])

	var password, file string
	var args []string
	var dump DumpFile
	switch {
	case rootKnown || emptyRoot:
		res.DBUser, password = "root", rootPassword
		args = []string{"--single-transaction", "--routines", "--triggers", "--events", "-u", "root", "--all-databases"}
		file = filepath.Join(req.DumpDir, "mysql-all-databases.sql")
		dump = DumpFile{Path: file, Kind: "all-databases"}
	case appUser != "" && appKnown && appDB != "":
		res.DBUser, password = appUser, appPassword
		args = []string{"--single-transaction", "--routines", "--triggers", "--no-tablespaces", "-u", appUser, "--databases", appDB}
		file = filepath.Join(req.DumpDir, "mysql-"+unsafeFileChars.ReplaceAllString(appDB, "_")+".sql")
		dump = DumpFile{Path: file, Kind: "database", Database: appDB}
		res.note("the root password of %s is not in its environment; dumping database %s as user %s only", container, appDB, appUser)
	default:
		return fmt.Errorf("no database credentials found in the environment of %s (looked for MARIADB_ROOT_PASSWORD, MYSQL_ROOT_PASSWORD and the application user variables)", container)
	}
	childEnv := append(os.Environ(), "MYSQL_PWD="+password)
	var lastErr error
	for _, tool := range tools {
		size, derr := dumpToFile(ctx, childEnv, nil, file, "docker", append([]string{"exec", "-e", "MYSQL_PWD", container, tool}, args...)...)
		if derr == nil {
			dump.Bytes = size
			res.Dumps = append(res.Dumps, dump)
			res.note("dumped %s from %s as user %s with %s", dump.Kind, container, res.DBUser, tool)
			return nil
		}
		lastErr = fmt.Errorf("%s: %v", tool, derr)
		if !strings.Contains(strings.ToLower(derr.Error()), "executable file not found") {
			break
		}
	}
	return lastErr
}

func dumpMongo(ctx context.Context, req BackupRequest, container string, env map[string]string, res *BackupResult) error {
	user, _ := envSecret(ctx, container, env, "MONGO_INITDB_ROOT_USERNAME")
	password, _ := envSecret(ctx, container, env, "MONGO_INITDB_ROOT_PASSWORD")
	res.DBUser = user
	args := []string{"exec"}
	var stdin io.Reader
	if user != "" {
		// mongodump asks for the password on standard input when --password is absent.
		args = append(args, "-i", container, "mongodump", "--archive", "--gzip", "--username", user, "--authenticationDatabase", "admin")
		stdin = strings.NewReader(password + "\n")
	} else {
		args = append(args, container, "mongodump", "--archive", "--gzip")
	}
	file := filepath.Join(req.DumpDir, "mongodb.archive.gz")
	size, err := dumpToFile(ctx, nil, stdin, file, "docker", args...)
	if err != nil {
		return fmt.Errorf("mongodump: %v", err)
	}
	res.Dumps = append(res.Dumps, DumpFile{Path: file, Kind: "archive", Bytes: size})
	res.note("dumped all MongoDB databases from %s", container)
	return nil
}
