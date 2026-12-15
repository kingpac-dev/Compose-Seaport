package api

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

var bearerParamRE = regexp.MustCompile(`([a-zA-Z]+)="([^"]*)"`)

func normalizeRegistryBaseURL(provider, rawURL string) (string, error) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		if provider == "dockerhub" {
			u = "https://index.docker.io/v1/"
		} else {
			return "", fmt.Errorf("registry url required")
		}
	}
	if !strings.Contains(u, "://") {
		u = "https://" + u
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed.Host == "" {
		return "", fmt.Errorf("invalid registry url %q", rawURL)
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func validateRegistryURL(rawURL string, allowPrivate bool) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "index.docker.io" || host == "docker.io" || host == "registry-1.docker.io" || host == "ghcr.io" {
		return nil
	}
	return security.ValidateExternalURL(rawURL, allowPrivate)
}

func (s *Server) handleListRegistries(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
	if orgID != "" && !s.Auth.RBAC.HasAnyOrgRole(r.Context(), claims, orgID) && !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "project/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	query := `SELECT id, org_id, name, provider, url, username, secret_id, tls_skip_verify, created_at, updated_at FROM registries`
	args := []any{}
	if orgID != "" {
		query += ` WHERE org_id = ?`
		args = append(args, orgID)
	}
	query += ` ORDER BY name ASC`
	rows, err := s.Store.Query(r.Context(), query, args...)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	type rawRegistryRow struct {
		item   types.RegistryItem
		hasSec bool
		skip   bool
	}
	var scanned []rawRegistryRow
	for rows.Next() {
		var item types.RegistryItem
		var sec string
		var skipInt int
		if err := rows.Scan(&item.ID, &item.OrgID, &item.Name, &item.Provider, &item.URL, &item.Username, &sec, &skipInt, &item.CreatedAt, &item.UpdatedAt); err != nil {
			continue
		}
		scanned = append(scanned, rawRegistryRow{
			item:   item,
			hasSec: sec != "",
			skip:   skipInt != 0,
		})
	}
	_ = rows.Close()

	out := []types.RegistryItem{}
	for _, row := range scanned {
		item := row.item
		if orgID == "" && !s.Auth.RBAC.HasAnyOrgRole(r.Context(), claims, item.OrgID) && !s.Auth.RBAC.Enforce(claims, item.OrgID, "*", "*", "project/*", "read") {
			continue
		}
		item.HasSecret = row.hasSec
		item.TLSSkipVerify = row.skip
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateRegistry(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		OrgID         string `json:"org_id"`
		Name          string `json:"name"`
		Provider      string `json:"provider"`
		URL           string `json:"url"`
		Username      string `json:"username"`
		Password      string `json:"password"`
		TLSSkipVerify bool   `json:"tls_skip_verify"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.OrgID == "" || strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "org_id and name required")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, req.OrgID, "*", "*", "project/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if req.Provider == "" {
		req.Provider = "custom"
	}
	normURL, err := normalizeRegistryBaseURL(req.Provider, req.URL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateRegistryURL(normURL, s.Cfg.AllowPrivateURLs); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	sealed := ""
	if req.Password != "" {
		s.Vault.Redactor().Add(req.Password)
		sealed, err = s.Vault.SealString(req.Password)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	id := db.NewID()
	now := db.NowMillis()
	skipInt := 0
	if req.TLSSkipVerify {
		skipInt = 1
	}
	_, err = s.Store.Exec(r.Context(),
		`INSERT INTO registries (id, org_id, name, provider, url, username, secret_id, tls_skip_verify, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, req.OrgID, strings.TrimSpace(req.Name), strings.TrimSpace(req.Provider), normURL, strings.TrimSpace(req.Username), sealed, skipInt, now, now,
	)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: req.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "registry.create", ResourceType: "registry", ResourceID: id,
	})
	writeJSON(w, http.StatusCreated, types.RegistryItem{
		ID:            id,
		OrgID:         req.OrgID,
		Name:          strings.TrimSpace(req.Name),
		Provider:      strings.TrimSpace(req.Provider),
		URL:           normURL,
		Username:      strings.TrimSpace(req.Username),
		HasSecret:     sealed != "",
		TLSSkipVerify: req.TLSSkipVerify,
		CreatedAt:     now,
		UpdatedAt:     now,
	})
}

func (s *Server) handleUpdateRegistry(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	var existing types.RegistryItem
	var existingSec string
	var skipInt int
	err := s.Store.QueryRow(r.Context(),
		`SELECT id, org_id, name, provider, url, username, secret_id, tls_skip_verify, created_at, updated_at FROM registries WHERE id = ?`, id,
	).Scan(&existing.ID, &existing.OrgID, &existing.Name, &existing.Provider, &existing.URL, &existing.Username, &existingSec, &skipInt, &existing.CreatedAt, &existing.UpdatedAt)
	if err != nil {
		writeError(w, http.StatusNotFound, "registry not found")
		return
	}
	existing.TLSSkipVerify = skipInt != 0
	if !s.Auth.RBAC.Enforce(claims, existing.OrgID, "*", "*", "project/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var req struct {
		Name          *string `json:"name"`
		Provider      *string `json:"provider"`
		URL           *string `json:"url"`
		Username      *string `json:"username"`
		Password      *string `json:"password"`
		TLSSkipVerify *bool   `json:"tls_skip_verify"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		existing.Name = strings.TrimSpace(*req.Name)
	}
	if req.Provider != nil && strings.TrimSpace(*req.Provider) != "" {
		existing.Provider = strings.TrimSpace(*req.Provider)
	}
	if req.URL != nil && strings.TrimSpace(*req.URL) != "" {
		normURL, uerr := normalizeRegistryBaseURL(existing.Provider, *req.URL)
		if uerr != nil {
			writeError(w, http.StatusBadRequest, uerr.Error())
			return
		}
		if verr := validateRegistryURL(normURL, s.Cfg.AllowPrivateURLs); verr != nil {
			writeError(w, http.StatusBadRequest, verr.Error())
			return
		}
		existing.URL = normURL
	}
	if req.Username != nil {
		existing.Username = strings.TrimSpace(*req.Username)
	}
	if req.Password != nil && *req.Password != "" {
		s.Vault.Redactor().Add(*req.Password)
		sealed, serr := s.Vault.SealString(*req.Password)
		if serr != nil {
			writeError(w, http.StatusInternalServerError, serr.Error())
			return
		}
		existingSec = sealed
	}
	if req.TLSSkipVerify != nil {
		existing.TLSSkipVerify = *req.TLSSkipVerify
	}
	newSkipInt := 0
	if existing.TLSSkipVerify {
		newSkipInt = 1
	}
	existing.UpdatedAt = db.NowMillis()
	_, err = s.Store.Exec(r.Context(),
		`UPDATE registries SET name = ?, provider = ?, url = ?, username = ?, secret_id = ?, tls_skip_verify = ?, updated_at = ? WHERE id = ?`,
		existing.Name, existing.Provider, existing.URL, existing.Username, existingSec, newSkipInt, existing.UpdatedAt, id,
	)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	existing.HasSecret = existingSec != ""
	writeJSON(w, http.StatusOK, existing)
}

func (s *Server) handleDeleteRegistry(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	var orgID string
	if err := s.Store.QueryRow(r.Context(), `SELECT org_id FROM registries WHERE id = ?`, id).Scan(&orgID); err != nil {
		writeError(w, http.StatusNotFound, "registry not found")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "project/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	_, err := s.Store.Exec(r.Context(), `DELETE FROM registries WHERE id = ? AND org_id = ?`, id, orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "registry.delete", ResourceType: "registry", ResourceID: id,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleTestRegistry(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	var orgID, rawURL, username, sealedSec string
	var skipInt int
	if err := s.Store.QueryRow(r.Context(),
		`SELECT org_id, url, username, secret_id, tls_skip_verify FROM registries WHERE id = ?`, id,
	).Scan(&orgID, &rawURL, &username, &sealedSec, &skipInt); err != nil {
		writeError(w, http.StatusNotFound, "registry not found")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "project/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}

	probeBase := rawURL
	if u, perr := url.Parse(rawURL); perr == nil {
		h := strings.ToLower(u.Hostname())
		if h == "index.docker.io" || h == "docker.io" {
			probeBase = "https://registry-1.docker.io"
		} else {
			probeBase = u.Scheme + "://" + u.Host
		}
	}
	if err := validateRegistryURL(probeBase, s.Cfg.AllowPrivateURLs); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	password, _ := s.Vault.OpenString(sealedSec)
	hc := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: skipInt != 0},
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			return validateRegistryURL(req.URL.String(), s.Cfg.AllowPrivateURLs)
		},
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, probeBase+"/v2/", nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if username != "" || password != "" {
		req.SetBasicAuth(username, password)
	}
	resp, err := hc.Do(req)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"reachable":   false,
			"auth_ok":     false,
			"status_code": 0,
			"message":     err.Error(),
		})
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode == http.StatusOK {
		writeJSON(w, http.StatusOK, map[string]any{
			"reachable":   true,
			"auth_ok":     true,
			"status_code": resp.StatusCode,
			"message":     "Registry reachable and authenticated (200 OK)",
		})
		return
	}

	// Support OCI Bearer challenge verification (Docker Hub, GHCR, Harbor, GitLab)
	if resp.StatusCode == http.StatusUnauthorized {
		authHdr := resp.Header.Get("Www-Authenticate")
		if strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
			params := map[string]string{}
			for _, m := range bearerParamRE.FindAllStringSubmatch(authHdr, -1) {
				params[strings.ToLower(m[1])] = m[2]
			}
			if realm := params["realm"]; realm != "" {
				if err := validateRegistryURL(realm, s.Cfg.AllowPrivateURLs); err == nil {
					tu, _ := url.Parse(realm)
					q := tu.Query()
					if svc := params["service"]; svc != "" {
						q.Set("service", svc)
					}
					tu.RawQuery = q.Encode()
					treq, _ := http.NewRequestWithContext(r.Context(), http.MethodGet, tu.String(), nil)
					if username != "" || password != "" {
						treq.SetBasicAuth(username, password)
					}
					if tresp, terr := hc.Do(treq); terr == nil {
						defer tresp.Body.Close()
						_, _ = io.Copy(io.Discard, io.LimitReader(tresp.Body, 4096))
						writeJSON(w, http.StatusOK, map[string]any{
							"reachable":   true,
							"auth_ok":     tresp.StatusCode == http.StatusOK,
							"status_code": tresp.StatusCode,
							"message":     fmt.Sprintf("Bearer token endpoint responded HTTP %d", tresp.StatusCode),
						})
						return
					}
				}
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"reachable":   true,
		"auth_ok":     false,
		"status_code": resp.StatusCode,
		"message":     fmt.Sprintf("Registry responded with HTTP %d", resp.StatusCode),
	})
}

// resolveRegistryAuthForImage matches an image reference's registry host against stored org registries
// and builds a base64 JSON X-Registry-Auth payload for Docker Engine ImagePull.
func (s *Server) resolveRegistryAuthForImage(ctx context.Context, orgID, imageRef string) string {
	if orgID == "" || s.Vault == nil {
		return ""
	}
	host := extractRegistryHost(imageRef)
	rows, err := s.Store.Query(ctx, `SELECT url, username, secret_id FROM registries WHERE org_id = ?`, orgID)
	if err != nil {
		return ""
	}
	defer rows.Close()
	for rows.Next() {
		var rawURL, username, sealedSec string
		if err := rows.Scan(&rawURL, &username, &sealedSec); err != nil {
			continue
		}
		parsed, err := url.Parse(rawURL)
		if err != nil {
			continue
		}
		regHost := strings.ToLower(parsed.Host)
		isDockerHub := regHost == "index.docker.io" || regHost == "docker.io" || regHost == "registry-1.docker.io"
		targetDockerHub := host == "docker.io" || host == "index.docker.io"
		if strings.EqualFold(regHost, host) || (isDockerHub && targetDockerHub) {
			pw, derr := s.Vault.OpenString(sealedSec)
			if derr != nil || (username == "" && pw == "") {
				continue
			}
			payload, _ := json.Marshal(map[string]string{
				"username":      username,
				"password":      pw,
				"serveraddress": rawURL,
			})
			return base64.StdEncoding.EncodeToString(payload)
		}
	}
	return ""
}

func extractRegistryHost(imageRef string) string {
	ref := strings.TrimSpace(imageRef)
	if idx := strings.Index(ref, "@"); idx > 0 {
		ref = ref[:idx]
	}
	slash := strings.Index(ref, "/")
	if slash <= 0 {
		return "docker.io"
	}
	first := ref[:slash]
	if strings.ContainsAny(first, ".:") || first == "localhost" {
		return strings.ToLower(first)
	}
	return "docker.io"
}
