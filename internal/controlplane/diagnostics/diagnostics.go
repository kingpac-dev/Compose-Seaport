package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"gopkg.in/yaml.v3"
)

// AIConfig controls optional LLM diagnostic enhancement (local Ollama or OpenAI-compatible API).
type AIConfig struct {
	Enabled   bool   `json:"enabled"`
	Provider  string `json:"provider"` // ollama, openai_compatible
	BaseURL   string `json:"base_url"`
	Model     string `json:"model"`
	APIKey    string `json:"api_key,omitempty"`
	HasAPIKey bool   `json:"has_api_key,omitempty"`
}

// Finding represents an actionable diagnostic finding detected from container logs or Compose YAML.
type Finding struct {
	Severity       string `json:"severity"` // critical, warning, info
	Code           string `json:"code"`
	Title          string `json:"title"`
	Detail         string `json:"detail"`
	Recommendation string `json:"recommendation"`
}

// Report contains both deterministic rule findings and optional LLM root-cause analysis.
type Report struct {
	Engine      string    `json:"engine"` // deterministic, deterministic+llm
	Summary     string    `json:"summary"`
	Findings    []Finding `json:"findings"`
	LLMAnalysis string    `json:"llm_analysis,omitempty"`
	LLMError    string    `json:"llm_error,omitempty"`
	AnalyzedAt  int64     `json:"analyzed_at"`
}

// AnalyzeDeterministic runs zero-dependency deterministic root-cause rules on Compose YAML and container/deploy logs.
func AnalyzeDeterministic(composeYAML, logsText string) Report {
	findings := []Finding{}
	seen := map[string]bool{}
	add := func(f Finding) {
		if seen[f.Code] {
			return
		}
		seen[f.Code] = true
		findings = append(findings, f)
	}

	lowerLogs := strings.ToLower(logsText)
	if strings.Contains(lowerLogs, "oomkilled") || strings.Contains(lowerLogs, "out of memory") || strings.Contains(lowerLogs, "exit code 137") || strings.Contains(lowerLogs, "killed") && strings.Contains(lowerLogs, "memory") {
		add(Finding{
			Severity:       "critical",
			Code:           "OOM_KILL_137",
			Title:          "Out-Of-Memory Kill Detected (Exit 137)",
			Detail:         "Container logs indicate an OOM event or SIGKILL (137) under memory pressure.",
			Recommendation: "Increase deploy.resources.limits.memory / mem_limit or optimize application heap/worker concurrency, and inspect Cgroups v2 shmem_ratio.",
		})
	}
	if strings.Contains(lowerLogs, "address already in use") || strings.Contains(lowerLogs, "bind: address already in use") || strings.Contains(lowerLogs, "port is already allocated") {
		add(Finding{
			Severity:       "critical",
			Code:           "PORT_CONFLICT",
			Title:          "Host Port Binding Conflict",
			Detail:         "The service failed to bind a listening port because another process or container already holds it.",
			Recommendation: "Use dynamic ports or expose internal ports only to Reverse Proxy (Caddy/Traefik) instead of static host port mappings.",
		})
	}
	if strings.Contains(lowerLogs, "bind: permission denied") {
		add(Finding{
			Severity:       "critical",
			Code:           "PRIVILEGED_PORT_BIND",
			Title:          "Unprivileged Port Bind Denied",
			Detail:         "Non-root container process attempted to bind a privileged port (<1024).",
			Recommendation: "Listen on an unprivileged port (>=1024, e.g. 8080) inside the container or add NET_BIND_SERVICE capability.",
		})
	}
	if strings.Contains(lowerLogs, "econnrefused") || strings.Contains(lowerLogs, "connection refused") || strings.Contains(lowerLogs, "password authentication failed") || strings.Contains(lowerLogs, "no such host") {
		add(Finding{
			Severity:       "warning",
			Code:           "UPSTREAM_CONN_OR_AUTH",
			Title:          "Database / Upstream Dependency Connection or Auth Error",
			Detail:         "Logs contain connection refused, DNS lookup failure, or credential authentication failure.",
			Recommendation: "Verify service names on shared internal Compose network, add depends_on with service_healthy condition, and check Envelope Vault secrets.",
		})
	}
	if strings.Contains(lowerLogs, "permission denied") || strings.Contains(lowerLogs, "eacces") || strings.Contains(lowerLogs, "read-only file system") {
		add(Finding{
			Severity:       "warning",
			Code:           "FS_PERMISSION_DENIED",
			Title:          "Filesystem Permission or Read-Only Mount Error",
			Detail:         "Process could not write to a mounted volume or path.",
			Recommendation: "Verify host directory ownership matches container UID/GID and check whether volume mount is flagged :ro.",
		})
	}
	if strings.Contains(lowerLogs, "pull access denied") || strings.Contains(lowerLogs, "manifest unknown") || strings.Contains(lowerLogs, "unauthorized: authentication required") {
		add(Finding{
			Severity:       "critical",
			Code:           "REGISTRY_PULL_ERROR",
			Title:          "Container Image Pull / Registry Auth Failure",
			Detail:         "Daemon could not pull the specified image tag from the container registry.",
			Recommendation: "Verify image tag exists and add registry credentials in Private Registries (/registries).",
		})
	}

	if strings.TrimSpace(composeYAML) != "" {
		var doc map[string]any
		if err := yaml.Unmarshal([]byte(composeYAML), &doc); err != nil {
			add(Finding{
				Severity:       "critical",
				Code:           "INVALID_COMPOSE_YAML",
				Title:          "Compose YAML Syntax Error",
				Detail:         err.Error(),
				Recommendation: "Fix YAML indentation and schema keys in the Monaco IDE before deploying.",
			})
		} else if svcs, ok := doc["services"].(map[string]any); ok {
			for svcName, raw := range svcs {
				svc, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if img, _ := svc["image"].(string); img != "" && (strings.HasSuffix(img, ":latest") || (!strings.Contains(img, ":") && !strings.Contains(img, "@sha256:"))) {
					add(Finding{
						Severity:       "warning",
						Code:           "MUTABLE_LATEST_TAG:" + svcName,
						Title:          fmt.Sprintf("Unpinned Image Tag on Service %q", svcName),
						Detail:         fmt.Sprintf("Image %q omits an immutable version/digest tag.", img),
						Recommendation: "Pin explicit version tags (e.g. nginx:1.27-alpine) for reproducible rollouts and safe rollbacks.",
					})
				}
				if _, hasHC := svc["healthcheck"]; !hasHC {
					add(Finding{
						Severity:       "info",
						Code:           "MISSING_HEALTHCHECK:" + svcName,
						Title:          fmt.Sprintf("No Healthcheck Defined for %q", svcName),
						Detail:         "Zero-downtime rolling updates rely on Docker healthcheck status before traffic cutover.",
						Recommendation: "Add a healthcheck stanza (test, interval, timeout, retries) to enable health-gated rollouts.",
					})
				}
				if _, hasRestart := svc["restart"]; !hasRestart {
					add(Finding{
						Severity:       "info",
						Code:           "MISSING_RESTART_POLICY:" + svcName,
						Title:          fmt.Sprintf("Missing Restart Policy on %q", svcName),
						Detail:         "Container will stay exited after a transient crash or daemon reboot.",
						Recommendation: "Set restart: unless-stopped for long-running services.",
					})
				}
				if cn, _ := svc["container_name"].(string); cn != "" {
					add(Finding{
						Severity:       "warning",
						Code:           "STATIC_CONTAINER_NAME:" + svcName,
						Title:          fmt.Sprintf("Static container_name %q Blocks Parallel Rollout", cn),
						Detail:         "Fixed container names prevent starting a v2 replica alongside v1 during rolling updates.",
						Recommendation: "Remove container_name so Compose Seaport can orchestrate parallel zero-downtime v1/v2 cutovers.",
					})
				}
				if logCfg, ok := svc["logging"].(map[string]any); ok {
					drv, _ := logCfg["driver"].(string)
					opts, _ := logCfg["options"].(map[string]any)
					if drv == "json-file" && (opts == nil || opts["max-size"] == nil) {
						add(Finding{
							Severity:       "warning",
							Code:           "UNBOUNDED_JSON_LOGS:" + svcName,
							Title:          fmt.Sprintf("Unbounded json-file Logging on %q", svcName),
							Detail:         "json-file without max-size can exhaust host root disk space.",
							Recommendation: "Switch to driver: local or set options.max-size (e.g. 50m) and max-file.",
						})
					}
				}
			}
		}
	}

	summary := fmt.Sprintf("Detected %d deterministic diagnostic finding(s).", len(findings))
	if len(findings) == 0 {
		summary = "No deterministic issues detected in provided Compose YAML or logs."
	}
	return Report{
		Engine:     "deterministic",
		Summary:    summary,
		Findings:   findings,
		AnalyzedAt: time.Now().UnixMilli(),
	}
}

func truncateMax(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return s[:maxBytes] + "\n...[truncated]"
}

// EnhanceWithLLM augments a deterministic Report with local Ollama or OpenAI-compatible root-cause analysis.
// Callers MUST redact all Vault secrets from composeYAML and logsText before calling EnhanceWithLLM.
func EnhanceWithLLM(ctx context.Context, cfg AIConfig, allowPrivate bool, composeYAML, logsText string, base Report) Report {
	if !cfg.Enabled || strings.TrimSpace(cfg.BaseURL) == "" || strings.TrimSpace(cfg.Model) == "" {
		return base
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if err := security.ValidateExternalURL(baseURL, allowPrivate); err != nil {
		base.LLMError = fmt.Sprintf("blocked AI endpoint URL: %v", err)
		return base
	}

	prompt := fmt.Sprintf(
		"You are a Docker Compose & Linux SRE assistant. Summarize the root cause and concise remediation steps (max 180 words) based on:\n\nDeterministic Findings:\n%s\n\nCompose YAML:\n%s\n\nRecent Logs:\n%s",
		formatFindingsPrompt(base.Findings),
		truncateMax(composeYAML, 8192),
		truncateMax(logsText, 8192),
	)

	hc := &http.Client{
		Timeout: 25 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("too many redirects")
			}
			return security.ValidateExternalURL(req.URL.String(), allowPrivate)
		},
	}

	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" {
		provider = "ollama"
	}

	var reqURL string
	var bodyBytes []byte
	switch provider {
	case "ollama":
		reqURL = baseURL + "/api/generate"
		bodyBytes, _ = json.Marshal(map[string]any{
			"model":  cfg.Model,
			"prompt": prompt,
			"stream": false,
		})
	case "openai_compatible":
		if strings.HasSuffix(baseURL, "/v1") {
			reqURL = baseURL + "/chat/completions"
		} else {
			reqURL = baseURL + "/v1/chat/completions"
		}
		bodyBytes, _ = json.Marshal(map[string]any{
			"model": cfg.Model,
			"messages": []map[string]string{
				{"role": "system", "content": "You diagnose Docker Compose deployments concisely."},
				{"role": "user", "content": prompt},
			},
			"temperature": 0.2,
		})
	default:
		base.LLMError = fmt.Sprintf("unsupported AI provider %q", cfg.Provider)
		return base
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(bodyBytes))
	if err != nil {
		base.LLMError = err.Error()
		return base
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	resp, err := hc.Do(req)
	if err != nil {
		base.LLMError = fmt.Sprintf("AI endpoint unreachable: %v", err)
		return base
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		base.LLMError = err.Error()
		return base
	}
	if resp.StatusCode >= 300 {
		base.LLMError = fmt.Sprintf("AI endpoint HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
		return base
	}

	if provider == "ollama" {
		var out struct {
			Response string `json:"response"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			base.LLMError = err.Error()
			return base
		}
		base.LLMAnalysis = strings.TrimSpace(out.Response)
	} else {
		var out struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			base.LLMError = err.Error()
			return base
		}
		if len(out.Choices) > 0 {
			base.LLMAnalysis = strings.TrimSpace(out.Choices[0].Message.Content)
		}
	}
	if base.LLMAnalysis != "" {
		base.Engine = "deterministic+llm"
	}
	return base
}

func formatFindingsPrompt(fs []Finding) string {
	if len(fs) == 0 {
		return "none"
	}
	var sb strings.Builder
	for _, f := range fs {
		sb.WriteString(fmt.Sprintf("- [%s] %s: %s\n", f.Severity, f.Code, f.Title))
	}
	return sb.String()
}
