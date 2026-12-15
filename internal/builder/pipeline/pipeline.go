package pipeline

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/kingpac-dev/compose-seaport/pkg/security"
)

// BuildRequest defines parameters for building an image in Zone 3 (or local build).
type BuildRequest struct {
	StackID      string            `json:"stack_id"`
	Builder      string            `json:"builder"` // railpack, dockerfile, compose
	SourceDir    string            `json:"source_dir"`
	Dockerfile   string            `json:"dockerfile,omitempty"`
	ImageTag     string            `json:"image_tag"`
	Push         bool              `json:"push"`
	BuildSecrets map[string]string `json:"build_secrets,omitempty"`
}

// BuildResult summarizes build output and disk GC status.
type BuildResult struct {
	ImageTag     string `json:"image_tag"`
	Builder      string `json:"builder"`
	GCRan        bool   `json:"gc_ran"`
	Success      bool   `json:"success"`
}

const MinBuildKitFreeBytes uint64 = 10 << 30 // 10 GB reserve per spec

// BuildCommandPlan builds the exact argv slice for exec.CommandContext (zero sh -c).
func BuildCommandPlan(req BuildRequest, secretFiles map[string]string) (bin string, args []string, err error) {
	if req.SourceDir == "" || req.ImageTag == "" {
		return "", nil, fmt.Errorf("source_dir and image_tag are required")
	}
	if strings.HasPrefix(req.ImageTag, "-") || strings.ContainsAny(req.ImageTag, " \t\r\n") {
		return "", nil, fmt.Errorf("invalid image_tag %q", req.ImageTag)
	}
	if req.Dockerfile != "" {
		if strings.HasPrefix(req.Dockerfile, "-") || strings.ContainsAny(req.Dockerfile, "\r\n\x00") || filepath.IsAbs(req.Dockerfile) {
			return "", nil, fmt.Errorf("invalid dockerfile path %q", req.Dockerfile)
		}
		cleanedDF := filepath.Clean(req.Dockerfile)
		if cleanedDF == ".." || strings.HasPrefix(cleanedDF, ".."+string(filepath.Separator)) || strings.Contains(filepath.ToSlash(cleanedDF), "/../") {
			return "", nil, fmt.Errorf("invalid dockerfile traversal %q", req.Dockerfile)
		}
	}
	for k := range secretFiles {
		if containsBadChars(k) {
			return "", nil, fmt.Errorf("invalid build secret key %q", k)
		}
	}
	switch req.Builder {
	case "railpack", "":
		args = []string{"build", req.SourceDir, "--name", req.ImageTag}
		for k, path := range secretFiles {
			args = append(args, "--secret", fmt.Sprintf("id=%s,src=%s", k, path))
		}
		return "railpack", args, nil

	case "dockerfile":
		df := req.Dockerfile
		if df == "" {
			df = filepath.Join(req.SourceDir, "Dockerfile")
		}
		args = []string{"buildx", "build", "-f", df, "-t", req.ImageTag}
		for k, path := range secretFiles {
			args = append(args, "--secret", fmt.Sprintf("id=%s,src=%s", k, path))
		}
		if req.Push {
			args = append(args, "--push")
		}
		args = append(args, req.SourceDir)
		return "docker", args, nil

	case "compose":
		args = []string{"compose", "--project-directory", req.SourceDir, "build"}
		return "docker", args, nil

	default:
		return "", nil, fmt.Errorf("unsupported builder %q", req.Builder)
	}
}

// Execute runs a Railpack / Dockerfile / Compose build using BuildKit secret mounts
// so secrets are never baked into image layers, and runs BuildKit GC if needed.
func Execute(ctx context.Context, req BuildRequest, redactor *security.SecretRedactor, logSink func(string)) (*BuildResult, error) {
	secretDir, err := os.MkdirTemp("", "seaport-build-secrets-*")
	if err != nil {
		return nil, fmt.Errorf("create temp secret dir: %w", err)
	}
	defer os.RemoveAll(secretDir)

	secretFiles := map[string]string{}
	for k, v := range req.BuildSecrets {
		if err := security.ValidateName("secret", stringsToLowerKey(k)); err != nil {
			// Still allow uppercase env keys, reject path separators
			if containsBadChars(k) {
				return nil, fmt.Errorf("invalid build secret key %q", k)
			}
		}
		if redactor != nil {
			redactor.Add(v)
		}
		p := filepath.Join(secretDir, k)
		if err := os.WriteFile(p, []byte(v), 0o600); err != nil {
			return nil, fmt.Errorf("write build secret file: %w", err)
		}
		secretFiles[k] = p
	}

	bin, args, err := BuildCommandPlan(req, secretFiles)
	if err != nil {
		return nil, err
	}

	if err := runCommand(ctx, req.SourceDir, bin, args, redactor, logSink); err != nil {
		return nil, err
	}

	if req.Push && req.Builder == "railpack" {
		if err := runCommand(ctx, req.SourceDir, "docker", []string{"push", req.ImageTag}, redactor, logSink); err != nil {
			return nil, err
		}
	}

	// Best-effort BuildKit GC keeping >= 10GB free
	gcRan := false
	if _, err := exec.LookPath("docker"); err == nil {
		_ = exec.CommandContext(ctx, "docker", "builder", "prune", "--reserved-space", "10GB", "-f").Run()
		gcRan = true
	}

	return &BuildResult{
		ImageTag: req.ImageTag,
		Builder:  req.Builder,
		GCRan:    gcRan,
		Success:  true,
	}, nil
}

func runCommand(ctx context.Context, dir, bin string, args []string, redactor *security.SecretRedactor, logSink func(string)) error {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", bin, err)
	}
	var wg sync.WaitGroup
	var sinkMu sync.Mutex
	pipeFn := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if redactor != nil {
				line = redactor.Redact(line)
			}
			if logSink != nil {
				sinkMu.Lock()
				logSink(line)
				sinkMu.Unlock()
			}
		}
	}
	wg.Add(2)
	go pipeFn(stdout)
	go pipeFn(stderr)
	wg.Wait()
	return cmd.Wait()
}

func stringsToLowerKey(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out = append(out, c)
	}
	return string(out)
}

func containsBadChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '/' || s[i] == '\\' || s[i] == 0 || s[i] == '.' || s[i] == ',' || s[i] == '=' || s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r' {
			return true
		}
	}
	return s == ""
}
