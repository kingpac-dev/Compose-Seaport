package gitops

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"gopkg.in/yaml.v3"
)

const maxComposeFileBytes = 4 << 20 // 4 MiB per compose/env file

// defaultComposeCandidates follows Docker Compose discovery order when no compose path is configured.
var defaultComposeCandidates = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

// FetchOptions configures a secure Git shallow clone and Compose extraction.
type FetchOptions struct {
	RepoURL         string
	Reference       string
	ComposePath     string
	AdditionalPaths []string
	AuthEnabled     bool
	AuthUsername    string
	AuthPassword    string
	SkipTLSVerify   bool
	AllowLocalRepo  bool // MUST stay false outside local unit tests
}

// FetchResult holds extracted Compose manifests and metadata from a Git clone.
type FetchResult struct {
	ComposeFilename string
	ComposeYAML     string
	DotEnv          string
	CommitSHA       string
	Branch          string
	ComposePath     string
	// WatchPaths lists every repository file that influences this stack (compose files and .env candidates).
	WatchPaths []string
}

// DetectProvider infers a Git provider identifier from repository URL.
func DetectProvider(repoURL string) string {
	low := strings.ToLower(strings.TrimSpace(repoURL))
	switch {
	case strings.Contains(low, "github.com"):
		return "github"
	case strings.Contains(low, "gitlab"):
		return "gitlab"
	case strings.Contains(low, "bitbucket"):
		return "bitbucket"
	default:
		return "generic"
	}
}

// ValidateRepoReference validates a Git branch/tag or refs/* string against flag/control injection
// and returns the normalized branch/tag name suitable for git clone --branch.
func ValidateRepoReference(ref string) (normalized string, err error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "-") || strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, " \t\r\n\x00\\") {
		return "", fmt.Errorf("invalid repository reference %q", ref)
	}
	trimmed = strings.TrimPrefix(trimmed, "refs/heads/")
	trimmed = strings.TrimPrefix(trimmed, "refs/tags/")
	if trimmed == "" || strings.HasPrefix(trimmed, "-") {
		return "", fmt.Errorf("invalid repository reference %q", ref)
	}
	return trimmed, nil
}

// ValidateRepoFilePath cleans a repository-relative YAML path and blocks traversal/flag injection.
func ValidateRepoFilePath(raw string) (string, error) {
	norm := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if norm == "" {
		return "", fmt.Errorf("compose path is required")
	}
	if strings.ContainsRune(norm, 0) || strings.HasPrefix(norm, "-") {
		return "", fmt.Errorf("invalid compose path %q", raw)
	}
	if strings.HasPrefix(norm, "/") {
		return "", fmt.Errorf("compose path %q must be relative to repository root", raw)
	}
	cleaned := path.Clean(norm)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", fmt.Errorf("compose path %q escapes repository root", raw)
	}
	low := strings.ToLower(cleaned)
	if !strings.HasSuffix(low, ".yml") && !strings.HasSuffix(low, ".yaml") {
		return "", fmt.Errorf("compose path %q must end with .yml or .yaml", raw)
	}
	return cleaned, nil
}

func validateRepoURLSyntax(raw string, allowLocal bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("repository url is required")
	}
	if strings.HasPrefix(trimmed, "-") || strings.ContainsAny(trimmed, " \t\r\n\x00") {
		return "", fmt.Errorf("invalid repository url")
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "ext::") {
		return "", fmt.Errorf("forbidden git transport protocol")
	}
	if allowLocal {
		if _, err := os.Stat(trimmed); err == nil {
			return trimmed, nil
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "file://") {
			return trimmed, nil
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid repository url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("repository url must use http or https")
	}
	if u.Host == "" {
		return "", fmt.Errorf("repository url missing host")
	}
	return trimmed, nil
}

// FetchRepoCompose performs a shallow git clone into a temporary directory, safely reads files
// through os.OpenRoot (blocking symlink escapes), deep-merges any additional compose paths, and cleans up.
func FetchRepoCompose(ctx context.Context, opts FetchOptions, redactor *security.SecretRedactor) (*FetchResult, error) {
	redact := func(s string) string {
		if redactor == nil {
			return s
		}
		return redactor.Redact(s)
	}

	repoURL, err := validateRepoURLSyntax(opts.RepoURL, opts.AllowLocalRepo)
	if err != nil {
		return nil, err
	}
	branch, err := ValidateRepoReference(opts.Reference)
	if err != nil {
		return nil, err
	}
	explicitPath := strings.TrimSpace(opts.ComposePath) != ""
	primaryPath := strings.TrimSpace(opts.ComposePath)
	if primaryPath == "" {
		primaryPath = defaultComposeCandidates[0]
	}
	primaryPath, err = ValidateRepoFilePath(primaryPath)
	if err != nil {
		return nil, err
	}
	addPaths := make([]string, 0, len(opts.AdditionalPaths))
	for _, ap := range opts.AdditionalPaths {
		if strings.TrimSpace(ap) == "" {
			continue
		}
		cleaned, apErr := ValidateRepoFilePath(ap)
		if apErr != nil {
			return nil, apErr
		}
		addPaths = append(addPaths, cleaned)
	}

	gitBin, err := exec.LookPath("git")
	if err != nil {
		return nil, fmt.Errorf("git CLI is required on control plane host: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "seaport-git-*")
	if err != nil {
		return nil, fmt.Errorf("create temp clone dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	env := make([]string, 0, len(os.Environ())+10)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GIT_CONFIG_") || strings.HasPrefix(kv, "GIT_ALLOW_PROTOCOL=") || strings.HasPrefix(kv, "GIT_TERMINAL_PROMPT=") {
			continue
		}
		env = append(env, kv)
	}
	allowProto := "http:https"
	if opts.AllowLocalRepo {
		allowProto = "http:https:file"
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL="+allowProto)

	// Redirects could bypass the caller's SSRF check or forward credentials to another host.
	cfgPairs := [][2]string{{"http.followRedirects", "false"}}
	if opts.AuthEnabled && opts.AuthPassword != "" {
		user := strings.TrimSpace(opts.AuthUsername)
		if user == "" {
			user = "oauth2"
		}
		token := base64.StdEncoding.EncodeToString([]byte(user + ":" + opts.AuthPassword))
		if redactor != nil {
			redactor.Add(opts.AuthPassword)
			redactor.Add(token)
		}
		cfgPairs = append(cfgPairs, [2]string{"http.extraHeader", "Authorization: Basic " + token})
	}
	if opts.SkipTLSVerify {
		cfgPairs = append(cfgPairs, [2]string{"http.sslVerify", "false"})
	}
	env = append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(cfgPairs)))
	for i, pair := range cfgPairs {
		env = append(env,
			fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, pair[0]),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, pair[1]),
		)
	}

	args := []string{"clone", "--depth", "1", "--single-branch", "--no-tags"}
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	args = append(args, "--", repoURL, tmpDir)

	cmd := exec.CommandContext(ctx, gitBin, args...)
	cmd.Env = env
	if out, cerr := cmd.CombinedOutput(); cerr != nil {
		msg := redact(strings.TrimSpace(string(out)))
		if strings.Contains(msg, "returned error: 30") {
			msg += " (the server redirected the request; use the final repository URL, usually ending in .git)"
		}
		return nil, fmt.Errorf("git clone failed: %s", msg)
	}

	revCmd := exec.CommandContext(ctx, gitBin, "-C", tmpDir, "rev-parse", "HEAD")
	revCmd.Env = env
	commitSHA := ""
	if revOut, rerr := revCmd.Output(); rerr == nil {
		commitSHA = strings.TrimSpace(string(revOut))
	}
	if branch == "" {
		brCmd := exec.CommandContext(ctx, gitBin, "-C", tmpDir, "rev-parse", "--abbrev-ref", "HEAD")
		brCmd.Env = env
		if brOut, berr := brCmd.Output(); berr == nil {
			branch = strings.TrimSpace(string(brOut))
		}
	}

	root, err := os.OpenRoot(tmpDir)
	if err != nil {
		return nil, fmt.Errorf("open cloned root: %w", err)
	}
	defer root.Close()

	composeBytes, resolvedPath, err := readRootComposeFile(root, primaryPath, explicitPath)
	if err != nil {
		return nil, err
	}

	finalYAML := string(composeBytes)
	if len(addPaths) > 0 {
		var merged map[string]any
		if uerr := yaml.Unmarshal(composeBytes, &merged); uerr != nil {
			return nil, fmt.Errorf("parse %s: %w", resolvedPath, uerr)
		}
		if merged == nil {
			merged = map[string]any{}
		}
		for _, ap := range addPaths {
			extraBytes, rerr := readRootFileCapped(root, ap, maxComposeFileBytes)
			if rerr != nil {
				return nil, fmt.Errorf("read additional compose path %q: %w", ap, rerr)
			}
			var overlay map[string]any
			if uerr := yaml.Unmarshal(extraBytes, &overlay); uerr != nil {
				return nil, fmt.Errorf("parse additional compose path %q: %w", ap, uerr)
			}
			merged = mergeComposeFiles(merged, overlay)
		}
		marshaled, merr := yaml.Marshal(merged)
		if merr != nil {
			return nil, fmt.Errorf("marshal merged compose: %w", merr)
		}
		finalYAML = string(marshaled)
	}

	var dotEnv string
	envCandidates := []string{}
	dir := path.Dir(resolvedPath)
	if dir != "." && dir != "" {
		envCandidates = append(envCandidates, path.Join(dir, "stack.env"), path.Join(dir, ".env"))
	}
	envCandidates = append(envCandidates, "stack.env", ".env")
	for _, cand := range envCandidates {
		if raw, rerr := readRootFileCapped(root, cand, maxComposeFileBytes); rerr == nil {
			dotEnv = string(raw)
			break
		}
	}

	targetFilename := path.Base(resolvedPath)
	if err := security.ValidateStackFilename(targetFilename); err != nil {
		targetFilename = "compose.yaml"
	}

	return &FetchResult{
		ComposeFilename: targetFilename,
		ComposeYAML:     finalYAML,
		DotEnv:          dotEnv,
		CommitSHA:       commitSHA,
		Branch:          branch,
		ComposePath:     resolvedPath,
		WatchPaths:      append(append([]string{resolvedPath}, addPaths...), envCandidates...),
	}, nil
}

func readRootComposeFile(root *os.Root, primaryPath string, explicit bool) ([]byte, string, error) {
	if raw, err := readRootFileCapped(root, primaryPath, maxComposeFileBytes); err == nil {
		return raw, primaryPath, nil
	} else if explicit {
		return nil, "", fmt.Errorf("read compose path %q: %w", primaryPath, err)
	}
	for _, candidate := range defaultComposeCandidates {
		if raw, err := readRootFileCapped(root, candidate, maxComposeFileBytes); err == nil {
			return raw, candidate, nil
		}
	}
	return nil, "", fmt.Errorf("compose file not found (tried %s)", strings.Join(defaultComposeCandidates, ", "))
}

func readRootFileCapped(root *os.Root, relPath string, limit int64) ([]byte, error) {
	osRel := filepath.FromSlash(relPath)
	f, err := root.Open(osRel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file %q exceeds %d bytes", relPath, limit)
	}
	return data, nil
}

func deepMergeYAML(base, overlay map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(overlay))
	for k, v := range base {
		out[k] = v
	}
	for k, ov := range overlay {
		if baseMap, ok := out[k].(map[string]any); ok {
			if ovMap, ok2 := ov.(map[string]any); ok2 {
				out[k] = deepMergeYAML(baseMap, ovMap)
				continue
			}
		}
		out[k] = ov
	}
	return out
}
