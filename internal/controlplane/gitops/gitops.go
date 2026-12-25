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
	// PreviewEnv holds extra .env lines for pull request previews. It is write-only: the API accepts it, stores it
	// sealed and only ever reports HasPreviewEnv back.
	PreviewEnv    string `json:"preview_env,omitempty"`
	HasPreviewEnv bool   `json:"has_preview_env"`
	CreatedAt     int64  `json:"created_at"`
}

// WebhookEvent captures normalized push or pull request metadata.
type WebhookEvent struct {
	Provider     string   `json:"provider"`
	Branch       string   `json:"branch"`
	CommitSHA    string   `json:"commit_sha"`
	ChangedFiles []string `json:"changed_files"`
	PREvent      string   `json:"pr_event,omitempty"` // opened, reopened, synchronize, closed, ignored
	PRNumber     int      `json:"pr_number,omitempty"`
	// BaseBranch is the branch a pull request wants to merge into.
	BaseBranch string `json:"base_branch,omitempty"`
	// FromFork is true when the pull request branch lives in another repository, or when the payload does not
	// prove that it lives in the same one.
	FromFork bool `json:"from_fork,omitempty"`
}

// StackPreview links a pull request preview stack to the stack it was created for.
type StackPreview struct {
	StackID       string `json:"stack_id"`
	ParentStackID string `json:"parent_stack_id"`
	PRNumber      int    `json:"pr_number"`
	Branch        string `json:"branch"`
	CreatedAt     int64  `json:"created_at"`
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
		type repoRef struct {
			ID       int64  `json:"id"`
			FullName string `json:"full_name"`
		}
		var pr struct {
			Action      string `json:"action"`
			Number      int    `json:"number"`
			PullRequest struct {
				Head struct {
					Ref  string   `json:"ref"`
					SHA  string   `json:"sha"`
					Repo *repoRef `json:"repo"`
				} `json:"head"`
				Base struct {
					Ref  string   `json:"ref"`
					Repo *repoRef `json:"repo"`
				} `json:"base"`
			} `json:"pull_request"`
		}
		if err := json.Unmarshal(body, &pr); err != nil {
			return nil, fmt.Errorf("parse github pull_request: %w", err)
		}
		// GitHub sends head.repo = null once a fork has been deleted, so a missing repository counts as a fork.
		head, base := pr.PullRequest.Head.Repo, pr.PullRequest.Base.Repo
		sameRepo := head != nil && base != nil &&
			((head.ID != 0 && head.ID == base.ID) || (head.ID == 0 && base.ID == 0 && head.FullName != "" && strings.EqualFold(head.FullName, base.FullName)))
		return &WebhookEvent{
			Provider:   "github",
			Branch:     pr.PullRequest.Head.Ref,
			CommitSHA:  pr.PullRequest.Head.SHA,
			PREvent:    pr.Action,
			PRNumber:   pr.Number,
			BaseBranch: pr.PullRequest.Base.Ref,
			FromFork:   !sameRepo,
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
		`SELECT g.id, g.stack_id, g.provider, g.repo_url, g.branch, g.watch_paths_json, g.pr_preview_enabled, g.created_at,
		        CASE WHEN COALESCE(p.env_enc, '') = '' THEN 0 ELSE 1 END
		 FROM git_sources g LEFT JOIN git_preview_envs p ON p.stack_id = g.stack_id
		 ORDER BY g.created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GitSource{}
	for rows.Next() {
		var gs GitSource
		var wpJSON string
		var prPrev, hasEnv int
		if err := rows.Scan(&gs.ID, &gs.StackID, &gs.Provider, &gs.RepoURL, &gs.Branch, &wpJSON, &prPrev, &gs.CreatedAt, &hasEnv); err != nil {
			return nil, err
		}
		gs.PRPreviewEnabled = prPrev == 1
		gs.HasPreviewEnv = hasEnv == 1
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
			Action          string `json:"action"`
			State           string `json:"state"`
			IID             int    `json:"iid"`
			SourceBranch    string `json:"source_branch"`
			TargetBranch    string `json:"target_branch"`
			SourceProjectID int64  `json:"source_project_id"`
			TargetProjectID int64  `json:"target_project_id"`
			LastCommit      struct {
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
		attrs := raw.ObjectAttributes
		prEv := "synchronize"
		switch {
		case attrs.Action == "close" || attrs.Action == "merge" || attrs.State == "closed" || attrs.State == "merged":
			prEv = "closed"
		case attrs.Action == "open" || attrs.Action == "reopen":
			prEv = "opened"
		case attrs.Action == "approved" || attrs.Action == "unapproved" || attrs.Action == "approval" || attrs.Action == "unapproval":
			// Reviews change no code, so there is nothing to redeploy.
			prEv = "ignored"
		}
		return &WebhookEvent{
			Provider:   "gitlab",
			Branch:     attrs.SourceBranch,
			CommitSHA:  attrs.LastCommit.ID,
			PREvent:    prEv,
			PRNumber:   attrs.IID,
			BaseBranch: attrs.TargetBranch,
			FromFork:   attrs.SourceProjectID == 0 || attrs.SourceProjectID != attrs.TargetProjectID,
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
	action, _ := EvaluateTrigger(gs, ev)
	return action != "", action
}

// EvaluateTrigger decides what a webhook event should start for a Git source: "deploy" for a push to the followed
// branch, "deploy_preview" or "cleanup_preview" for a pull request, or "" together with the reason it was skipped.
//
// A preview is only deployed for a pull request whose branch lives in the same repository and that targets the
// followed branch. Closing a pull request always asks for cleanup, so that a preview is removed even when the
// pull request was retargeted or came from a fork after it was opened.
func EvaluateTrigger(gs *GitSource, ev *WebhookEvent) (action, skipReason string) {
	if ev == nil {
		return "", "event could not be read"
	}
	if ev.PREvent != "" {
		switch ev.PREvent {
		case "opened", "reopened", "synchronize", "closed":
		default:
			return "", "pull request event ignored"
		}
		if !gs.PRPreviewEnabled {
			return "", "pull request previews are disabled for this git source"
		}
		if ev.PRNumber <= 0 {
			return "", "pull request number is missing"
		}
		if ev.PREvent == "closed" {
			return "cleanup_preview", ""
		}
		if ev.FromFork {
			return "", "pull requests from forks are not deployed as previews"
		}
		if ev.BaseBranch != "" && gs.Branch != "" && ev.BaseBranch != gs.Branch {
			return "", fmt.Sprintf("pull request targets %q but this stack follows %q", ev.BaseBranch, gs.Branch)
		}
		if strings.TrimSpace(ev.Branch) == "" {
			return "", "pull request branch is missing"
		}
		return "deploy_preview", ""
	}
	if gs.Branch != "" && gs.Branch != ev.Branch {
		return "", "branch or watch_paths did not match"
	}
	if !MatchesWatchPaths(gs.WatchPaths, ev.ChangedFiles) {
		return "", "branch or watch_paths did not match"
	}
	return "deploy", ""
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

// maxPreviewEnvBytes bounds the extra .env text stored for pull request previews.
const maxPreviewEnvBytes = 64 << 10

// SavePreviewEnv stores the extra .env lines for a stack's pull request previews, sealed with the vault.
// These values are handed to code from pull request branches, so they must never be production secrets.
func (s *Service) SavePreviewEnv(ctx context.Context, stackID, env string, v *vault.Vault) error {
	if len(env) > maxPreviewEnvBytes {
		return fmt.Errorf("preview variables exceed %d bytes", maxPreviewEnvBytes)
	}
	sealed, err := v.SealString(env)
	if err != nil {
		return fmt.Errorf("seal preview variables: %w", err)
	}
	_, err = s.store.Exec(ctx,
		`INSERT INTO git_preview_envs (stack_id, env_enc, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(stack_id) DO UPDATE SET env_enc = excluded.env_enc, updated_at = excluded.updated_at`,
		stackID, sealed, db.NowMillis(),
	)
	return err
}

// DeletePreviewEnv removes the stored preview variables of a stack.
func (s *Service) DeletePreviewEnv(ctx context.Context, stackID string) error {
	_, err := s.store.Exec(ctx, `DELETE FROM git_preview_envs WHERE stack_id = ?`, stackID)
	return err
}

// LoadPreviewEnv returns the preview variables of a stack, or "" when none are stored.
func (s *Service) LoadPreviewEnv(ctx context.Context, stackID string, v *vault.Vault) (string, error) {
	var sealed string
	err := s.store.QueryRow(ctx, `SELECT env_enc FROM git_preview_envs WHERE stack_id = ?`, stackID).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && sealed == "") {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return v.OpenString(sealed)
}

// SavePreviewLink records that stack p.StackID is the preview of pull request p.PRNumber of p.ParentStackID.
func (s *Service) SavePreviewLink(ctx context.Context, p *StackPreview) error {
	if p.CreatedAt == 0 {
		p.CreatedAt = db.NowMillis()
	}
	_, err := s.store.Exec(ctx,
		`INSERT INTO stack_previews (stack_id, parent_stack_id, pr_number, branch, created_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(stack_id) DO UPDATE SET branch = excluded.branch`,
		p.StackID, p.ParentStackID, p.PRNumber, p.Branch, p.CreatedAt,
	)
	return err
}

// GetPreviewByPR returns the preview of a pull request, or nil when there is none.
func (s *Service) GetPreviewByPR(ctx context.Context, parentStackID string, prNumber int) (*StackPreview, error) {
	return s.scanPreview(s.store.QueryRow(ctx,
		`SELECT stack_id, parent_stack_id, pr_number, branch, created_at FROM stack_previews WHERE parent_stack_id = ? AND pr_number = ?`,
		parentStackID, prNumber,
	))
}

// GetPreviewLink returns the preview record of a stack, or nil when the stack is not a pull request preview.
func (s *Service) GetPreviewLink(ctx context.Context, stackID string) (*StackPreview, error) {
	return s.scanPreview(s.store.QueryRow(ctx,
		`SELECT stack_id, parent_stack_id, pr_number, branch, created_at FROM stack_previews WHERE stack_id = ?`, stackID,
	))
}

func (s *Service) scanPreview(row *sql.Row) (*StackPreview, error) {
	var p StackPreview
	err := row.Scan(&p.StackID, &p.ParentStackID, &p.PRNumber, &p.Branch, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// ListPreviews returns the previews of one stack, or of every stack when parentStackID is empty.
func (s *Service) ListPreviews(ctx context.Context, parentStackID string) ([]StackPreview, error) {
	query := `SELECT stack_id, parent_stack_id, pr_number, branch, created_at FROM stack_previews`
	var args []any
	if parentStackID != "" {
		query += ` WHERE parent_stack_id = ?`
		args = append(args, parentStackID)
	}
	rows, err := s.store.Query(ctx, query+` ORDER BY pr_number`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StackPreview{}
	for rows.Next() {
		var p StackPreview
		if err := rows.Scan(&p.StackID, &p.ParentStackID, &p.PRNumber, &p.Branch, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
