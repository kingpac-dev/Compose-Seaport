package api

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"

	"github.com/kingpac-dev/compose-seaport/internal/agent/composeclient"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// A pull request preview is a stack of its own: separate folder, Compose project, volumes and networks, named
// "<stack>-pr-<number>". It never receives Vault secrets, because it runs code nobody has reviewed yet.

type previewJobPayload struct {
	StackID   string `json:"stack_id"` // the stack the pull request belongs to, never the preview
	CommitSHA string `json:"commit_sha"`
	PRNumber  int    `json:"pr_number"`
	Branch    string `json:"branch"`
}

// previewOptInSetting marks that pull request previews were switched off once after the upgrade that made them
// real. Earlier releases stored "enabled" for every Git source saved from the Projects page, because the form
// always sent it, so that value never was anybody's decision.
const previewOptInSetting = "pr_preview_opt_in_reset"

// ApplyUpgradeDefaults runs one-time data corrections at startup. It is safe to call on every start.
func (s *Server) ApplyUpgradeDefaults(ctx context.Context) error {
	if done, _ := s.Store.GetSetting(ctx, previewOptInSetting); done != "" {
		return nil
	}
	res, err := s.Store.Exec(ctx, `UPDATE git_sources SET pr_preview_enabled = 0 WHERE pr_preview_enabled <> 0`)
	if err != nil {
		return fmt.Errorf("switch pull request previews to opt-in: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		log.Printf("pull request previews are now opt-in: switched them off for %d Git source(s); enable them per source under Projects & PaaS -> GitOps", n)
	}
	return s.Store.SetSetting(ctx, previewOptInSetting, "done")
}

// previewFIFOKey serializes every job of one preview without holding up jobs of the stack it belongs to.
func previewFIFOKey(nodeID, parentStackID string, prNumber int) string {
	return fmt.Sprintf("%s:%s:pr-%d", nodeID, parentStackID, prNumber)
}

// stackFIFOKey returns the queue key for jobs of a stack. Actions on a preview share the key of its webhook jobs.
func (s *Server) stackFIFOKey(ctx context.Context, st *types.Stack) string {
	if link := s.previewLink(ctx, st.ID); link != nil {
		return previewFIFOKey(st.NodeID, link.ParentStackID, link.PRNumber)
	}
	return st.NodeID + ":" + st.ID
}

// previewLink returns the preview record of a stack, or nil for an ordinary stack.
func (s *Server) previewLink(ctx context.Context, stackID string) *gitops.StackPreview {
	if s.GitOps == nil || stackID == "" {
		return nil
	}
	link, err := s.GitOps.GetPreviewLink(ctx, stackID)
	if err != nil {
		return nil
	}
	return link
}

// requireAgentCapability fails when a remote agent is too old for a feature. Older agents ignore options they do
// not know, which for previews would silently drop the isolation.
func (s *Server) requireAgentCapability(ctx context.Context, nodeID, capability string) error {
	if nodeID == "" || nodeID == "local-node" {
		return nil
	}
	var out struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := s.callAgent(ctx, nodeID, "ping", map[string]string{}, &out); err != nil {
		return fmt.Errorf("node %s is not reachable: %w", nodeID, err)
	}
	for _, c := range out.Capabilities {
		if c == capability {
			return nil
		}
	}
	return fmt.Errorf("the agent on node %s does not support %s; upgrade the agent to the current release", nodeID, capability)
}

func (s *Server) enqueuePreviewCleanup(ctx context.Context, parent *types.Stack, prNumber int, commitSHA string) (*queue.Job, error) {
	return s.Queue.Enqueue(ctx, queue.EnqueueRequest{
		ServerPartition: parent.NodeID,
		ServiceFIFOKey:  previewFIFOKey(parent.NodeID, parent.ID, prNumber),
		JobType:         "gitops_cleanup_preview",
		Payload:         previewJobPayload{StackID: parent.ID, CommitSHA: commitSHA, PRNumber: prNumber},
	})
}

func (s *Server) executePreviewDeployJob(ctx context.Context, job *queue.Job) error {
	var p previewJobPayload
	_ = json.Unmarshal(job.Payload, &p)
	if p.StackID == "" || p.PRNumber <= 0 {
		return nil
	}
	parent, err := s.Store.GetStack(ctx, p.StackID)
	if err != nil {
		return err
	}
	orgID, _, _ := s.Store.GetEnvironmentScope(ctx, parent.EnvID)
	previewName := gitops.PreviewStackName(parent.Name, parent.ID, p.PRNumber)

	var collected []string
	// Logs go to the stack the pull request belongs to until the preview exists, then to the preview.
	logStackID := parent.ID
	sink := func(line string) {
		line = s.Vault.Redactor().Redact(line)
		collected = append(collected, line)
		s.getLogBroker("stack:"+logStackID).Publish("stdout", line)
	}
	finish := func(execErr error) error {
		status := "completed"
		if execErr != nil {
			status = "failed"
			sink(fmt.Sprintf("PR #%d preview failed: %s", p.PRNumber, s.Vault.Redactor().Redact(execErr.Error())))
		}
		_, _ = s.Store.Exec(ctx,
			`INSERT INTO deployments (id, stack_id, trigger_type, commit_sha, pr_number, status, logs_text, created_at, finished_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			db.NewID(), logStackID, job.JobType, p.CommitSHA, p.PRNumber, status, strings.Join(collected, "\n"), job.CreatedAt, db.NowMillis(),
		)
		if s.Audit != nil && orgID != "" {
			s.Audit.DispatchNotification(ctx, orgID, fmt.Sprintf("PR #%d preview of %s", p.PRNumber, parent.Name), fmt.Sprintf("Status: %s (%s on %s)", status, previewName, parent.NodeID))
		}
		return execErr
	}

	gs, err := s.GitOps.GetGitSourceByStack(ctx, parent.ID)
	if err != nil || !gs.PRPreviewEnabled {
		return finish(fmt.Errorf("pull request previews are not enabled for stack %s", parent.Name))
	}
	branch, err := gitops.ValidateRepoReference(p.Branch)
	if err != nil || branch == "" {
		return finish(fmt.Errorf("pull request branch %q cannot be used", p.Branch))
	}
	if n, nerr := s.Store.GetNode(ctx, parent.NodeID); nerr == nil && n != nil && n.Status == "maintenance" {
		return finish(fmt.Errorf("node %s is in maintenance mode", parent.NodeID))
	}
	if err := s.requireAgentCapability(ctx, parent.NodeID, "compose.preview"); err != nil {
		return finish(err)
	}

	link, err := s.GitOps.GetPreviewByPR(ctx, parent.ID, p.PRNumber)
	if err != nil {
		return finish(fmt.Errorf("look up preview: %w", err))
	}
	var preview *types.Stack
	if link != nil {
		if preview, err = s.Store.GetStack(ctx, link.StackID); err != nil {
			return finish(fmt.Errorf("load preview stack: %w", err))
		}
		logStackID = preview.ID
	} else if err := s.checkPreviewCanBeCreated(ctx, parent, orgID, previewName); err != nil {
		return finish(err)
	}

	// The preview is fetched with the stack's own repository settings; only the branch differs.
	fetchOpts, err := s.gitFetchOptionsForStack(ctx, parent)
	if err != nil {
		return finish(err)
	}
	if fetchOpts == nil {
		return finish(fmt.Errorf("stack %s has no Git repository configured", parent.Name))
	}
	fetchOpts.Reference = branch
	if err := security.ValidateExternalURL(fetchOpts.RepoURL, s.Cfg.AllowPrivateURLs); err != nil {
		return finish(fmt.Errorf("blocked gitops repo_url: %w", err))
	}
	res, err := gitops.FetchRepoCompose(ctx, *fetchOpts, s.Vault.Redactor())
	if err != nil {
		return finish(err)
	}
	isolated, notes, err := gitops.IsolatePreviewCompose(res.ComposeYAML)
	if err != nil {
		return finish(fmt.Errorf("preview policy: %w", err))
	}
	if err := security.ValidateComposeSecurity(isolated, false); err != nil {
		return finish(fmt.Errorf("compose security policy: %w", err))
	}
	for _, note := range notes {
		sink("[preview] " + note)
	}

	previewVars, err := s.GitOps.LoadPreviewEnv(ctx, parent.ID, s.Vault)
	if err != nil {
		return finish(fmt.Errorf("load preview variables: %w", err))
	}
	repoEnv := gitops.MergeDotEnv(res.DotEnv, previewVars)
	files := types.StackFiles{ComposeFilename: res.ComposeFilename, ComposeYAML: isolated, DotEnv: repoEnv}
	if preview != nil {
		baseline, berr := s.GitOps.LoadRepoEnvBaseline(ctx, preview.ID, s.Vault)
		if berr != nil {
			return finish(fmt.Errorf("load repository env baseline: %w", berr))
		}
		if existing := s.readStackFilesWithRevisionFallback(ctx, preview); strings.TrimSpace(existing.ComposeYAML) != "" {
			// Values edited on the preview itself survive; everything else follows the branch.
			files.DotEnv = gitops.RebaseDotEnv(baseline, repoEnv, existing.DotEnv)
			files.ComposeFilename = existing.ComposeFilename
		}
	}

	diskPath, err := s.WriteStackFiles(ctx, parent.NodeID, parent.ProjectSlug, previewName, files)
	if err != nil {
		return finish(fmt.Errorf("write preview files: %w", err))
	}
	if preview == nil {
		preview, err = s.createPreviewStack(ctx, parent, previewName, diskPath, branch, p.PRNumber, fetchOpts.RepoURL)
		if err != nil {
			_ = s.callAgent(ctx, parent.NodeID, "fs.delete_stack", map[string]any{"project": parent.ProjectSlug, "stack": previewName, "remove_dir": true}, nil)
			return finish(err)
		}
		logStackID = preview.ID
		s.getLogBroker("stack:"+parent.ID).Publish("system", fmt.Sprintf("PR #%d preview is deployed as stack %s", p.PRNumber, previewName))
	} else {
		preview.DiskPath = diskPath
		preview.GitBranch = branch
		_ = s.GitOps.SavePreviewLink(ctx, &gitops.StackPreview{StackID: preview.ID, ParentStackID: parent.ID, PRNumber: p.PRNumber, Branch: branch})
	}
	if err := s.GitOps.SaveRepoEnvBaseline(ctx, preview.ID, repoEnv, s.Vault); err != nil {
		return finish(err)
	}
	shortSHA := res.CommitSHA
	if len(shortSHA) > 7 {
		shortSHA = shortSHA[:7]
	}
	s.recordStackRevision(ctx, preview.ID, "gitops-preview", fmt.Sprintf("PR #%d @ %s", p.PRNumber, shortSHA), files)
	sink(fmt.Sprintf("synced %s (%s @ %s) from %s", res.ComposePath, res.Branch, shortSHA, fetchOpts.RepoURL))

	s.getLogBroker("stack:"+preview.ID).Publish("system", fmt.Sprintf("Deploying PR #%d preview %s on node %s", p.PRNumber, previewName, preview.NodeID))
	opts := composeclient.DeployOptions{StackDir: diskPath, ProjectName: previewName, RemoveOrphans: true, IsolateEnv: true}
	if err := s.runComposeAction(ctx, preview.NodeID, "up", opts, false, sink); err != nil {
		preview.Status = "error"
		_ = s.Store.UpsertStack(ctx, preview)
		return finish(err)
	}
	preview.Status = "running"
	_ = s.Store.UpsertStack(ctx, preview)
	for _, line := range s.describePublishedPorts(ctx, preview.NodeID, previewName) {
		sink(line)
	}
	return finish(nil)
}

// checkPreviewCanBeCreated refuses to create a preview on top of anything that already exists under its name.
func (s *Server) checkPreviewCanBeCreated(ctx context.Context, parent *types.Stack, orgID, previewName string) error {
	if err := security.ValidateName("stack", previewName); err != nil {
		return err
	}
	if orgID != "" {
		if err := s.Org.CheckStackQuota(ctx, orgID); err != nil {
			return err
		}
	}
	existing, err := s.Store.ListStacks(ctx, "")
	if err != nil {
		return err
	}
	for _, ex := range existing {
		if ex.NodeID == parent.NodeID && strings.EqualFold(ex.Name, previewName) {
			return fmt.Errorf("a stack named %s already exists on node %s and is not this pull request's preview; rename or remove it first", previewName, parent.NodeID)
		}
	}
	var onDisk struct {
		Files types.StackFiles `json:"files"`
	}
	err = s.callAgent(ctx, parent.NodeID, "fs.read_stack", map[string]string{"project": parent.ProjectSlug, "stack": previewName}, &onDisk)
	switch {
	case err == nil:
		return fmt.Errorf("a stack folder named %s/%s already exists on node %s and is not managed as this pull request's preview", parent.ProjectSlug, previewName, parent.NodeID)
	case strings.Contains(err.Error(), "no compose file found"), os.IsNotExist(err):
		return nil
	default:
		return fmt.Errorf("check for an existing stack folder: %w", err)
	}
}

func (s *Server) createPreviewStack(ctx context.Context, parent *types.Stack, name, diskPath, branch string, prNumber int, repoURL string) (*types.Stack, error) {
	newID := db.NewID()
	preview := &types.Stack{
		ID:              newID,
		EnvID:           parent.EnvID,
		NodeID:          parent.NodeID,
		Name:            name,
		ProjectSlug:     parent.ProjectSlug,
		DiskPath:        diskPath,
		GitRepoURL:      repoURL,
		GitBranch:       branch,
		ProxyDriver:     parent.ProxyDriver,
		RolloutStrategy: parent.RolloutStrategy,
		Status:          "saved",
	}
	if err := s.Store.UpsertStack(ctx, preview); err != nil {
		return nil, err
	}
	if preview.ID != newID {
		// UpsertStack matched an existing row by (node, name): never adopt somebody else's stack as a preview.
		return nil, fmt.Errorf("a stack named %s already exists on node %s", name, parent.NodeID)
	}
	// The preview is as visible as the stack it belongs to: an administrators-only stack has administrators-only previews.
	accessMode := "restricted"
	if cfg, _, cerr := s.GitOps.GetStackBuildConfig(ctx, parent.ID); cerr == nil && cfg != nil && cfg.AccessMode != "" {
		accessMode = cfg.AccessMode
	}
	err := s.GitOps.UpsertStackBuildConfig(ctx, &gitops.StackBuildConfig{StackID: preview.ID, BuildMethod: "pr_preview", AccessMode: accessMode}, "", s.Vault)
	if err == nil {
		err = s.GitOps.SavePreviewLink(ctx, &gitops.StackPreview{StackID: preview.ID, ParentStackID: parent.ID, PRNumber: prNumber, Branch: branch})
	}
	if err != nil {
		_ = s.Store.DeleteStackRecord(ctx, preview.ID)
		return nil, fmt.Errorf("register preview stack: %w", err)
	}
	return preview, nil
}

func (s *Server) executePreviewCleanupJob(ctx context.Context, job *queue.Job) error {
	var p previewJobPayload
	_ = json.Unmarshal(job.Payload, &p)
	if p.StackID == "" || p.PRNumber <= 0 {
		return nil
	}
	parent, err := s.Store.GetStack(ctx, p.StackID)
	if err != nil {
		// Deleting a stack removes its previews, so nothing is left to clean up.
		return nil
	}
	link, err := s.GitOps.GetPreviewByPR(ctx, parent.ID, p.PRNumber)
	if err != nil {
		return err
	}
	if link == nil {
		// This pull request never had a preview. The stack itself is never touched by a pull request event.
		return nil
	}
	preview, err := s.Store.GetStack(ctx, link.StackID)
	if err != nil {
		return err
	}
	orgID, _, _ := s.Store.GetEnvironmentScope(ctx, parent.EnvID)
	var collected []string
	sink := func(line string) {
		line = s.Vault.Redactor().Redact(line)
		collected = append(collected, line)
		s.getLogBroker("stack:"+parent.ID).Publish("stdout", line)
	}
	sink(fmt.Sprintf("Removing PR #%d preview %s from node %s", p.PRNumber, preview.Name, preview.NodeID))
	execErr := s.removePreviewStack(ctx, preview)
	status := "completed"
	if execErr != nil {
		status = "failed"
		sink("preview cleanup failed: " + s.Vault.Redactor().Redact(execErr.Error()))
	} else {
		sink(fmt.Sprintf("PR #%d preview %s removed (containers, networks, volumes and stack files)", p.PRNumber, preview.Name))
	}
	_, _ = s.Store.Exec(ctx,
		`INSERT INTO deployments (id, stack_id, trigger_type, commit_sha, pr_number, status, logs_text, created_at, finished_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		db.NewID(), parent.ID, job.JobType, p.CommitSHA, p.PRNumber, status, strings.Join(collected, "\n"), job.CreatedAt, db.NowMillis(),
	)
	if s.Audit != nil && orgID != "" {
		s.Audit.DispatchNotification(ctx, orgID, fmt.Sprintf("PR #%d preview of %s", p.PRNumber, parent.Name), fmt.Sprintf("Cleanup: %s", status))
	}
	return execErr
}

// removePreviewStack tears a preview down completely: containers, networks and volumes of its Compose project,
// its stack files and its record. The project is addressed by name, so only resources that this preview created
// can be removed, whatever its files say by now.
func (s *Server) removePreviewStack(ctx context.Context, preview *types.Stack) error {
	if err := s.requireAgentCapability(ctx, preview.NodeID, "compose.preview"); err != nil {
		return err
	}
	opts := composeclient.DeployOptions{StackDir: preview.DiskPath, ProjectName: preview.Name, RemoveOrphans: true, IsolateEnv: true, ProjectOnly: true}
	if err := s.runComposeAction(ctx, preview.NodeID, "down", opts, true, nil); err != nil {
		return fmt.Errorf("stop preview %s: %w", preview.Name, err)
	}
	if err := s.callAgent(ctx, preview.NodeID, "fs.delete_stack", map[string]any{
		"project": preview.ProjectSlug, "stack": preview.Name, "remove_dir": true,
	}, nil); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("delete preview files: %w", err)
	}
	return s.Store.DeleteStackRecord(ctx, preview.ID)
}

// removePreviewsOf removes every preview of a stack, for example before the stack itself is deleted.
func (s *Server) removePreviewsOf(ctx context.Context, parentStackID string) error {
	if s.GitOps == nil {
		return nil
	}
	previews, err := s.GitOps.ListPreviews(ctx, parentStackID)
	if err != nil {
		return err
	}
	for _, link := range previews {
		preview, gerr := s.Store.GetStack(ctx, link.StackID)
		if gerr != nil {
			continue
		}
		if err := s.removePreviewStack(ctx, preview); err != nil {
			return fmt.Errorf("remove PR #%d preview: %w", link.PRNumber, err)
		}
	}
	return nil
}

// describePublishedPorts reports where a preview can be reached, since its host ports are picked by Docker.
func (s *Server) describePublishedPorts(ctx context.Context, nodeID, project string) []string {
	var containers []types.ContainerSummary
	if err := s.callAgent(ctx, nodeID, "docker.containers", map[string]string{}, &containers); err != nil {
		return nil
	}
	seen := map[string]struct{}{}
	for _, c := range containers {
		if c.StackName != project {
			continue
		}
		service := c.Labels["com.docker.compose.service"]
		for _, port := range c.Ports {
			if port.PublicPort == 0 {
				continue
			}
			ip := port.IP
			if ip == "" || ip == "0.0.0.0" || ip == "::" {
				ip = "<node address>"
			}
			seen[fmt.Sprintf("[preview] %s: container port %d/%s is published on %s:%d", service, port.PrivatePort, port.Type, ip, port.PublicPort)] = struct{}{}
		}
	}
	lines := make([]string, 0, len(seen))
	for line := range seen {
		lines = append(lines, line)
	}
	sort.Strings(lines)
	return lines
}
