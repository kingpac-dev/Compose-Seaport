package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"sync"
	"time"

	agentclient "github.com/kingpac-dev/compose-seaport/internal/agent/client"
	"github.com/kingpac-dev/compose-seaport/internal/agent/engine"
	"github.com/kingpac-dev/compose-seaport/internal/agent/streammux"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/audit"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/bridge"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/config"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/endpoints"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/org"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/tunnel"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/vault"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
	"github.com/kingpac-dev/compose-seaport/web"
)

// Server wires all 20 Compose Seaport modules into an HTTP/2 REST + SSE + WebSocket API + Embedded SPA.
type Server struct {
	Cfg        *config.Config
	Store      *db.DB
	Auth       *auth.Service
	Org        *org.Service
	Vault      *vault.Vault
	Queue      queue.JobQueue
	Hub        *tunnel.Hub
	GitOps     *gitops.Service
	Audit      *audit.Service
	Bridge     *bridge.Service
	Endpoints  *endpoints.Service
	LocalAgent *agentclient.LocalAgent

	brokersMu    sync.Mutex
	brokers      map[string]*streammux.LogBroker
	loginLimiter *loginRateLimiter
	startedAt    time.Time
	mux          *http.ServeMux
}

func NewServer(
	cfg *config.Config,
	store *db.DB,
	authSvc *auth.Service,
	orgSvc *org.Service,
	v *vault.Vault,
	q queue.JobQueue,
	hub *tunnel.Hub,
	gitSvc *gitops.Service,
	auditSvc *audit.Service,
	bridgeSvc *bridge.Service,
	localAgent *agentclient.LocalAgent,
) *Server {
	s := &Server{
		Cfg:        cfg,
		Store:      store,
		Auth:       authSvc,
		Org:        orgSvc,
		Vault:      v,
		Queue:      q,
		Hub:        hub,
		GitOps:     gitSvc,
		Audit:      auditSvc,
		Bridge:     bridgeSvc,
		Endpoints:  endpoints.NewService(store, v, hub, bridgeSvc, localAgent, cfg),
		LocalAgent:   localAgent,
		brokers:      map[string]*streammux.LogBroker{},
		loginLimiter: newLoginRateLimiter(10, 5*time.Minute),
		startedAt:    time.Now(),
		mux:          http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return securityHeadersMiddleware(gzipMiddleware(s.mux))
}

func (s *Server) getLogBroker(key string) *streammux.LogBroker {
	s.brokersMu.Lock()
	defer s.brokersMu.Unlock()
	b, ok := s.brokers[key]
	if !ok {
		b = streammux.NewLogBroker(2000, s.Vault.Redactor())
		s.brokers[key] = b
	}
	return b
}

// WriteStackFiles implements bridge.StackFileWriter by routing to LocalAgent or mTLS Tunnel Hub.
func (s *Server) WriteStackFiles(ctx context.Context, nodeID, projectSlug, stackName string, files types.StackFiles) (string, error) {
	var out struct {
		DiskPath string `json:"disk_path"`
	}
	if err := s.callAgent(ctx, nodeID, "fs.write_stack", map[string]any{
		"project": projectSlug,
		"stack":   stackName,
		"files":   files,
	}, &out); err != nil {
		return "", err
	}
	return out.DiskPath, nil
}

func (s *Server) callAgent(ctx context.Context, nodeID, method string, params any, result any) error {
	if nodeID == "" || nodeID == "local-node" {
		if s.LocalAgent == nil {
			return fmt.Errorf("local agent unavailable")
		}
		raw, err := json.Marshal(params)
		if err != nil {
			return err
		}
		res, err := s.LocalAgent.HandleRPC(ctx, method, raw)
		if err != nil {
			return err
		}
		if result != nil && res != nil {
			b, err := json.Marshal(res)
			if err != nil {
				return err
			}
			return json.Unmarshal(b, result)
		}
		return nil
	}
	if s.Hub == nil {
		return fmt.Errorf("tunnel hub unavailable")
	}
	return s.Hub.CallRPC(ctx, nodeID, method, params, result)
}

func (s *Server) registerRoutes() {
	// Public health, setup, auth & agent enrollment endpoints
	s.mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/v1/setup/status", s.handleSetupStatus)
	s.mux.HandleFunc("POST /api/v1/setup/complete", s.handleSetupComplete)
	s.mux.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET /api/v1/auth/me", s.requireAuth(s.handleMe))
	s.mux.HandleFunc("GET /api/v1/auth/oidc/login", s.handleOIDCLogin)
	s.mux.HandleFunc("GET /api/v1/auth/oidc/callback", s.handleOIDCCallback)
	s.mux.HandleFunc("POST /api/v1/agent/enroll", s.handleAgentEnroll)
	s.mux.HandleFunc("GET /api/v1/nodes/install.sh", s.handleInstallScript)
	s.mux.HandleFunc("POST /api/v1/webhooks/git/{stackId}", s.handleGitWebhook)

	// Org / Project / Environment / Users & RBAC
	s.mux.HandleFunc("GET /api/v1/orgs", s.requireAuth(s.handleListOrgs))
	s.mux.HandleFunc("POST /api/v1/orgs", s.requireAuth(s.handleCreateOrg))
	s.mux.HandleFunc("GET /api/v1/orgs/{id}/quotas", s.requireAuth(s.handleGetOrgQuotas))
	s.mux.HandleFunc("PUT /api/v1/orgs/{id}/quotas", s.requireAuth(s.handleUpdateOrgQuotas))
	s.mux.HandleFunc("GET /api/v1/orgs/{id}/snapshot", s.requireAuth(s.handleExportOrgSnapshot))
	s.mux.HandleFunc("GET /api/v1/projects", s.requireAuth(s.handleListProjects))
	s.mux.HandleFunc("POST /api/v1/projects", s.requireAuth(s.handleCreateProject))
	s.mux.HandleFunc("DELETE /api/v1/projects/{id}", s.requireAuth(s.handleDeleteProject))
	s.mux.HandleFunc("GET /api/v1/environments", s.requireAuth(s.handleListEnvs))
	s.mux.HandleFunc("POST /api/v1/environments", s.requireAuth(s.handleCreateEnv))
	s.mux.HandleFunc("DELETE /api/v1/environments/{id}", s.requireAuth(s.handleDeleteEnv))
	s.mux.HandleFunc("GET /api/v1/users", s.requireAuth(s.handleListUsers))
	s.mux.HandleFunc("POST /api/v1/users", s.requireAuth(s.handleCreateUser))
	s.mux.HandleFunc("DELETE /api/v1/users/{id}", s.requireAuth(s.handleDeleteUser))
	s.mux.HandleFunc("POST /api/v1/auth/change-password", s.requireAuth(s.handleChangePassword))
	s.mux.HandleFunc("GET /api/v1/tokens", s.requireAuth(s.handleListAPITokens))
	s.mux.HandleFunc("POST /api/v1/tokens", s.requireAuth(s.handleCreateAPIToken))
	s.mux.HandleFunc("DELETE /api/v1/tokens/{id}", s.requireAuth(s.handleRevokeAPIToken))
	s.mux.HandleFunc("POST /api/v1/rbac/bindings", s.requireAuth(s.handleUpsertRoleBinding))
	s.mux.HandleFunc("DELETE /api/v1/rbac/bindings/{id}", s.requireAuth(s.handleDeleteRoleBinding))

	// Stacks (File-First + CLI Discovery + Resolved Preview + SSE Logs + Rollout)
	s.mux.HandleFunc("GET /api/v1/stacks", s.requireAuth(s.handleListStacks))
	s.mux.HandleFunc("POST /api/v1/stacks", s.requireAuth(s.handleSaveStack))
	s.mux.HandleFunc("GET /api/v1/stacks/discover", s.requireAuth(s.handleDiscoverStacks))
	s.mux.HandleFunc("POST /api/v1/stacks/adopt-cli", s.requireAuth(s.handleAdoptCLIStack))
	s.mux.HandleFunc("POST /api/v1/stacks/adopt-all", s.requireAuth(s.handleAdoptAllCLIStacks))
	s.mux.HandleFunc("POST /api/v1/stacks/import", s.requireAuth(s.handleImportStackBundle))
	s.mux.HandleFunc("POST /api/v1/stacks/bulk-action", s.requireAuth(s.handleBulkStackAction))
	s.mux.HandleFunc("GET /api/v1/stacks/drift-summary", s.requireAuth(s.handleFleetDriftSummary))
	s.mux.HandleFunc("GET /api/v1/stacks/{id}", s.requireAuth(s.handleGetStack))
	s.mux.HandleFunc("PUT /api/v1/stacks/{id}", s.requireAuth(s.handleUpdateStack))
	s.mux.HandleFunc("DELETE /api/v1/stacks/{id}", s.requireAuth(s.handleDeleteStack))
	s.mux.HandleFunc("POST /api/v1/stacks/{id}/clone", s.requireAuth(s.handleCloneStack))
	s.mux.HandleFunc("GET /api/v1/stacks/{id}/export", s.requireAuth(s.handleExportStack))
	s.mux.HandleFunc("GET /api/v1/stacks/{id}/drift", s.requireAuth(s.handleCheckStackDrift))
	s.mux.HandleFunc("POST /api/v1/stacks/{id}/sync-disk", s.requireAuth(s.handleSyncStackFromDisk))
	s.mux.HandleFunc("POST /api/v1/stacks/{id}/resolved", s.requireAuth(s.handleResolvedPreview))
	s.mux.HandleFunc("POST /api/v1/stacks/{id}/action", s.requireAuth(s.handleStackAction))
	s.mux.HandleFunc("GET /api/v1/stacks/{id}/deployments", s.requireAuth(s.handleListStackDeployments))
	s.mux.HandleFunc("GET /api/v1/stacks/{id}/revisions", s.requireAuth(s.handleListStackRevisions))
	s.mux.HandleFunc("POST /api/v1/stacks/{id}/revisions/{revId}/restore", s.requireAuth(s.handleRestoreStackRevision))
	s.mux.HandleFunc("POST /api/v1/stacks/{id}/build", s.requireAuth(s.handleBuildStack))
	s.mux.HandleFunc("GET /api/v1/stacks/{id}/logs", s.requireAuth(s.handleStackLogsSSE))

	// Docker Engine v29 Resources (Containers, Images, Volumes + Archive File Browser, Networks)
	s.mux.HandleFunc("GET /api/v1/resources/containers", s.requireAuth(s.handleListContainers))
	s.mux.HandleFunc("POST /api/v1/resources/containers/{id}/{action}", s.requireAuth(s.handleContainerAction))
	s.mux.HandleFunc("GET /api/v1/resources/containers/{id}/inspect", s.requireAuth(s.handleInspectContainer))
	s.mux.HandleFunc("GET /api/v1/resources/containers/{id}/stats", s.requireAuth(s.handleContainerStats))
	s.mux.HandleFunc("GET /api/v1/resources/containers/{id}/logs", s.requireAuth(s.handleContainerLogsSSE))
	s.mux.HandleFunc("GET /api/v1/resources/containers/{id}/terminal", s.requireAuth(s.handleContainerTerminalWS))
	s.mux.HandleFunc("POST /api/v1/resources/prune", s.requireAuth(s.handlePruneResources))
	s.mux.HandleFunc("GET /api/v1/resources/images", s.requireAuth(s.handleListImages))
	s.mux.HandleFunc("POST /api/v1/resources/images/pull", s.requireAuth(s.handlePullImage))
	s.mux.HandleFunc("DELETE /api/v1/resources/images/{id}", s.requireAuth(s.handleRemoveImage))
	s.mux.HandleFunc("GET /api/v1/resources/volumes", s.requireAuth(s.handleListVolumes))
	s.mux.HandleFunc("POST /api/v1/resources/volumes", s.requireAuth(s.handleCreateVolume))
	s.mux.HandleFunc("DELETE /api/v1/resources/volumes/{name}", s.requireAuth(s.handleRemoveVolume))
	s.mux.HandleFunc("GET /api/v1/resources/containers/{id}/files", s.requireAuth(s.handleBrowseArchive))
	s.mux.HandleFunc("POST /api/v1/resources/containers/{id}/files", s.requireAuth(s.handleWriteContainerArchive))
	s.mux.HandleFunc("GET /api/v1/resources/events", s.requireAuth(s.handleDockerEvents))
	s.mux.HandleFunc("GET /api/v1/resources/host-audit", s.requireAuth(s.handleHostAudit))
	s.mux.HandleFunc("GET /api/v1/resources/networks", s.requireAuth(s.handleListNetworks))
	s.mux.HandleFunc("POST /api/v1/resources/networks", s.requireAuth(s.handleCreateNetwork))
	s.mux.HandleFunc("DELETE /api/v1/resources/networks/{id}", s.requireAuth(s.handleRemoveNetwork))

	// Secrets Vault, Job Queue, GitOps, Proxy Routes
	s.mux.HandleFunc("GET /api/v1/secrets", s.requireAuth(s.handleListSecrets))
	s.mux.HandleFunc("POST /api/v1/secrets", s.requireAuth(s.handleSetSecret))
	s.mux.HandleFunc("POST /api/v1/secrets/rotate-dek", s.requireAuth(s.handleRotateOrgDEK))
	s.mux.HandleFunc("DELETE /api/v1/secrets/{id}", s.requireAuth(s.handleDeleteSecret))
	s.mux.HandleFunc("GET /api/v1/jobs", s.requireAuth(s.handleListJobs))
	s.mux.HandleFunc("POST /api/v1/jobs/{id}/cancel", s.requireAuth(s.handleCancelJob))
	s.mux.HandleFunc("POST /api/v1/jobs/{id}/retry", s.requireAuth(s.handleRetryJob))
	s.mux.HandleFunc("GET /api/v1/gitops/sources", s.requireAuth(s.handleListGitSources))
	s.mux.HandleFunc("POST /api/v1/gitops/sources", s.requireAuth(s.handleSaveGitSource))
	s.mux.HandleFunc("POST /api/v1/gitops/sources/{id}/sync", s.requireAuth(s.handleSyncGitSource))
	s.mux.HandleFunc("DELETE /api/v1/gitops/sources/{id}", s.requireAuth(s.handleDeleteGitSource))
	s.mux.HandleFunc("GET /api/v1/proxy/routes", s.requireAuth(s.handleListProxyRoutes))
	s.mux.HandleFunc("POST /api/v1/proxy/routes", s.requireAuth(s.handleApplyProxyRoute))
	s.mux.HandleFunc("DELETE /api/v1/proxy/routes/{id}", s.requireAuth(s.handleDeleteProxyRoute))

	// Nodes, Telemetry, Backups
	s.mux.HandleFunc("GET /api/v1/nodes", s.requireAuth(s.handleListNodes))
	s.mux.HandleFunc("POST /api/v1/nodes/tokens", s.requireAuth(s.handleCreateJoinToken))
	s.mux.HandleFunc("PUT /api/v1/nodes/{id}/maintenance", s.requireAuth(s.handleNodeMaintenance))
	s.mux.HandleFunc("DELETE /api/v1/nodes/{id}", s.requireAuth(s.handleDeleteNode))
	s.mux.HandleFunc("GET /api/v1/nodes/{id}/telemetry", s.requireAuth(s.handleNodeTelemetry))
	s.mux.HandleFunc("GET /api/v1/backups/configs", s.requireAuth(s.handleListBackups))
	s.mux.HandleFunc("GET /api/v1/backups/runs", s.requireAuth(s.handleListBackupRuns))
	s.mux.HandleFunc("GET /api/v1/backups/runs/{id}/restore-plan", s.requireAuth(s.handleBackupRestorePlan))
	s.mux.HandleFunc("POST /api/v1/backups/configs", s.requireAuth(s.handleCreateBackupConfig))
	s.mux.HandleFunc("PUT /api/v1/backups/configs/{id}/credentials", s.requireAuth(s.handleUpdateBackupCredentials))
	s.mux.HandleFunc("DELETE /api/v1/backups/configs/{id}", s.requireAuth(s.handleDeleteBackupConfig))
	s.mux.HandleFunc("POST /api/v1/backups/{id}/run", s.requireAuth(s.handleRunBackup))

	// Portainer.io Bridge & Migration
	s.mux.HandleFunc("GET /api/v1/portainer/connections", s.requireAuth(s.handlePortainerList))
	s.mux.HandleFunc("POST /api/v1/portainer/connections", s.requireAuth(s.handlePortainerConnect))
	s.mux.HandleFunc("GET /api/v1/portainer/{connId}/endpoints", s.requireAuth(s.handlePortainerEndpoints))
	s.mux.HandleFunc("GET /api/v1/portainer/{connId}/stacks", s.requireAuth(s.handlePortainerStacks))
	s.mux.HandleFunc("GET /api/v1/portainer/{connId}/endpoints/{epId}/containers", s.requireAuth(s.handlePortainerContainers))
	s.mux.HandleFunc("POST /api/v1/portainer/{connId}/endpoints/{epId}/containers/{ctrId}/{action}", s.requireAuth(s.handlePortainerContainerAction))
	s.mux.HandleFunc("GET /api/v1/portainer/{connId}/stacks/{stackId}/audit", s.requireAuth(s.handlePortainerAudit))
	s.mux.HandleFunc("POST /api/v1/portainer/takeover", s.requireAuth(s.handlePortainerTakeover))

	// Infrastructure Environments (/endpoints), Groups, Tags, Access Policies & Live Resource Proxy
	s.mux.HandleFunc("GET /api/v1/endpoints", s.requireAuth(s.handleListEndpoints))
	s.mux.HandleFunc("POST /api/v1/endpoints", s.requireAuth(s.handleCreateEndpoint))
	s.mux.HandleFunc("POST /api/v1/endpoints/bulk-delete", s.requireAuth(s.handleBulkDeleteEndpoints))
	s.mux.HandleFunc("POST /api/v1/endpoints/sync-portainer", s.requireAuth(s.handleSyncPortainerEndpoints))
	s.mux.HandleFunc("GET /api/v1/endpoints/wizard-commands", s.requireAuth(s.handleWizardCommands))
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}", s.requireAuth(s.handleGetEndpoint))
	s.mux.HandleFunc("PUT /api/v1/endpoints/{id}", s.requireAuth(s.handleUpdateEndpoint))
	s.mux.HandleFunc("DELETE /api/v1/endpoints/{id}", s.requireAuth(s.handleDeleteEndpoint))
	s.mux.HandleFunc("POST /api/v1/endpoints/ping-all", s.requireAuth(s.handlePingAllEndpoints))
	s.mux.HandleFunc("POST /api/v1/endpoints/{id}/ping", s.requireAuth(s.handlePingEndpoint))
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}/access", s.requireAuth(s.handleListEndpointAccess))
	s.mux.HandleFunc("PUT /api/v1/endpoints/{id}/access", s.requireAuth(s.handleSetEndpointAccess))
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}/docker/containers", s.requireAuth(s.handleEndpointContainers))
	s.mux.HandleFunc("POST /api/v1/endpoints/{id}/docker/containers/{cid}/{action}", s.requireAuth(s.handleEndpointContainerAction))
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}/docker/containers/{cid}/logs", s.requireAuth(s.handleEndpointContainerLogs))
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}/docker/images", s.requireAuth(s.handleEndpointImages))
	s.mux.HandleFunc("POST /api/v1/endpoints/{id}/docker/images/pull", s.requireAuth(s.handleEndpointPullImage))
	s.mux.HandleFunc("DELETE /api/v1/endpoints/{id}/docker/images/{imageId}", s.requireAuth(s.handleEndpointRemoveImage))
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}/docker/volumes", s.requireAuth(s.handleEndpointVolumes))
	s.mux.HandleFunc("POST /api/v1/endpoints/{id}/docker/volumes", s.requireAuth(s.handleEndpointCreateVolume))
	s.mux.HandleFunc("DELETE /api/v1/endpoints/{id}/docker/volumes/{name}", s.requireAuth(s.handleEndpointRemoveVolume))
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}/docker/networks", s.requireAuth(s.handleEndpointNetworks))
	s.mux.HandleFunc("POST /api/v1/endpoints/{id}/docker/networks", s.requireAuth(s.handleEndpointCreateNetwork))
	s.mux.HandleFunc("DELETE /api/v1/endpoints/{id}/docker/networks/{netId}", s.requireAuth(s.handleEndpointRemoveNetwork))
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}/k8s/namespaces", s.requireAuth(s.handleEndpointK8sNamespaces))
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}/k8s/pods", s.requireAuth(s.handleEndpointK8sPods))
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}/k8s/deployments", s.requireAuth(s.handleEndpointK8sDeployments))
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}/k8s/services", s.requireAuth(s.handleEndpointK8sServices))
	s.mux.HandleFunc("POST /api/v1/endpoints/{id}/k8s/apply", s.requireAuth(s.handleEndpointK8sApply))
	s.mux.HandleFunc("GET /api/v1/endpoints/{id}/k8s/pods/{namespace}/{name}/logs", s.requireAuth(s.handleEndpointK8sPodLogs))
	s.mux.HandleFunc("DELETE /api/v1/endpoints/{id}/k8s/pods/{namespace}/{name}", s.requireAuth(s.handleEndpointK8sDeletePod))
	s.mux.HandleFunc("PATCH /api/v1/endpoints/{id}/k8s/deployments/{namespace}/{name}/scale", s.requireAuth(s.handleEndpointK8sScaleDeployment))

	s.mux.HandleFunc("GET /api/v1/endpoint-groups", s.requireAuth(s.handleListEndpointGroups))
	s.mux.HandleFunc("POST /api/v1/endpoint-groups", s.requireAuth(s.handleCreateEndpointGroup))
	s.mux.HandleFunc("PUT /api/v1/endpoint-groups/{id}", s.requireAuth(s.handleUpdateEndpointGroup))
	s.mux.HandleFunc("DELETE /api/v1/endpoint-groups/{id}", s.requireAuth(s.handleDeleteEndpointGroup))
	s.mux.HandleFunc("GET /api/v1/endpoint-tags", s.requireAuth(s.handleListEndpointTags))
	s.mux.HandleFunc("POST /api/v1/endpoint-tags", s.requireAuth(s.handleCreateEndpointTag))
	s.mux.HandleFunc("DELETE /api/v1/endpoint-tags/{id}", s.requireAuth(s.handleDeleteEndpointTag))

	// Templates, Security Scanner, Audit, Notifications, OIDC, Swarm, Self-Upgrade, Registries
	s.mux.HandleFunc("GET /api/v1/registries", s.requireAuth(s.handleListRegistries))
	s.mux.HandleFunc("POST /api/v1/registries", s.requireAuth(s.handleCreateRegistry))
	s.mux.HandleFunc("PUT /api/v1/registries/{id}", s.requireAuth(s.handleUpdateRegistry))
	s.mux.HandleFunc("DELETE /api/v1/registries/{id}", s.requireAuth(s.handleDeleteRegistry))
	s.mux.HandleFunc("POST /api/v1/registries/{id}/test", s.requireAuth(s.handleTestRegistry))
	s.mux.HandleFunc("GET /api/v1/templates", s.requireAuth(s.handleListTemplates))
	s.mux.HandleFunc("GET /api/v1/templates/custom", s.requireAuth(s.handleListCustomTemplates))
	s.mux.HandleFunc("POST /api/v1/templates/custom", s.requireAuth(s.handleCreateCustomTemplate))
	s.mux.HandleFunc("DELETE /api/v1/templates/custom/{id}", s.requireAuth(s.handleDeleteCustomTemplate))
	s.mux.HandleFunc("POST /api/v1/templates/parse-portainer", s.requireAuth(s.handleParsePortainerCatalog))
	s.mux.HandleFunc("POST /api/v1/templates/deploy", s.requireAuth(s.handleDeployTemplate))
	s.mux.HandleFunc("POST /api/v1/security/lint", s.requireAuth(s.handleLintCompose))
	s.mux.HandleFunc("POST /api/v1/security/scan-image", s.requireAuth(s.handleScanImage))
	s.mux.HandleFunc("GET /api/v1/security/posture", s.requireAuth(s.handleSecurityPosture))
	s.mux.HandleFunc("GET /api/v1/audit", s.requireAuth(s.handleListAuditLogs))
	s.mux.HandleFunc("GET /api/v1/notifications", s.requireAuth(s.handleListNotifications))
	s.mux.HandleFunc("POST /api/v1/notifications", s.requireAuth(s.handleAddNotification))
	s.mux.HandleFunc("PATCH /api/v1/notifications/{id}", s.requireAuth(s.handleToggleNotification))
	s.mux.HandleFunc("POST /api/v1/notifications/{id}/test", s.requireAuth(s.handleTestNotification))
	s.mux.HandleFunc("DELETE /api/v1/notifications/{id}", s.requireAuth(s.handleDeleteNotification))
	s.mux.HandleFunc("GET /api/v1/settings/oidc", s.requireAuth(s.handleGetOIDC))
	s.mux.HandleFunc("POST /api/v1/settings/oidc", s.requireAuth(s.handleConfigureOIDC))
	s.mux.HandleFunc("GET /api/v1/settings/ai", s.requireAuth(s.handleGetAIConfig))
	s.mux.HandleFunc("POST /api/v1/settings/ai", s.requireAuth(s.handleSaveAIConfig))
	s.mux.HandleFunc("POST /api/v1/diagnostics/analyze", s.requireAuth(s.handleAnalyzeDiagnostics))
	s.mux.HandleFunc("GET /api/v1/swarm/status", s.requireAuth(s.handleSwarmStatus))
	s.mux.HandleFunc("POST /api/v1/upgrade/check", s.requireAuth(s.handleUpgradePlan))

	// v1.3 FinOps 30-Day Telemetry, Prometheus Metrics & OpenTofu/Terraform HCL Exporter
	s.mux.HandleFunc("GET /api/v1/nodes/{id}/telemetry/history", s.requireAuth(s.handleNodeTelemetryHistory))
	s.mux.HandleFunc("GET /api/v1/finops/recommendations", s.requireAuth(s.handleFinOpsRecommendations))
	s.mux.HandleFunc("GET /api/v1/metrics", s.requireAuth(s.handleMetrics))
	s.mux.HandleFunc("GET /api/v1/iac/export", s.requireAuth(s.handleExportIaCHCL))
	s.mux.HandleFunc("GET /api/v1/system/status", s.requireAuth(s.handleSystemStatus))

	// Embedded React SPA Fallback
	distFS, err := fs.Sub(web.DistFS, "dist")
	if err == nil {
		fileServer := http.FileServer(http.FS(distFS))
		s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeError(w, http.StatusNotFound, "api endpoint not found")
				return
			}
			clean := strings.TrimPrefix(r.URL.Path, "/")
			if clean == "" {
				clean = "index.html"
			}
			if _, err := fs.Stat(distFS, clean); err != nil {
				// SPA client-side route fallback
				w.Header().Set("Cache-Control", "no-cache")
				r2 := r.Clone(r.Context())
				r2.URL.Path = "/"
				fileServer.ServeHTTP(w, r2)
				return
			}
			if strings.HasPrefix(clean, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			fileServer.ServeHTTP(w, r)
		})
	}
}

type authedHandler func(w http.ResponseWriter, r *http.Request, claims *auth.Claims)

func (s *Server) requireAuth(next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, err := s.Auth.AuthenticateRequest(r)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if claims.TokenScope == "metrics_only" {
			if r.Method != http.MethodGet || (r.URL.Path != "/api/v1/metrics" && r.URL.Path != "/api/v1/health") {
				writeError(w, http.StatusForbidden, "token scope metrics_only restricts access to GET /api/v1/metrics")
				return
			}
		} else if claims.TokenScope == "read_only" {
			if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || strings.Contains(r.URL.Path, "/terminal") {
				writeError(w, http.StatusForbidden, "token scope read_only denies interactive terminal sessions")
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
				writeError(w, http.StatusForbidden, "token scope read_only denies mutating requests")
				return
			}
		}
		next(w, r, claims)
	}
}

func (s *Server) activeEngine() (engine.EngineAPI, error) {
	if s.LocalAgent == nil || s.LocalAgent.Engine == nil {
		return nil, fmt.Errorf("docker engine unavailable on this node")
	}
	return s.LocalAgent.Engine, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20)).Decode(dst)
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	return r.RemoteAddr
}
