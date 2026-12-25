package integration_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/agent/composeclient"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
)

// Tests in this file start real containers. They run only with SEAPORT_DOCKER_TESTS=1 and a reachable Docker
// Engine, use uniquely named projects, and remove everything they create.

func requireDocker(t *testing.T) {
	t.Helper()
	if os.Getenv("SEAPORT_DOCKER_TESTS") != "1" {
		t.Skip("set SEAPORT_DOCKER_TESTS=1 to run tests against a real Docker Engine")
	}
	if out, err := exec.Command("docker", "version", "--format", "{{.Server.Version}}").CombinedOutput(); err != nil {
		t.Skipf("docker engine not reachable: %v %s", err, out)
	}
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func uniqueProject(t *testing.T) string {
	t.Helper()
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "sptest-" + hex.EncodeToString(b)
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// buildComposeRunner compiles cmd/seaport-compose, the binary every Compose action goes through.
func buildComposeRunner(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "seaport-compose")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, ".")
	cmd.Dir = filepath.Join(repoRoot, "cmd", "seaport-compose")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build compose runner: %v\n%s", err, out)
	}
	return bin
}

func writeStack(t *testing.T, dir, composeYAML string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(composeYAML), 0o600); err != nil {
		t.Fatal(err)
	}
}

func projectList(t *testing.T, kind, project string) []string {
	t.Helper()
	var out string
	filter := "label=com.docker.compose.project=" + project
	switch kind {
	case "container":
		out = docker(t, "ps", "-a", "--filter", filter, "--format", "{{.Names}}")
	case "volume":
		out = docker(t, "volume", "ls", "--filter", filter, "--format", "{{.Name}}")
	case "network":
		out = docker(t, "network", "ls", "--filter", filter, "--format", "{{.Name}}")
	}
	return strings.Fields(out)
}

func TestDockerPullRequestPreviewRunsBesideTheStack(t *testing.T) {
	requireDocker(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	deployer := composeclient.NewSubprocessDeployer(buildComposeRunner(t))

	mainProject := uniqueProject(t)
	previewProject := gitops.PreviewStackName(mainProject, "stack-id", 1)
	fixedPort, localPort := freePort(t), freePort(t)
	prodVolume := mainProject + "_proddata"
	root := t.TempDir()
	mainDir, previewDir := filepath.Join(root, mainProject), filepath.Join(root, previewProject)

	// What a real repository looks like: fixed container name and host ports, a volume with an explicit name.
	source := fmt.Sprintf(`
services:
  web:
    image: nginx:alpine
    container_name: %[1]s-web
    labels:
      traefik.http.routers.web.rule: Host("shop.example.com")
    ports:
      - "%[2]d:80"
      - "127.0.0.1:%[3]d:81"
      - "${SPTEST_PORT:-%[2]d}:82/tcp"
    environment:
      KEK: ${SEAPORT_MASTER_KEK:-unset}
      HOSTVAR: ${SPTEST_HOST_VAR:-unset}
    volumes:
      - data:/data
volumes:
  data:
    name: %[4]s
`, mainProject, fixedPort, localPort, prodVolume)

	t.Setenv("SEAPORT_MASTER_KEK", "control-plane-master-key")
	t.Setenv("SPTEST_HOST_VAR", "from-host")
	t.Cleanup(func() {
		for _, project := range []string{previewProject, mainProject} {
			_ = exec.Command("docker", "compose", "-p", project, "down", "-v", "--remove-orphans").Run()
		}
		_ = exec.Command("docker", "volume", "rm", prodVolume).Run()
	})

	// The stack itself (third port line dropped: one fixed port cannot be published twice).
	writeStack(t, mainDir, strings.Replace(source, fmt.Sprintf("      - \"${SPTEST_PORT:-%d}:82/tcp\"\n", fixedPort), "", 1))
	logSink := func(line string) { t.Log(line) }
	if err := deployer.Up(ctx, composeclient.DeployOptions{StackDir: mainDir, ProjectName: mainProject}, logSink); err != nil {
		t.Fatalf("start stack: %v", err)
	}
	mainContainer := mainProject + "-web"
	mainEnv := docker(t, "inspect", "-f", "{{json .Config.Env}}", mainContainer)
	if !strings.Contains(mainEnv, `"KEK=unset"`) || !strings.Contains(mainEnv, `"HOSTVAR=from-host"`) {
		t.Fatalf("an ordinary stack must not see SEAPORT_* but keeps other host variables: %s", mainEnv)
	}

	// The preview of the same file must start while the stack is running.
	isolated, notes, err := gitops.IsolatePreviewCompose(source)
	if err != nil {
		t.Fatalf("isolate: %v", err)
	}
	t.Logf("adaptations: %q", notes)
	writeStack(t, previewDir, isolated)
	previewOpts := composeclient.DeployOptions{StackDir: previewDir, ProjectName: previewProject, RemoveOrphans: true, IsolateEnv: true}
	if err := deployer.Up(ctx, previewOpts, logSink); err != nil {
		t.Fatalf("start preview beside the stack: %v\n%s", err, isolated)
	}
	containers := projectList(t, "container", previewProject)
	if len(containers) != 1 || containers[0] == mainContainer {
		t.Fatalf("preview must have its own container, got %v", containers)
	}
	previewEnv := docker(t, "inspect", "-f", "{{json .Config.Env}}", containers[0])
	if !strings.Contains(previewEnv, `"KEK=unset"`) || !strings.Contains(previewEnv, `"HOSTVAR=unset"`) {
		t.Fatalf("a preview must not see any host variable: %s", previewEnv)
	}
	if labels := docker(t, "inspect", "-f", "{{json .Config.Labels}}", containers[0]); strings.Contains(labels, "traefik") {
		t.Fatalf("preview kept routing labels: %s", labels)
	}
	ports := docker(t, "port", containers[0])
	t.Logf("preview ports:\n%s", ports)
	for _, target := range []string{"80/tcp", "81/tcp", "82/tcp"} {
		if !strings.Contains(ports, target+" -> ") {
			t.Fatalf("container port %s must be published on a random host port:\n%s", target, ports)
		}
	}
	if strings.Contains(ports, fmt.Sprintf(":%d\n", fixedPort)) || strings.HasSuffix(ports, fmt.Sprintf(":%d", fixedPort)) || strings.Contains(ports, fmt.Sprintf(":%d", localPort)) {
		t.Fatalf("preview took a fixed host port of the stack:\n%s", ports)
	}
	for _, line := range strings.Split(ports, "\n") {
		if strings.HasPrefix(line, "81/tcp") && !strings.Contains(line, "127.0.0.1:") {
			t.Fatalf("a port bound to 127.0.0.1 must stay bound to 127.0.0.1: %s", line)
		}
	}
	if vols := projectList(t, "volume", previewProject); len(vols) != 1 || vols[0] != previewProject+"_data" {
		t.Fatalf("preview must own exactly its own volume, got %v", vols)
	}
	if mounts := docker(t, "inspect", "-f", "{{range .Mounts}}{{.Name}} {{end}}", containers[0]); strings.Contains(mounts, prodVolume) {
		t.Fatalf("preview mounted the stack's data volume: %s", mounts)
	}

	// Removing the preview by project name works without its files and leaves the stack alone.
	if err := os.RemoveAll(previewDir); err != nil {
		t.Fatal(err)
	}
	down := composeclient.DeployOptions{StackDir: previewDir, ProjectName: previewProject, RemoveOrphans: true, IsolateEnv: true, ProjectOnly: true}
	for i := 0; i < 2; i++ { // the second call proves that cleanup can be repeated
		if err := deployer.Down(ctx, down, true); err != nil {
			t.Fatalf("remove preview (call %d): %v", i+1, err)
		}
	}
	for _, kind := range []string{"container", "volume", "network"} {
		if left := projectList(t, kind, previewProject); len(left) != 0 {
			t.Fatalf("preview %ss left behind: %v", kind, left)
		}
	}
	if state := docker(t, "inspect", "-f", "{{.State.Status}}", mainContainer); state != "running" {
		t.Fatalf("the stack must still be running, got %s", state)
	}
	if vol := docker(t, "volume", "ls", "--filter", "name="+prodVolume, "--format", "{{.Name}}"); vol != prodVolume {
		t.Fatalf("the stack's data volume must survive, got %q", vol)
	}
}
