package gitops_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.name=seaport-test", "-c", "user.email=test@seaport.local", "-c", "init.defaultBranch=main", "-c", "core.autocrlf=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newLocalComposeRepo(t *testing.T) (string, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git CLI not available")
	}
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	writeFile(t, filepath.Join(dir, "deploy", "compose.yaml"), "services:\n  web:\n    image: nginx:1.27-alpine\n    environment:\n      APP_ENV: staging\n")
	writeFile(t, filepath.Join(dir, "deploy", "override.yaml"), "services:\n  web:\n    environment:\n      APP_ENV: production\n    restart: unless-stopped\n")
	writeFile(t, filepath.Join(dir, "deploy", "stack.env"), "TAG=1.27\nREGION=bkk\n")
	writeFile(t, filepath.Join(dir, "secret.yaml"), "top: secret\n")
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-m", "initial")
	sha := runGit(t, dir, "rev-parse", "HEAD")
	return dir, sha
}

func TestV22FetchRepoComposeMergesAdditionalPathsAndEnv(t *testing.T) {
	repo, sha := newLocalComposeRepo(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	for _, ref := range []string{"main", "refs/heads/main", ""} {
		res, err := gitops.FetchRepoCompose(ctx, gitops.FetchOptions{
			RepoURL:         repo,
			Reference:       ref,
			ComposePath:     "deploy/compose.yaml",
			AdditionalPaths: []string{"deploy/override.yaml"},
			AllowLocalRepo:  true,
		}, security.NewSecretRedactor())
		if err != nil {
			t.Fatalf("ref %q: FetchRepoCompose failed: %v", ref, err)
		}
		if res.CommitSHA != sha {
			t.Fatalf("ref %q: expected commit %s, got %s", ref, sha, res.CommitSHA)
		}
		if res.Branch != "main" {
			t.Fatalf("ref %q: expected branch main, got %q", ref, res.Branch)
		}
		if res.ComposeFilename != "compose.yaml" {
			t.Fatalf("expected compose.yaml filename, got %q", res.ComposeFilename)
		}
		if !strings.Contains(res.ComposeYAML, "APP_ENV: production") || !strings.Contains(res.ComposeYAML, "unless-stopped") || !strings.Contains(res.ComposeYAML, "nginx:1.27-alpine") {
			t.Fatalf("expected deep-merged compose, got:\n%s", res.ComposeYAML)
		}
		if !strings.Contains(res.DotEnv, "REGION=bkk") {
			t.Fatalf("expected stack.env extracted, got %q", res.DotEnv)
		}
	}
}

func TestV22FetchRepoComposeSecurityGuards(t *testing.T) {
	repo, _ := newLocalComposeRepo(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	cases := []struct {
		name string
		opts gitops.FetchOptions
	}{
		{"flag-injection-url", gitops.FetchOptions{RepoURL: "--upload-pack=touch /tmp/pwn", AllowLocalRepo: true}},
		{"ext-transport", gitops.FetchOptions{RepoURL: "ext::sh -c id"}},
		{"local-path-without-allow", gitops.FetchOptions{RepoURL: repo}},
		{"flag-injection-ref", gitops.FetchOptions{RepoURL: repo, Reference: "-uevil", AllowLocalRepo: true}},
		{"traversal-compose-path", gitops.FetchOptions{RepoURL: repo, ComposePath: "../secret.yaml", AllowLocalRepo: true}},
		{"traversal-additional-path", gitops.FetchOptions{RepoURL: repo, ComposePath: "deploy/compose.yaml", AdditionalPaths: []string{"deploy/../../x.yaml"}, AllowLocalRepo: true}},
		{"absolute-compose-path", gitops.FetchOptions{RepoURL: repo, ComposePath: "/etc/passwd.yaml", AllowLocalRepo: true}},
		{"non-yaml-extension", gitops.FetchOptions{RepoURL: repo, ComposePath: "deploy/stack.env", AllowLocalRepo: true}},
	}
	for _, tc := range cases {
		if _, err := gitops.FetchRepoCompose(ctx, tc.opts, nil); err == nil {
			t.Fatalf("%s: expected security rejection, got nil error", tc.name)
		}
	}
}

func TestV22FetchRedactsCredentialsOnFailure(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git CLI not available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	red := security.NewSecretRedactor()
	_, err := gitops.FetchRepoCompose(ctx, gitops.FetchOptions{
		RepoURL:      "http://127.0.0.1:1/never/exists.git",
		AuthEnabled:  true,
		AuthUsername: "deploy",
		AuthPassword: "ghp_SuperSecretTokenValue123",
	}, red)
	if err == nil {
		t.Fatalf("expected clone failure against closed port")
	}
	if strings.Contains(err.Error(), "ghp_SuperSecretTokenValue123") {
		t.Fatalf("plaintext token leaked in error: %v", err)
	}
}

func TestV22MergeDotEnvAndProvider(t *testing.T) {
	out := gitops.MergeDotEnv("A=1\nB=2\n# comment\n", "B=3\nC=4\n")
	if out != "A=1\nB=3\nC=4\n" {
		t.Fatalf("unexpected merged env: %q", out)
	}
	if gitops.MergeDotEnv("", "") != "" {
		t.Fatalf("expected empty merge for empty inputs")
	}
	if gitops.DetectProvider("https://github.com/org/repo.git") != "github" || gitops.DetectProvider("https://git.example.com/x.git") != "generic" {
		t.Fatalf("unexpected provider detection")
	}
	if n, err := gitops.ValidateRepoReference("refs/tags/v1.0.0"); err != nil || n != "v1.0.0" {
		t.Fatalf("expected tag normalization, got %q %v", n, err)
	}
}
