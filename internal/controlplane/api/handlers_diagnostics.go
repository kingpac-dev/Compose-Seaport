package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/kingpac-dev/compose-seaport/internal/agent/streammux"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/diagnostics"
	"github.com/kingpac-dev/compose-seaport/pkg/rpc"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
)

const aiSettingsKey = "ai_diagnostics_config"

type storedAIConfig struct {
	Enabled      bool   `json:"enabled"`
	Provider     string `json:"provider"`
	BaseURL      string `json:"base_url"`
	Model        string `json:"model"`
	SealedAPIKey string `json:"sealed_api_key,omitempty"`
}

func (s *Server) loadAIConfig(ctx context.Context) (diagnostics.AIConfig, string) {
	rawJSON, err := s.Store.GetSetting(ctx, aiSettingsKey)
	if err != nil {
		return diagnostics.AIConfig{Provider: "ollama", Model: "llama3.2"}, ""
	}
	var st storedAIConfig
	if err := json.Unmarshal([]byte(rawJSON), &st); err != nil {
		return diagnostics.AIConfig{Provider: "ollama", Model: "llama3.2"}, ""
	}
	plainKey, _ := s.Vault.OpenString(st.SealedAPIKey)
	return diagnostics.AIConfig{
		Enabled:   st.Enabled,
		Provider:  st.Provider,
		BaseURL:   st.BaseURL,
		Model:     st.Model,
		HasAPIKey: st.SealedAPIKey != "",
	}, plainKey
}

func (s *Server) handleGetAIConfig(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	if !claims.IsSuperAdmin {
		writeError(w, http.StatusForbidden, "superadmin required")
		return
	}
	cfg, _ := s.loadAIConfig(r.Context())
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) handleSaveAIConfig(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	if !claims.IsSuperAdmin {
		writeError(w, http.StatusForbidden, "superadmin required")
		return
	}
	var req diagnostics.AIConfig
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Provider == "" {
		req.Provider = "ollama"
	}
	switch req.Provider {
	case "ollama", "openai_compatible":
	default:
		writeError(w, http.StatusBadRequest, "provider must be ollama or openai_compatible")
		return
	}
	if req.Enabled && strings.TrimSpace(req.BaseURL) != "" {
		if err := security.ValidateExternalURL(req.BaseURL, s.Cfg.AllowPrivateURLs); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	var existing storedAIConfig
	if oldRaw, err := s.Store.GetSetting(r.Context(), aiSettingsKey); err == nil {
		_ = json.Unmarshal([]byte(oldRaw), &existing)
	}
	sealedKey := existing.SealedAPIKey
	if req.APIKey != "" {
		s.Vault.Redactor().Add(req.APIKey)
		var serr error
		sealedKey, serr = s.Vault.SealString(req.APIKey)
		if serr != nil {
			writeError(w, http.StatusInternalServerError, serr.Error())
			return
		}
	}

	toSave := storedAIConfig{
		Enabled:      req.Enabled,
		Provider:     req.Provider,
		BaseURL:      strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"),
		Model:        strings.TrimSpace(req.Model),
		SealedAPIKey: sealedKey,
	}
	raw, _ := json.Marshal(toSave)
	if err := s.Store.SetSetting(r.Context(), aiSettingsKey, string(raw)); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, diagnostics.AIConfig{
		Enabled:   toSave.Enabled,
		Provider:  toSave.Provider,
		BaseURL:   toSave.BaseURL,
		Model:     toSave.Model,
		HasAPIKey: sealedKey != "",
	})
}

func (s *Server) handleAnalyzeDiagnostics(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		StackID     string `json:"stack_id"`
		ContainerID string `json:"container_id"`
		EndpointID  string `json:"endpoint_id"`
		ComposeYAML string `json:"compose_yaml"`
		LogsText    string `json:"logs_text"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.StackID != "" {
		ok, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, req.StackID, "read")
		if err != nil || !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		if strings.TrimSpace(req.LogsText) == "" {
			var depLogs string
			_ = s.Store.QueryRow(r.Context(),
				`SELECT COALESCE(logs_text,'') FROM deployments WHERE stack_id = ? ORDER BY created_at DESC LIMIT 1`, req.StackID,
			).Scan(&depLogs)
			req.LogsText = depLogs
		}
	} else if req.EndpointID != "" {
		ep, ok := s.authorizeResourceEndpoint(w, r, claims, req.EndpointID, "read")
		if !ok {
			return
		}
		if strings.TrimSpace(req.LogsText) == "" && strings.TrimSpace(req.ContainerID) != "" {
			if logs, lerr := s.Endpoints.ContainerLogs(r.Context(), ep, strings.TrimSpace(req.ContainerID), "200"); lerr == nil {
				req.LogsText = logs
			}
		}
	} else if strings.TrimSpace(req.LogsText) == "" && strings.TrimSpace(req.ContainerID) != "" {
		ep, ok := s.authorizeResourceEndpoint(w, r, claims, "", "read")
		if !ok {
			return
		}
		cid := strings.TrimSpace(req.ContainerID)
		if ep != nil {
			if logs, lerr := s.Endpoints.ContainerLogs(r.Context(), ep, cid, "200"); lerr == nil {
				req.LogsText = logs
			}
		} else if eng, eerr := s.activeEngine(); eerr == nil {
			if rc, hasTTY, lerr := eng.ContainerLogs(r.Context(), cid, false, "200"); lerr == nil {
				defer rc.Close()
				if !hasTTY {
					var lines []string
					_ = streammux.DemuxLogs(r.Context(), io.LimitReader(rc, 512*1024), false, s.Vault.Redactor(), func(ev rpc.LogEvent) {
						lines = append(lines, ev.Line)
					})
					req.LogsText = strings.Join(lines, "\n")
				} else if raw, rerr := io.ReadAll(io.LimitReader(rc, 512*1024)); rerr == nil {
					req.LogsText = string(raw)
				}
			}
		}
	}

	safeYAML := req.ComposeYAML
	safeLogs := req.LogsText
	if s.Vault != nil {
		red := s.Vault.Redactor()
		safeYAML = red.Redact(safeYAML)
		safeLogs = red.Redact(safeLogs)
	}

	report := diagnostics.AnalyzeDeterministic(safeYAML, safeLogs)
	aiCfg, plainKey := s.loadAIConfig(r.Context())
	aiCfg.APIKey = plainKey
	report = diagnostics.EnhanceWithLLM(r.Context(), aiCfg, s.Cfg.AllowPrivateURLs, safeYAML, safeLogs, report)
	writeJSON(w, http.StatusOK, report)
}
