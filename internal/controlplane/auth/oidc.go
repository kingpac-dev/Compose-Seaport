package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"sync"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// OIDCConfig defines external OIDC/SSO provider settings.
type OIDCConfig struct {
	Enabled      bool   `json:"enabled"`
	ProviderName string `json:"provider_name"`
	IssuerURL    string `json:"issuer_url"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
	RedirectURL  string `json:"redirect_url"`
}

// OIDCManager handles optional OIDC/SSO discovery and token exchange.
type OIDCManager struct {
	mu       sync.RWMutex
	cfg      OIDCConfig
	provider *oidc.Provider
	oauthCfg oauth2.Config
	verifier *oidc.IDTokenVerifier
}

func NewOIDCManager() *OIDCManager {
	return &OIDCManager{}
}

// Configure initializes the OIDC provider via discovery when enabled.
func (m *OIDCManager) Configure(ctx context.Context, cfg OIDCConfig) error {
	if !cfg.Enabled {
		m.mu.Lock()
		m.cfg = cfg
		m.provider = nil
		m.verifier = nil
		m.mu.Unlock()
		return nil
	}
	provider, err := oidc.NewProvider(ctx, cfg.IssuerURL)
	if err != nil {
		return fmt.Errorf("oidc provider discovery: %w", err)
	}
	oauthCfg := oauth2.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		RedirectURL:  cfg.RedirectURL,
		Endpoint:     provider.Endpoint(),
		Scopes:       []string{oidc.ScopeOpenID, "profile", "email"},
	}
	verifier := provider.Verifier(&oidc.Config{ClientID: cfg.ClientID})

	m.mu.Lock()
	m.cfg = cfg
	m.provider = provider
	m.oauthCfg = oauthCfg
	m.verifier = verifier
	m.mu.Unlock()
	return nil
}

// Status returns public OIDC configuration (without ClientSecret).
func (m *OIDCManager) Status() OIDCConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := m.cfg
	out.ClientSecret = ""
	return out
}

// AuthCodeURL returns the redirect URL and anti-CSRF state for OIDC login.
func (m *OIDCManager) AuthCodeURL() (urlStr string, state string, err error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.cfg.Enabled || m.provider == nil {
		return "", "", fmt.Errorf("oidc is not configured")
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	state = base64.RawURLEncoding.EncodeToString(b)
	return m.oauthCfg.AuthCodeURL(state), state, nil
}

// Exchange verifies an authorization code and extracts subject + email + email_verified + display name.
func (m *OIDCManager) Exchange(ctx context.Context, code string) (sub, email string, emailVerified bool, name string, err error) {
	m.mu.RLock()
	oauthCfg := m.oauthCfg
	verifier := m.verifier
	enabled := m.cfg.Enabled
	m.mu.RUnlock()

	if !enabled || verifier == nil {
		return "", "", false, "", fmt.Errorf("oidc is not configured")
	}
	tok, err := oauthCfg.Exchange(ctx, code)
	if err != nil {
		return "", "", false, "", fmt.Errorf("oidc token exchange: %w", err)
	}
	rawID, ok := tok.Extra("id_token").(string)
	if !ok {
		return "", "", false, "", fmt.Errorf("oidc response missing id_token")
	}
	idToken, err := verifier.Verify(ctx, rawID)
	if err != nil {
		return "", "", false, "", fmt.Errorf("verify id_token: %w", err)
	}
	var claims struct {
		Subject       string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
		Name          string `json:"name"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return "", "", false, "", fmt.Errorf("parse id_token claims: %w", err)
	}
	if claims.Name == "" {
		claims.Name = claims.Email
	}
	return claims.Subject, claims.Email, claims.EmailVerified, claims.Name, nil
}
