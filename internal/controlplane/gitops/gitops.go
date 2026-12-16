package gitops

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/vault"
)

// GitSource represents a linked Git repository & webhook trigger for a stack.
type GitSource struct {
	ID               string   `json:"id"`
	StackID          string   `json:"stack_id"`
	Provider         string   `json:"provider"` // github, gitlab, bitbucket, generic
	RepoURL          string   `json:"repo_url"`
	Branch           string   `json:"branch"`
	WatchPaths       []string `json:"watch_paths"`
	WebhookSecret    string   `json:"webhook_secret,omitempty"`
	PRPreviewEnabled bool     `json:"pr_preview_enabled"`
	CreatedAt        int64    `json:"created_at"`
}

// WebhookEvent captures normalized push or pull request metadata.
type WebhookEvent struct {
	Provider     string   `json:"provider"`
	Branch       string   `json:"branch"`
	CommitSHA    string   `json:"commit_sha"`
	ChangedFiles []string `json:"changed_files"`
	PREvent      string   `json:"pr_event,omitempty"` // opened, synchronize, closed
	PRNumber     int      `json:"pr_number,omitempty"`
}

// VerifyGitHubSignature verifies X-Hub-Signature-256 (sha256=<hex>) using constant-time comparison.
func VerifyGitHubSignature(secret string, payload []byte, signatureHeader string) bool {
	if secret == "" || !strings.HasPrefix(signatureHeader, "sha256=") {
		return false
	}
	gotHex := strings.TrimPrefix(signatureHeader, "sha256=")
	gotMAC, err := hex.DecodeString(gotHex)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	expected := mac.Sum(nil)
	return hmac.Equal(gotMAC, expected)
}

// VerifyGitLabToken verifies X-Gitlab-Token in constant time.
func VerifyGitLabToken(secret, tokenHeader string) bool {
	if secret == "" || tokenHeader == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(secret), []byte(tokenHeader)) == 1
}

// MatchesWatchPaths returns true if watchPaths is empty or any changed file matches a glob pattern.
func MatchesWatchPaths(watchPaths, changedFiles []string) bool {
	if len(watchPaths) == 0 {
		return true
	}
	if len(changedFiles) == 0 {
		return false
	}
	for _, pat := range watchPaths {
		pat = strings.TrimPrefix(strings.TrimSpace(pat), "./")
		if pat == "" {
			continue
		}
		for _, f := range changedFiles {
			f = strings.TrimPrefix(strings.TrimSpace(f), "./")
			if ok, _ := doublestar.Match(pat, f); ok {
				return true
			}
		}
	}
	return false
}

// ParseGitHubPayload extracts branch, commit SHA, changed files, and PR lifecycle from GitHub push/PR JSON.
func ParseGitHubPayload(eventType string, body []byte) (*WebhookEvent, error) {
	if eventType == "pull_request" {
		var pr struct {
			Action      string `json:"action"`
			Number      int    `json:"number"`
			PullRequest struct {
				Head struct {
					Ref string `json:"ref"`
					SHA string `json:"sha"`
				} `json:"head"`
			} `json:"pull_request"`
		}
		if err := json.Unmarshal(body, &pr); err != nil {
			return nil, fmt.Errorf("parse github pull_request: %w", err)
		}
		return &WebhookEvent{
			Provider:  "github",
			Branch:    pr.PullRequest.Head.Ref,
			CommitSHA: pr.PullRequest.Head.SHA,
			PREvent:   pr.Action,
			PRNumber:  pr.Number,
		}, nil
	}

	var push struct {
		Ref     string `json:"ref"`
		After   string `json:"after"`
		Commits []struct {
			Added    []string `json:"added"`
			Modified []string `json:"modified"`
			Removed  []string `json:"removed"`
		} `json:"commits"`
	}
	if err := json.Unmarshal(body, &push); err != nil {
		return nil, fmt.Errorf("parse github push: %w", err)
	}
	var changed []string
	for _, c := range push.Commits {
		changed = append(changed, c.Added...)
		changed = append(changed, c.Modified...)
		changed = append(changed, c.Removed...)
	}
	branch := strings.TrimPrefix(push.Ref, "refs/heads/")
	return &WebhookEvent{
		Provider:     "github",
		Branch:       branch,
		CommitSHA:    push.After,
		ChangedFiles: changed,
	}, nil
}

// Service manages git_sources and deployment trigger records.
type Service struct {
	store *db.DB
}

func NewService(store *db.DB) *Service {
	return &Service{store: store}
}

func (s *Service) UpsertGitSource(ctx context.Context, gs *GitSource) error {
	if gs.ID == "" {
		gs.ID = db.NewID()
	}
	if gs.CreatedAt == 0 {
		gs.CreatedAt = db.NowMillis()
	}
	if gs.Branch == "" {
		gs.Branch = "main"
	}
	if len(gs.WatchPaths) == 0 {
		gs.WatchPaths = []string{}
	}
	wp, _ := json.Marshal(gs.WatchPaths)
	prPrev := 0
	if gs.PRPreviewEnabled {
		prPrev = 1
	}
	var existingID, existingSecret string
	err := s.store.QueryRow(ctx, `SELECT id, webhook_secret_enc FROM git_sources WHERE stack_id = ? LIMIT 1`, gs.StackID).Scan(&existingID, &existingSecret)
	if err == nil {
		gs.ID = existingID
		secretVal := gs.WebhookSecret
		if secretVal == "" {
			secretVal = existingSecret
		}
		_, err = s.store.Exec(ctx,
			`UPDATE git_sources SET provider = ?, repo_url = ?, branch = ?, watch_paths_json = ?, webhook_secret_enc = ?, pr_preview_enabled = ? WHERE id = ?`,
			gs.Provider, gs.RepoURL, gs.Branch, string(wp), secretVal, prPrev, gs.ID,
		)
		return err
	}
	_, err = s.store.Exec(ctx,
		`INSERT INTO git_sources (id, stack_id, provider, repo_url, branch, watch_paths_json, webhook_secret_enc, pr_preview_enabled, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		gs.ID, gs.StackID, gs.Provider, gs.RepoURL, gs.Branch, string(wp), gs.WebhookSecret, prPrev, gs.CreatedAt,
	)
	return err
}

func (s *Service) ListGitSources(ctx context.Context) ([]GitSource, error) {
	rows, err := s.store.Query(ctx,
		`SELECT id, stack_id, provider, repo_url, branch, watch_paths_json, pr_preview_enabled, created_at FROM git_sources ORDER BY created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GitSource{}
	for rows.Next() {
		var gs GitSource
		var wpJSON string
		var prPrev int
		if err := rows.Scan(&gs.ID, &gs.StackID, &gs.Provider, &gs.RepoURL, &gs.Branch, &wpJSON, &prPrev, &gs.CreatedAt); err != nil {
			return nil, err
		}
		gs.PRPreviewEnabled = prPrev == 1
		gs.WatchPaths = []string{}
		_ = json.Unmarshal([]byte(wpJSON), &gs.WatchPaths)
		out = append(out, gs)
	}
	return out, rows.Err()
}

// ParseGitLabPayload extracts branch, commit SHA, changed files, and Merge Request lifecycle from GitLab JSON.
func ParseGitLabPayload(body []byte) (*WebhookEvent, error) {
	var raw struct {
		ObjectKind       string `json:"object_kind"`
		Ref              string `json:"ref"`
		After            string `json:"after"`
		ObjectAttributes struct {
			Action       string `json:"action"`
			State        string `json:"state"`
			IID          int    `json:"iid"`
			SourceBranch string `json:"source_branch"`
			LastCommit   struct {
				ID string `json:"id"`
			} `json:"last_commit"`
		} `json:"object_attributes"`
		Commits []struct {
			Added    []string `json:"added"`
			Modified []string `json:"modified"`
			Removed  []string `json:"removed"`
		} `json:"commits"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("parse gitlab payload: %w", err)
	}
	if raw.ObjectKind == "merge_request" {
		prEv := "synchronize"
		if raw.ObjectAttributes.Action == "close" || raw.ObjectAttributes.Action == "merge" || raw.ObjectAttributes.State == "closed" || raw.ObjectAttributes.State == "merged" {
			prEv = "closed"
		} else if raw.ObjectAttributes.Action == "open" || raw.ObjectAttributes.Action == "reopen" {
			prEv = "opened"
		}
		return &WebhookEvent{
			Provider:  "gitlab",
			Branch:    raw.ObjectAttributes.SourceBranch,
			CommitSHA: raw.ObjectAttributes.LastCommit.ID,
			PREvent:   prEv,
			PRNumber:  raw.ObjectAttributes.IID,
		}, nil
	}
	var changed []string
	for _, c := range raw.Commits {
		changed = append(changed, c.Added...)
		changed = append(changed, c.Modified...)
		changed = append(changed, c.Removed...)
	}
	return &WebhookEvent{
		Provider:     "gitlab",
		Branch:       strings.TrimPrefix(raw.Ref, "refs/heads/"),
		CommitSHA:    raw.After,
		ChangedFiles: changed,
	}, nil
}

func (s *Service) GetGitSourceByStack(ctx context.Context, stackID string) (*GitSource, error) {
	var gs GitSource
	var wpJSON string
	var prPrev int
	err := s.store.QueryRow(ctx,
		`SELECT id, stack_id, provider, repo_url, branch, watch_paths_json, webhook_secret_enc, pr_preview_enabled, created_at
		 FROM git_sources WHERE stack_id = ? ORDER BY created_at DESC LIMIT 1`, stackID,
	).Scan(&gs.ID, &gs.StackID, &gs.Provider, &gs.RepoURL, &gs.Branch, &wpJSON, &gs.WebhookSecret, &prPrev, &gs.CreatedAt)
	if err != nil {
		return nil, err
	}
	gs.PRPreviewEnabled = prPrev == 1
	_ = json.Unmarshal([]byte(wpJSON), &gs.WatchPaths)
	return &gs, nil
}

// ShouldTrigger evaluates branch matching, PR preview lifecycle, and watch paths.
func ShouldTrigger(gs *GitSource, ev *WebhookEvent) (trigger bool, previewAction string) {
	if ev == nil {
		return false, ""
	}
	if ev.PREvent != "" {
		if !gs.PRPreviewEnabled {
			return false, ""
		}
		switch ev.PREvent {
		case "opened", "reopened", "synchronize":
			return true, "deploy_preview"
		case "closed":
			return true, "cleanup_preview"
		default:
			return false, ""
		}
	}
	if gs.Branch != "" && gs.Branch != ev.Branch {
		return false, ""
	}
	if !MatchesWatchPaths(gs.WatchPaths, ev.ChangedFiles) {
		return false, ""
	}
	return true, "deploy"
}

// StackBuildConfig persists build-method and Git repository settings for a stack without leaking secrets.
type StackBuildConfig struct {
	StackID         string   `json:"stack_id"`
	BuildMethod     string   `json:"build_method"` // web_editor, upload, git_repository, custom_template
	RepoURL         string   `json:"repo_url,omitempty"`
	Reference       string   `json:"reference,omitempty"`
	ComposePath     string   `json:"compose_path,omitempty"`
	AdditionalPaths []string `json:"additional_paths,omitempty"`
	AuthEnabled     bool     `json:"auth_enabled"`
	AuthUsername    string   `json:"auth_username,omitempty"`
	HasAuthPassword bool     `json:"has_auth_password"`
	SkipTLSVerify   bool     `json:"skip_tls_verify"`
	GitOpsUpdates   bool     `json:"gitops_updates"`
	LastCommitSHA   string   `json:"last_commit_sha,omitempty"`
	AccessMode      string   `json:"access_mode"` // administrators, restricted
	UpdatedAt       int64    `json:"updated_at"`
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// UpsertStackBuildConfig saves a stack's build method configuration, sealing any Git auth password with Envelope Vault.
func (s *Service) UpsertStackBuildConfig(ctx context.Context, cfg *StackBuildConfig, authPasswordPlain string, v *vault.Vault) error {
	if cfg.StackID == "" {
		return fmt.Errorf("stack_id is required")
	}
	if cfg.BuildMethod == "" {
		cfg.BuildMethod = "web_editor"
	}
	if cfg.AccessMode == "" {
		cfg.AccessMode = "restricted"
	}
	if len(cfg.AdditionalPaths) == 0 {
		cfg.AdditionalPaths = []string{}
	}
	addJSON, _ := json.Marshal(cfg.AdditionalPaths)
	now := db.NowMillis()
	cfg.UpdatedAt = now

	var sealedPass string
	if cfg.AuthEnabled {
		if authPasswordPlain != "" {
			if v == nil {
				return fmt.Errorf("vault is required to seal git auth password")
			}
			enc, err := v.SealString(authPasswordPlain)
			if err != nil {
				return fmt.Errorf("seal git auth password: %w", err)
			}
			v.Redactor().Add(authPasswordPlain)
			sealedPass = enc
			cfg.HasAuthPassword = true
		} else {
			var existingPass string
			_ = s.store.QueryRow(ctx, `SELECT auth_password_enc FROM git_stack_configs WHERE stack_id = ?`, cfg.StackID).Scan(&existingPass)
			sealedPass = existingPass
			cfg.HasAuthPassword = existingPass != ""
		}
	} else {
		cfg.AuthUsername = ""
		cfg.HasAuthPassword = false
	}

	_, err := s.store.Exec(ctx,
		`INSERT INTO git_stack_configs (
			stack_id, build_method, repo_url, reference, compose_path, additional_paths_json,
			auth_enabled, auth_username, auth_password_enc, skip_tls_verify,
			gitops_updates, last_commit_sha, access_mode, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(stack_id) DO UPDATE SET
			build_method = excluded.build_method,
			repo_url = excluded.repo_url,
			reference = excluded.reference,
			compose_path = excluded.compose_path,
			additional_paths_json = excluded.additional_paths_json,
			auth_enabled = excluded.auth_enabled,
			auth_username = excluded.auth_username,
			auth_password_enc = CASE WHEN excluded.auth_enabled = 1 AND excluded.auth_password_enc != '' THEN excluded.auth_password_enc WHEN excluded.auth_enabled = 0 THEN '' ELSE git_stack_configs.auth_password_enc END,
			skip_tls_verify = excluded.skip_tls_verify,
			gitops_updates = excluded.gitops_updates,
			last_commit_sha = CASE WHEN excluded.last_commit_sha != '' THEN excluded.last_commit_sha ELSE git_stack_configs.last_commit_sha END,
			access_mode = excluded.access_mode,
			updated_at = excluded.updated_at`,
		cfg.StackID, cfg.BuildMethod, cfg.RepoURL, cfg.Reference, cfg.ComposePath, string(addJSON),
		boolToInt(cfg.AuthEnabled), cfg.AuthUsername, sealedPass, boolToInt(cfg.SkipTLSVerify),
		boolToInt(cfg.GitOpsUpdates), cfg.LastCommitSHA, cfg.AccessMode, now,
	)
	return err
}

// GetStackBuildConfig loads a stack's build config and its sealed password ciphertext (for internal worker use).
func (s *Service) GetStackBuildConfig(ctx context.Context, stackID string) (*StackBuildConfig, string, error) {
	var cfg StackBuildConfig
	var addJSON, encPass string
	var authEn, skipTLS, gitopsUp int
	err := s.store.QueryRow(ctx,
		`SELECT stack_id, build_method, repo_url, reference, compose_path, additional_paths_json,
		        auth_enabled, auth_username, auth_password_enc, skip_tls_verify,
		        gitops_updates, last_commit_sha, access_mode, updated_at
		 FROM git_stack_configs WHERE stack_id = ?`, stackID,
	).Scan(
		&cfg.StackID, &cfg.BuildMethod, &cfg.RepoURL, &cfg.Reference, &cfg.ComposePath, &addJSON,
		&authEn, &cfg.AuthUsername, &encPass, &skipTLS,
		&gitopsUp, &cfg.LastCommitSHA, &cfg.AccessMode, &cfg.UpdatedAt,
	)
	if err != nil {
		return nil, "", err
	}
	cfg.AuthEnabled = authEn == 1
	cfg.HasAuthPassword = encPass != ""
	cfg.SkipTLSVerify = skipTLS == 1
	cfg.GitOpsUpdates = gitopsUp == 1
	cfg.AdditionalPaths = []string{}
	_ = json.Unmarshal([]byte(addJSON), &cfg.AdditionalPaths)
	return &cfg, encPass, nil
}

// UpdateLastCommitSHA records the latest synced Git commit hash for a stack.
func (s *Service) UpdateLastCommitSHA(ctx context.Context, stackID, sha string) error {
	_, err := s.store.Exec(ctx,
		`UPDATE git_stack_configs SET last_commit_sha = ?, updated_at = ? WHERE stack_id = ?`,
		sha, db.NowMillis(), stackID,
	)
	return err
}

// SyncBuildConfigFromSource aligns a Git-built stack with an edited git_sources row and turns webhook updates on.
// Stored credentials are dropped when the repository moves to another origin so they can never be sent there.
func (s *Service) SyncBuildConfigFromSource(ctx context.Context, gs *GitSource, v *vault.Vault) error {
	cfg, _, err := s.GetStackBuildConfig(ctx, gs.StackID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && cfg.RepoURL == "") {
		return nil
	}
	if err != nil {
		return err
	}
	if !sameOrigin(cfg.RepoURL, gs.RepoURL) {
		cfg.AuthEnabled = false
		cfg.SkipTLSVerify = false
	}
	cfg.RepoURL = gs.RepoURL
	if cur, rerr := ValidateRepoReference(cfg.Reference); rerr != nil || cur != gs.Branch {
		cfg.Reference = gs.Branch
	}
	cfg.GitOpsUpdates = true
	return s.UpsertStackBuildConfig(ctx, cfg, "", v)
}

func sameOrigin(a, b string) bool {
	ua, err1 := url.Parse(strings.TrimSpace(a))
	ub, err2 := url.Parse(strings.TrimSpace(b))
	return err1 == nil && err2 == nil && strings.EqualFold(ua.Scheme, ub.Scheme) && strings.EqualFold(ua.Host, ub.Host)
}

// SaveRepoEnvBaseline stores the repository .env of the last sync (sealed) for the next three-way merge.
func (s *Service) SaveRepoEnvBaseline(ctx context.Context, stackID, repoEnv string, v *vault.Vault) error {
	sealed, err := v.SealString(repoEnv)
	if err != nil {
		return fmt.Errorf("seal repository env baseline: %w", err)
	}
	_, err = s.store.Exec(ctx,
		`INSERT INTO git_stack_env_baselines (stack_id, repo_env_enc, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(stack_id) DO UPDATE SET repo_env_enc = excluded.repo_env_enc, updated_at = excluded.updated_at`,
		stackID, sealed, db.NowMillis(),
	)
	return err
}

// LoadRepoEnvBaseline returns the repository .env recorded by the last sync, or "" when none exists.
func (s *Service) LoadRepoEnvBaseline(ctx context.Context, stackID string, v *vault.Vault) (string, error) {
	var sealed string
	err := s.store.QueryRow(ctx, `SELECT repo_env_enc FROM git_stack_env_baselines WHERE stack_id = ?`, stackID).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return v.OpenString(sealed)
}
