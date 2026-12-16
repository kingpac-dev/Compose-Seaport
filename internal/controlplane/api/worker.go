package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kingpac-dev/compose-seaport/internal/agent/composeclient"
	"github.com/kingpac-dev/compose-seaport/internal/agent/proxy"
	"github.com/kingpac-dev/compose-seaport/internal/agent/rollout"
	"github.com/kingpac-dev/compose-seaport/internal/builder/pipeline"
	"github.com/kingpac-dev/compose-seaport/internal/builder/scanner"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/endpoints"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// ExecuteJob processes queued stack lifecycle, GitOps deployment, rollout, and backup jobs across local & mTLS remote nodes.
func (s *Server) ExecuteJob(ctx context.Context, job *queue.Job) error {
	if job == nil {
		return nil
	}
	switch job.JobType {
	case "backup_run":
		return s.executeBackupJob(ctx, job)
	case "build_image":
		return s.executeBuildJob(ctx, job)
	case "gitops_deploy", "gitops_deploy_preview", "gitops_cleanup_preview":
		return s.executeGitOpsJob(ctx, job)
	default:
		return s.executeStackJob(ctx, job)
	}
}

func (s *Server) executeStackJob(ctx context.Context, job *queue.Job) error {
	var p struct {
		StackID string `json:"stack_id"`
		Action  string `json:"action"`
	}
	_ = json.Unmarshal(job.Payload, &p)
	if p.Action == "" {
		p.Action = strings.TrimPrefix(job.JobType, "stack_")
	}
	if p.StackID == "" {
		return nil
	}
	st, err := s.Store.GetStack(ctx, p.StackID)
	if err != nil {
		return err
	}
	broker := s.getLogBroker("stack:" + st.ID)
	orgID, projID, _ := s.Store.GetEnvironmentScope(ctx, st.EnvID)
	extraEnv := s.resolveVaultEnv(ctx, orgID, projID, st.EnvID, st.ID)

	opts := composeclient.DeployOptions{
		StackDir:    st.DiskPath,
		ProjectName: st.Name,
		ExtraEnv:    extraEnv,
	}

	depID := db.NewID()
	now := db.NowMillis()
	_, _ = s.Store.Exec(ctx,
		`INSERT INTO deployments (id, stack_id, trigger_type, commit_sha, pr_number, status, logs_text, created_at) VALUES (?, ?, ?, '', 0, 'running', '', ?)`,
		depID, st.ID, "manual:"+p.Action, now,
	)

	var execErr error
	var collected []string
	sink := func(line string) {
		collected = append(collected, line)
		broker.Publish("stdout", line)
	}

	switch p.Action {
	case "rollout":
		broker.Publish("system", fmt.Sprintf("Starting zero-downtime pre-flight & rolling deployment for %s on %s", st.Name, st.NodeID))
		var readOut struct {
			Files types.StackFiles `json:"files"`
		}
		if rerr := s.callAgent(ctx, st.NodeID, "fs.read_stack", map[string]string{"project": st.ProjectSlug, "stack": st.Name}, &readOut); rerr == nil && readOut.Files.ComposeYAML != "" {
			if issues, verr := rollout.ValidateStaticYAMLPreFlight(readOut.Files.ComposeYAML); verr == nil {
				for _, iss := range issues {
					sink(fmt.Sprintf("[pre-flight %s] service=%s %s: %s", strings.ToUpper(iss.Severity), iss.Service, iss.Field, iss.Message))
				}
			}
		}
		execErr = s.runComposeAction(ctx, st.NodeID, "pull", opts, false, sink)
		if execErr == nil {
			execErr = s.runComposeAction(ctx, st.NodeID, "up", opts, false, sink)
		}
		if execErr == nil {
			st.Status = "running"
			_ = s.Store.UpsertStack(ctx, st)
		}

	case "up":
		broker.Publish("system", fmt.Sprintf("Deploying stack %s on node %s", st.Name, st.NodeID))
		execErr = s.runComposeAction(ctx, st.NodeID, "up", opts, false, sink)
		if execErr == nil {
			st.Status = "running"
			_ = s.Store.UpsertStack(ctx, st)
		}

	case "down":
		broker.Publish("system", fmt.Sprintf("Stopping stack %s on node %s", st.Name, st.NodeID))
		execErr = s.runComposeAction(ctx, st.NodeID, "down", opts, false, sink)
		if execErr == nil {
			st.Status = "stopped"
			_ = s.Store.UpsertStack(ctx, st)
		}

	case "pull":
		broker.Publish("system", fmt.Sprintf("Pulling images for %s on node %s", st.Name, st.NodeID))
		execErr = s.runComposeAction(ctx, st.NodeID, "pull", opts, false, sink)

	case "restart":
		broker.Publish("system", fmt.Sprintf("Restarting stack %s on node %s", st.Name, st.NodeID))
		execErr = s.runComposeAction(ctx, st.NodeID, "restart", opts, false, sink)
		if execErr == nil {
			st.Status = "running"
			_ = s.Store.UpsertStack(ctx, st)
		}

	default:
		execErr = fmt.Errorf("unsupported stack action %q", p.Action)
	}

	depStatus := "completed"
	if execErr != nil {
		depStatus = "failed"
		broker.Publish("stderr", fmt.Sprintf("Action %s failed: %v", p.Action, execErr))
	} else {
		broker.Publish("system", fmt.Sprintf("Action %s completed cleanly for stack %s", p.Action, st.Name))
	}
	logsText := s.Vault.Redactor().Redact(strings.Join(collected, "\n"))
	_, _ = s.Store.Exec(ctx,
		`UPDATE deployments SET status = ?, logs_text = ?, finished_at = ? WHERE id = ?`,
		depStatus, logsText, db.NowMillis(), depID,
	)
	if s.Audit != nil && orgID != "" {
		s.Audit.DispatchNotification(ctx, orgID, fmt.Sprintf("Stack %s (%s)", st.Name, p.Action), fmt.Sprintf("Status: %s on %s", depStatus, st.NodeID))
	}
	return execErr
}

func (s *Server) executeBuildJob(ctx context.Context, job *queue.Job) error {
	var p struct {
		StackID     string `json:"stack_id"`
		Builder     string `json:"builder"`
		ImageTag    string `json:"image_tag"`
		Dockerfile  string `json:"dockerfile"`
		Push        bool   `json:"push"`
		ScanAfter   bool   `json:"scan_after"`
		BuildNodeID string `json:"build_node_id"`
	}
	_ = json.Unmarshal(job.Payload, &p)
	if p.StackID == "" {
		return nil
	}
	st, err := s.Store.GetStack(ctx, p.StackID)
	if err != nil {
		return err
	}
	broker := s.getLogBroker("stack:" + st.ID)
	orgID, projID, _ := s.Store.GetEnvironmentScope(ctx, st.EnvID)
	buildSecrets := s.resolveVaultEnv(ctx, orgID, projID, st.EnvID, st.ID)

	depID := db.NewID()
	_, _ = s.Store.Exec(ctx,
		`INSERT INTO deployments (id, stack_id, trigger_type, commit_sha, pr_number, status, logs_text, created_at) VALUES (?, ?, ?, '', 0, 'running', '', ?)`,
		depID, st.ID, "build:"+p.Builder, db.NowMillis(),
	)

	targetNode := p.BuildNodeID
	if targetNode == "" {
		targetNode = st.NodeID
	}
	req := pipeline.BuildRequest{
		StackID:      st.ID,
		Builder:      p.Builder,
		SourceDir:    st.DiskPath,
		Dockerfile:   p.Dockerfile,
		ImageTag:     p.ImageTag,
		Push:         p.Push,
		BuildSecrets: buildSecrets,
	}

	var collected []string
	var execErr error
	if targetNode == "" || targetNode == "local-node" {
		broker.Publish("system", fmt.Sprintf("Building %s (%s) locally with %s", p.ImageTag, st.Name, p.Builder))
		_, execErr = pipeline.Execute(ctx, req, s.Vault.Redactor(), func(line string) {
			collected = append(collected, line)
			broker.Publish("stdout", line)
		})
		if execErr == nil && p.ScanAfter && p.ImageTag != "" {
			if rep, serr := scanner.ScanImage(ctx, p.ImageTag); serr == nil && rep != nil {
				summaryLine := fmt.Sprintf("[scan %s] %s", rep.Scanner, rep.Summary)
				collected = append(collected, summaryLine)
				broker.Publish("system", summaryLine)
			}
		}
	} else {
		broker.Publish("system", fmt.Sprintf("Dispatching %s build (%s) to Zone 3 node %s", p.Builder, p.ImageTag, targetNode))
		var out struct {
			Logs []string `json:"logs"`
		}
		execErr = s.callAgent(ctx, targetNode, "build.execute", map[string]any{
			"stack_id":      req.StackID,
			"builder":       req.Builder,
			"source_dir":    req.SourceDir,
			"dockerfile":    req.Dockerfile,
			"image_tag":     req.ImageTag,
			"push":          req.Push,
			"build_secrets": req.BuildSecrets,
			"scan_after":    p.ScanAfter,
		}, &out)
		for _, line := range out.Logs {
			line = s.Vault.Redactor().Redact(line)
			collected = append(collected, line)
			broker.Publish("stdout", line)
		}
	}

	depStatus := "completed"
	if execErr != nil {
		depStatus = "failed"
		errLine := fmt.Sprintf("Build failed: %v", execErr)
		collected = append(collected, errLine)
		broker.Publish("stderr", errLine)
	} else {
		broker.Publish("system", fmt.Sprintf("Build completed for %s", p.ImageTag))
	}
	logsText := s.Vault.Redactor().Redact(strings.Join(collected, "\n"))
	_, _ = s.Store.Exec(ctx,
		`UPDATE deployments SET status = ?, logs_text = ?, finished_at = ? WHERE id = ?`,
		depStatus, logsText, db.NowMillis(), depID,
	)
	if s.Audit != nil && orgID != "" {
		s.Audit.DispatchNotification(ctx, orgID, fmt.Sprintf("Build %s (%s)", st.Name, p.ImageTag), fmt.Sprintf("Status: %s on %s", depStatus, targetNode))
	}
	return execErr
}

func (s *Server) executeGitOpsJob(ctx context.Context, job *queue.Job) error {
	var p struct {
		StackID   string `json:"stack_id"`
		CommitSHA string `json:"commit_sha"`
		PRNumber  int    `json:"pr_number"`
	}
	_ = json.Unmarshal(job.Payload, &p)
	if p.StackID == "" {
		return nil
	}
	st, err := s.Store.GetStack(ctx, p.StackID)
	if err != nil {
		return err
	}
	broker := s.getLogBroker("stack:" + st.ID)
	orgID, projID, _ := s.Store.GetEnvironmentScope(ctx, st.EnvID)
	extraEnv := s.resolveVaultEnv(ctx, orgID, projID, st.EnvID, st.ID)
	opts := composeclient.DeployOptions{
		StackDir:    st.DiskPath,
		ProjectName: st.Name,
		ExtraEnv:    extraEnv,
	}

	var collected []string
	sink := func(line string) {
		collected = append(collected, line)
		broker.Publish("stdout", line)
	}

	if job.JobType == "gitops_cleanup_preview" {
		// Tearing down a preview needs no fresh manifests and must work even if the repository is unreachable.
	} else if synced, syncErr := s.syncStackFromGitIfConfigured(ctx, st, p.CommitSHA, sink); syncErr != nil {
		sink("gitops sync error: " + s.Vault.Redactor().Redact(syncErr.Error()))
		return syncErr
	} else if !synced && (st.NodeID == "" || st.NodeID == "local-node") && st.DiskPath != "" {
		if gitBin, gerr := exec.LookPath("git"); gerr == nil {
			if _, statErr := os.Stat(filepath.Join(st.DiskPath, ".git")); statErr == nil {
				cmd := exec.CommandContext(ctx, gitBin, "-C", st.DiskPath, "pull", "--ff-only")
				if out, perr := cmd.CombinedOutput(); perr != nil {
					sink("git pull warning: " + s.Vault.Redactor().Redact(strings.TrimSpace(string(out))))
				} else {
					sink("git pull: " + s.Vault.Redactor().Redact(strings.TrimSpace(string(out))))
				}
			}
		}
	}

	var execErr error
	if job.JobType == "gitops_cleanup_preview" {
		broker.Publish("system", fmt.Sprintf("GitOps cleaning up PR #%d preview for %s", p.PRNumber, st.Name))
		execErr = s.runComposeAction(ctx, st.NodeID, "down", opts, false, sink)
		if execErr == nil {
			st.Status = "stopped"
			_ = s.Store.UpsertStack(ctx, st)
		}
	} else {
		broker.Publish("system", fmt.Sprintf("GitOps deploying %s (commit %s)", st.Name, p.CommitSHA))
		execErr = s.runComposeAction(ctx, st.NodeID, "up", opts, false, sink)
		if execErr == nil {
			st.Status = "running"
			_ = s.Store.UpsertStack(ctx, st)
		}
	}

	status := "completed"
	if execErr != nil {
		status = "failed"
		broker.Publish("stderr", fmt.Sprintf("GitOps deploy failed: %v", execErr))
	}
	_, _ = s.Store.Exec(ctx,
		`INSERT INTO deployments (id, stack_id, trigger_type, commit_sha, pr_number, status, logs_text, created_at, finished_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		db.NewID(), st.ID, job.JobType, p.CommitSHA, p.PRNumber, status, s.Vault.Redactor().Redact(strings.Join(collected, "\n")), job.CreatedAt, db.NowMillis(),
	)
	if s.Audit != nil && orgID != "" {
		s.Audit.DispatchNotification(ctx, orgID, fmt.Sprintf("GitOps %s (%s)", st.Name, job.JobType), fmt.Sprintf("Status: %s", status))
	}
	return execErr
}

func (s *Server) syncStackFromGitIfConfigured(ctx context.Context, st *types.Stack, commitHint string, sink func(string)) (bool, error) {
	if s.GitOps == nil || st == nil {
		return false, nil
	}
	var fetchOpts gitops.FetchOptions
	var hasConfig bool
	if cfg, encPass, err := s.GitOps.GetStackBuildConfig(ctx, st.ID); err == nil && cfg != nil && cfg.RepoURL != "" {
		hasConfig = true
		fetchOpts = gitops.FetchOptions{
			RepoURL:         cfg.RepoURL,
			Reference:       cfg.Reference,
			ComposePath:     cfg.ComposePath,
			AdditionalPaths: cfg.AdditionalPaths,
			AuthEnabled:     cfg.AuthEnabled,
			AuthUsername:    cfg.AuthUsername,
			SkipTLSVerify:   cfg.SkipTLSVerify,
		}
		if cfg.AuthEnabled && encPass != "" && s.Vault != nil {
			plain, derr := s.Vault.OpenString(encPass)
			if derr != nil {
				return false, fmt.Errorf("decrypt git auth credentials: %w", derr)
			}
			fetchOpts.AuthPassword = plain
			s.Vault.Redactor().Add(plain)
		}
	} else {
		var repoURL, branch string
		if qerr := s.Store.QueryRow(ctx, `SELECT repo_url, branch FROM git_sources WHERE stack_id = ? LIMIT 1`, st.ID).Scan(&repoURL, &branch); qerr == nil && repoURL != "" {
			hasConfig = true
			fetchOpts = gitops.FetchOptions{
				RepoURL:   repoURL,
				Reference: branch,
			}
		}
	}
	if !hasConfig {
		return false, nil
	}
	if err := security.ValidateExternalURL(fetchOpts.RepoURL, s.Cfg.AllowPrivateURLs); err != nil {
		return true, fmt.Errorf("blocked gitops repo_url: %w", err)
	}
	res, err := gitops.FetchRepoCompose(ctx, fetchOpts, s.Vault.Redactor())
	if err != nil {
		return true, err
	}
	// Keep .env values edited in Compose Seaport, but let values that came from the repository follow the repository.
	repoEnvBaseline, berr := s.GitOps.LoadRepoEnvBaseline(ctx, st.ID, s.Vault)
	if berr != nil {
		return true, fmt.Errorf("load repository env baseline: %w", berr)
	}
	mergedEnv, composeFilename := res.DotEnv, res.ComposeFilename
	if existing := s.readStackFilesWithRevisionFallback(ctx, st); strings.TrimSpace(existing.ComposeYAML) != "" {
		mergedEnv = gitops.RebaseDotEnv(repoEnvBaseline, res.DotEnv, existing.DotEnv)
		// Writing a second compose file would leave the old one winning Docker Compose discovery.
		composeFilename = existing.ComposeFilename
	}
	files := types.StackFiles{
		ComposeFilename: composeFilename,
		ComposeYAML:     res.ComposeYAML,
		DotEnv:          mergedEnv,
	}
	// GitOps sync only pulls validated compose definitions into File-First storage; privileged runtime flags remain guarded.
	if err := security.ValidateComposeSecurity(files.ComposeYAML, false); err != nil {
		return true, fmt.Errorf("gitops compose security policy blocked sync: %w", err)
	}
	if _, err := s.WriteStackFiles(ctx, st.NodeID, st.ProjectSlug, st.Name, files); err != nil {
		return true, err
	}
	if err := s.GitOps.SaveRepoEnvBaseline(ctx, st.ID, res.DotEnv, s.Vault); err != nil {
		return true, err
	}
	shortSHA := res.CommitSHA
	if len(shortSHA) > 7 {
		shortSHA = shortSHA[:7]
	}
	if res.CommitSHA != "" {
		_ = s.GitOps.UpdateLastCommitSHA(ctx, st.ID, res.CommitSHA)
	}
	msg := "GitOps sync"
	if shortSHA != "" {
		msg = fmt.Sprintf("GitOps sync @ %s", shortSHA)
	} else if commitHint != "" {
		msg = fmt.Sprintf("GitOps sync (%s)", commitHint)
	}
	s.recordStackRevision(ctx, st.ID, "gitops-sync", msg, files)
	sink(fmt.Sprintf("synced %s (%s) from %s", res.ComposePath, res.Branch, fetchOpts.RepoURL))
	return true, nil
}

func (s *Server) executeBackupJob(ctx context.Context, job *queue.Job) error {
	var p struct {
		RunID      string `json:"run_id"`
		ConfigID   string `json:"config_id"`
		StackID    string `json:"stack_id"`
		DBType     string `json:"db_type"`
		DBService  string `json:"db_service"`
		S3Endpoint string `json:"s3_endpoint"`
		S3Bucket   string `json:"s3_bucket"`
	}
	_ = json.Unmarshal(job.Payload, &p)
	st, err := s.Store.GetStack(ctx, p.StackID)
	if err != nil {
		_, _ = s.Store.Exec(ctx, `UPDATE backup_runs SET status = 'failed', message = ? WHERE id = ?`, err.Error(), p.RunID)
		return err
	}
	start := db.NowMillis()
	var res struct {
		SizeBytes int64  `json:"size_bytes"`
		Message   string `json:"message"`
	}
	err = s.callAgent(ctx, st.NodeID, "backup.run", map[string]string{
		"stack_dir":   st.DiskPath,
		"db_type":     p.DBType,
		"db_service":  p.DBService,
		"s3_endpoint": p.S3Endpoint,
		"s3_bucket":   p.S3Bucket,
	}, &res)
	dur := db.NowMillis() - start
	status := "completed"
	msg := res.Message
	if err != nil {
		status = "failed"
		msg = err.Error()
	} else if msg == "" {
		msg = "Backup snapshot executed"
	}
	_, _ = s.Store.Exec(ctx,
		`UPDATE backup_runs SET status = ?, size_bytes = ?, duration_ms = ?, message = ? WHERE id = ?`,
		status, res.SizeBytes, dur, msg, p.RunID,
	)
	return err
}

func (s *Server) resolveVaultEnv(ctx context.Context, orgID, projID, envID, stackID string) map[string]string {
	if s.Vault == nil || orgID == "" {
		return nil
	}
	envMap, err := s.Vault.ResolveScopedEnv(ctx, orgID, projID, envID, stackID)
	if err != nil || len(envMap) == 0 {
		return nil
	}
	return envMap
}

func (s *Server) runComposeAction(ctx context.Context, nodeID, action string, opts composeclient.DeployOptions, removeVolumes bool, logSink func(string)) error {
	if nodeID == "" || nodeID == "local-node" {
		if s.LocalAgent == nil || s.LocalAgent.Compose == nil {
			return fmt.Errorf("local compose runner unavailable")
		}
		wrappedSink := func(line string) {
			if s.Vault != nil {
				line = s.Vault.Redactor().Redact(line)
			}
			if logSink != nil {
				logSink(line)
			}
		}
		switch action {
		case "up":
			return s.LocalAgent.Compose.Up(ctx, opts, wrappedSink)
		case "down":
			return s.LocalAgent.Compose.Down(ctx, opts, removeVolumes)
		case "pull":
			return s.LocalAgent.Compose.Pull(ctx, opts, wrappedSink)
		case "restart":
			return s.LocalAgent.Compose.Restart(ctx, opts, wrappedSink)
		default:
			return fmt.Errorf("unsupported compose action %q", action)
		}
	}

	var rpcMethod string
	var params any = opts
	switch action {
	case "up":
		rpcMethod = "compose.up"
	case "down":
		rpcMethod = "compose.down"
		params = map[string]any{"options": opts, "remove_volumes": removeVolumes}
	case "pull":
		rpcMethod = "compose.pull"
	case "restart":
		rpcMethod = "compose.restart"
	default:
		return fmt.Errorf("unsupported remote compose action %q", action)
	}
	var out struct {
		Logs []string `json:"logs"`
	}
	err := s.callAgent(ctx, nodeID, rpcMethod, params, &out)
	for _, line := range out.Logs {
		if s.Vault != nil {
			line = s.Vault.Redactor().Redact(line)
		}
		if logSink != nil {
			logSink(line)
		}
	}
	return err
}

// ReloadProxyRoutes replays saved reverse proxy routes from DB on startup so Caddy/Traefik preserves state across restarts.
func (s *Server) ReloadProxyRoutes(ctx context.Context) error {
	if s.LocalAgent == nil || s.LocalAgent.Proxy == nil {
		return nil
	}
	rows, err := s.Store.Query(ctx, `
		SELECT r.id, r.stack_id, COALESCE(st.name, ''), r.domains_json, r.upstream_addrs_json, r.enable_tls, r.challenge_type, r.dns_provider,
		       COALESCE(p.geo_region, ''), COALESCE(p.lb_policy, ''), COALESCE(p.health_path, ''), COALESCE(p.health_interval_sec, 0), COALESCE(p.failover_addrs_json, '[]')
		FROM proxy_routes r
		LEFT JOIN stacks st ON st.id = r.stack_id
		LEFT JOIN proxy_route_policies p ON p.route_id = r.id
		WHERE COALESCE(st.node_id, '') IN ('', 'local-node')`)
	if err != nil {
		return err
	}
	type routeRow struct {
		id, stackID, stackName, domJ, upJ, chType, dnsP string
		tlsInt                                          int
		geoRegion, lbPolicy, healthPath, failoverJ      string
		healthIntervalSec                               int
	}
	var scanned []routeRow
	for rows.Next() {
		var rr routeRow
		if err := rows.Scan(
			&rr.id, &rr.stackID, &rr.stackName, &rr.domJ, &rr.upJ, &rr.tlsInt, &rr.chType, &rr.dnsP,
			&rr.geoRegion, &rr.lbPolicy, &rr.healthPath, &rr.healthIntervalSec, &rr.failoverJ,
		); err != nil {
			continue
		}
		scanned = append(scanned, rr)
	}
	rerr := rows.Err()
	_ = rows.Close()
	for _, rr := range scanned {
		var doms, ups, failovers []string
		_ = json.Unmarshal([]byte(rr.domJ), &doms)
		_ = json.Unmarshal([]byte(rr.upJ), &ups)
		_ = json.Unmarshal([]byte(rr.failoverJ), &failovers)
		routeID := rr.stackName
		if routeID == "" {
			routeID = rr.id
		}
		spec := proxy.RouteSpec{
			RouteID:           routeID,
			Domains:           doms,
			UpstreamAddrs:     ups,
			EnableTLS:         rr.tlsInt == 1,
			ChallengeType:     rr.chType,
			DNSProvider:       rr.dnsP,
			GeoRegion:         rr.geoRegion,
			LBPolicy:          rr.lbPolicy,
			HealthCheckPath:   rr.healthPath,
			HealthIntervalSec: rr.healthIntervalSec,
			FailoverAddrs:     failovers,
		}
		if err := s.LocalAgent.Proxy.ApplyRoute(ctx, spec); err != nil {
			log.Printf("warning: replay proxy route %s (%s): %v", rr.id, rr.stackID, err)
		}
	}
	return rerr
}

// SavePersistedOIDC stores OIDC provider configuration in DB with MasterKEK-sealed client_secret.
func (s *Server) SavePersistedOIDC(ctx context.Context, cfg auth.OIDCConfig) error {
	stored := cfg
	if cfg.ClientSecret != "" && s.Vault != nil {
		sealed, err := s.Vault.SealString(cfg.ClientSecret)
		if err != nil {
			return err
		}
		stored.ClientSecret = sealed
	}
	b, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	return s.Store.SetSetting(ctx, "oidc_config", string(b))
}

// LoadPersistedOIDC restores OIDC provider settings from DB at startup.
func (s *Server) LoadPersistedOIDC(ctx context.Context) {
	raw, err := s.Store.GetSetting(ctx, "oidc_config")
	if err != nil || raw == "" {
		return
	}
	var cfg auth.OIDCConfig
	if json.Unmarshal([]byte(raw), &cfg) != nil {
		return
	}
	if strings.HasPrefix(cfg.ClientSecret, "gcm:") && s.Vault != nil {
		if plain, err := s.Vault.OpenString(cfg.ClientSecret); err == nil {
			cfg.ClientSecret = plain
		}
	}
	if err := s.Auth.OIDC.Configure(ctx, cfg); err != nil {
		log.Printf("warning: failed to reload persisted OIDC configuration: %v", err)
	}
}

func (s *Server) resolveReachableTunnelAddr() string {
	host := "seaport-host"
	if s.Cfg != nil && s.Cfg.PublicURL != "" {
		if u, err := url.Parse(s.Cfg.PublicURL); err == nil && u.Hostname() != "" {
			host = u.Hostname()
		}
	}
	if s.Cfg == nil || s.Cfg.TunnelAddr == "" {
		return host + ":8443"
	}
	ta := strings.TrimSpace(s.Cfg.TunnelAddr)
	if strings.HasPrefix(ta, ":") {
		return host + ta
	}
	if strings.HasPrefix(ta, "0.0.0.0:") {
		return host + strings.TrimPrefix(ta, "0.0.0.0")
	}
	return ta
}

func (s *Server) wsOriginPatterns(r *http.Request) []string {
	var patterns []string
	if r != nil && r.Host != "" {
		patterns = append(patterns, r.Host)
	}
	if s.Cfg != nil && s.Cfg.PublicURL != "" {
		if u, err := url.Parse(s.Cfg.PublicURL); err == nil && u.Host != "" {
			patterns = append(patterns, u.Host)
		}
	}
	return patterns
}

func isSecureRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) resolveDefaultOrgIDForClaims(r *http.Request, claims *auth.Claims) string {
	if oid := strings.TrimSpace(r.URL.Query().Get("org_id")); oid != "" {
		return oid
	}
	orgs, err := s.Store.ListOrganizations(r.Context())
	if err != nil || len(orgs) == 0 {
		return ""
	}
	if claims == nil || claims.IsSuperAdmin {
		return orgs[0].ID
	}
	for _, o := range orgs {
		if s.Auth.RBAC.HasAnyOrgRole(r.Context(), claims, o.ID) {
			return o.ID
		}
	}
	return ""
}

// authorizeResourceEndpoint resolves and authorizes explicit endpoint_id or the caller's authorized org's local endpoint.
func (s *Server) authorizeResourceEndpoint(w http.ResponseWriter, r *http.Request, claims *auth.Claims, epID, action string) (*types.Endpoint, bool) {
	if epID != "" {
		ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, epID, action)
		if endpoints.ParseErrIsNotFound(err) {
			writeError(w, http.StatusNotFound, "endpoint not found")
			return nil, false
		}
		if err != nil || !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return nil, false
		}
		return ep, true
	}
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	if orgID == "" {
		if claims != nil && claims.IsSuperAdmin {
			return nil, true
		}
		writeError(w, http.StatusForbidden, "forbidden")
		return nil, false
	}
	eps, err := s.Endpoints.ListEndpoints(r.Context(), endpoints.ListFilter{OrgID: orgID})
	if err != nil {
		writeError(w, http.StatusForbidden, "forbidden")
		return nil, false
	}
	for i := range eps {
		if eps[i].Name == "local" || eps[i].ConnectMode == "socket" {
			ep, ok, aerr := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, eps[i].ID, action)
			if aerr == nil && ok {
				return ep, true
			}
			writeError(w, http.StatusForbidden, "forbidden")
			return nil, false
		}
	}
	// Fallback: check Org RBAC directly if no local endpoint exists yet
	rbacAct := "read"
	if action != "read" {
		rbacAct = "write"
	}
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "endpoint/*", rbacAct) {
		writeError(w, http.StatusForbidden, "forbidden")
		return nil, false
	}
	return nil, true
}

func (s *Server) verifyNodeBelongsToOrg(ctx context.Context, orgID, nodeID string, isSuperAdmin bool) error {
	if nodeID == "" || nodeID == "local-node" {
		if isSuperAdmin {
			return nil
		}
		n, err := s.Store.GetNode(ctx, "local-node")
		if err != nil {
			return nil
		}
		if n.OrgID != orgID && n.OrgID != "" {
			return fmt.Errorf("local-node belongs to another organization")
		}
		return nil
	}
	n, err := s.Store.GetNode(ctx, nodeID)
	if err != nil {
		return fmt.Errorf("node %q not found", nodeID)
	}
	if n.OrgID != orgID {
		return fmt.Errorf("node %q belongs to another organization", nodeID)
	}
	return nil
}

func (s *Server) verifyScopeBelongsToOrg(ctx context.Context, orgID, scopeType, scopeID string) error {
	switch scopeType {
	case "org":
		if scopeID != orgID {
			return fmt.Errorf("scope_id must match org_id for org secret")
		}
		return nil
	case "project":
		p, err := s.Store.GetProject(ctx, scopeID)
		if err != nil || p.OrgID != orgID {
			return fmt.Errorf("project does not belong to organization")
		}
		return nil
	case "env":
		eOrg, _, err := s.Store.GetEnvironmentScope(ctx, scopeID)
		if err != nil || eOrg != orgID {
			return fmt.Errorf("environment does not belong to organization")
		}
		return nil
	case "stack":
		st, err := s.Store.GetStack(ctx, scopeID)
		if err != nil {
			return fmt.Errorf("stack does not belong to organization")
		}
		eOrg, _, err := s.Store.GetEnvironmentScope(ctx, st.EnvID)
		if err != nil || eOrg != orgID {
			return fmt.Errorf("stack does not belong to organization")
		}
		return nil
	default:
		return fmt.Errorf("invalid scope_type %q", scopeType)
	}
}
