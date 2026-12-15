package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"gopkg.in/yaml.v3"
)

// RouteSpec defines reverse proxy routing and TLS settings for a stack/service.
type RouteSpec struct {
	RouteID           string   `json:"route_id"`
	Domains           []string `json:"domains"`
	UpstreamAddrs     []string `json:"upstream_addrs"` // e.g. ["172.18.0.5:8080"]
	EnableTLS         bool     `json:"enable_tls"`
	ChallengeType     string   `json:"challenge_type"` // http-01, dns-01
	DNSProvider       string   `json:"dns_provider,omitempty"` // cloudflare, route53, ovh
	GeoRegion         string   `json:"geo_region,omitempty"`
	LBPolicy          string   `json:"lb_policy,omitempty"` // first, round_robin, least_conn, random
	HealthCheckPath   string   `json:"health_path,omitempty"`
	HealthIntervalSec int      `json:"health_interval_sec,omitempty"`
	FailoverAddrs     []string `json:"failover_addrs,omitempty"`
	RetryAttempts     int      `json:"retry_attempts"`
	DialTimeoutMs     int      `json:"dial_timeout_ms"`
}

// ProxyDriver abstracts Caddy v2 and Traefik v3 reverse proxy updates.
type ProxyDriver interface {
	Name() string
	ApplyRoute(ctx context.Context, spec RouteSpec) error
	SwitchUpstreams(ctx context.Context, routeID string, newAddrs []string) error
	RemoveRoute(ctx context.Context, routeID string) error
	HealthCheck(ctx context.Context) error
}

// AllowedDNSProviders restricts ACME DNS-01 providers to vetted implementations (prevents SSRF).
var AllowedDNSProviders = map[string]bool{
	"cloudflare": true,
	"route53":    true,
	"ovh":        true,
}

// CaddyDriver pushes atomic JSON configs to Caddy v2 Admin API strictly bound to loopback (127.0.0.1).
type CaddyDriver struct {
	adminURL   string
	httpClient *http.Client
	mu         sync.RWMutex
	routes     map[string]RouteSpec
}

// NewCaddyDriver enforces that adminURL is strictly a loopback address (default http://127.0.0.1:2019).
func NewCaddyDriver(adminURL string) (*CaddyDriver, error) {
	if adminURL == "" {
		adminURL = "http://127.0.0.1:2019"
	}
	u, err := url.Parse(adminURL)
	if err != nil {
		return nil, fmt.Errorf("invalid caddy admin url: %w", err)
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return nil, fmt.Errorf("security violation: Caddy Admin API MUST bind to loopback only, got %q", host)
	}
	return &CaddyDriver{
		adminURL:   strings.TrimRight(adminURL, "/"),
		httpClient: &http.Client{Timeout: 5 * time.Second},
		routes:     map[string]RouteSpec{},
	}, nil
}

func (c *CaddyDriver) Name() string { return "caddy" }

func (c *CaddyDriver) ApplyRoute(ctx context.Context, spec RouteSpec) error {
	if err := validateRouteSpec(spec); err != nil {
		return err
	}
	c.mu.Lock()
	c.routes[spec.RouteID] = spec
	payload := c.BuildCaddyConfigLocked()
	c.mu.Unlock()
	return c.pushConfig(ctx, payload)
}

func (c *CaddyDriver) SwitchUpstreams(ctx context.Context, routeID string, newAddrs []string) error {
	c.mu.Lock()
	spec, ok := c.routes[routeID]
	if !ok {
		c.mu.Unlock()
		return fmt.Errorf("route %q not found", routeID)
	}
	spec.UpstreamAddrs = append([]string{}, newAddrs...)
	c.routes[routeID] = spec
	payload := c.BuildCaddyConfigLocked()
	c.mu.Unlock()
	return c.pushConfig(ctx, payload)
}

func (c *CaddyDriver) RemoveRoute(ctx context.Context, routeID string) error {
	c.mu.Lock()
	delete(c.routes, routeID)
	payload := c.BuildCaddyConfigLocked()
	c.mu.Unlock()
	return c.pushConfig(ctx, payload)
}

func (c *CaddyDriver) HealthCheck(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.adminURL+"/config/", nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("caddy admin health returned %d", resp.StatusCode)
	}
	return nil
}

func (c *CaddyDriver) BuildCaddyConfigLocked() map[string]any {
	var httpRoutes []map[string]any
	var tlsPolicies []map[string]any
	for _, spec := range c.routes {
		upstreams := make([]map[string]any, 0, len(spec.UpstreamAddrs)+len(spec.FailoverAddrs))
		for _, addr := range spec.UpstreamAddrs {
			upstreams = append(upstreams, map[string]any{"dial": addr})
		}
		for _, addr := range spec.FailoverAddrs {
			upstreams = append(upstreams, map[string]any{"dial": addr})
		}
		dialTimeout := spec.DialTimeoutMs
		if dialTimeout <= 0 {
			dialTimeout = 1000
		}
		rpHandler := map[string]any{
			"handler":   "reverse_proxy",
			"upstreams": upstreams,
			"transport": map[string]any{
				"protocol":     "http",
				"dial_timeout": fmt.Sprintf("%dms", dialTimeout),
			},
		}
		if len(upstreams) > 1 || spec.LBPolicy != "" {
			lbPolicy := strings.TrimSpace(spec.LBPolicy)
			if lbPolicy == "" {
				lbPolicy = "first"
			}
			rpHandler["load_balancing"] = map[string]any{
				"selection_policy": map[string]any{"policy": lbPolicy},
				"try_duration":     "5s",
				"try_interval":     "250ms",
			}
		}
		if spec.HealthCheckPath != "" {
			interval := spec.HealthIntervalSec
			if interval <= 0 {
				interval = 15
			}
			rpHandler["health_checks"] = map[string]any{
				"active": map[string]any{
					"path":     spec.HealthCheckPath,
					"interval": fmt.Sprintf("%ds", interval),
				},
			}
		}
		httpRoutes = append(httpRoutes, map[string]any{
			"@id": spec.RouteID,
			"match": []map[string]any{
				{"host": spec.Domains},
			},
			"handle":   []map[string]any{rpHandler},
			"terminal": true,
		})
		if spec.EnableTLS && spec.ChallengeType == "dns-01" && spec.DNSProvider != "" {
			tlsPolicies = append(tlsPolicies, map[string]any{
				"subjects": spec.Domains,
				"issuers": []map[string]any{
					{
						"module": "acme",
						"challenges": map[string]any{
							"dns": map[string]any{
								"provider": map[string]any{
									"name": spec.DNSProvider,
								},
							},
						},
					},
				},
			})
		}
	}
	cfg := map[string]any{
		"admin": map[string]any{"listen": "127.0.0.1:2019"},
		"apps": map[string]any{
			"http": map[string]any{
				"servers": map[string]any{
					"seaport_https": map[string]any{
						"listen": []string{":80", ":443"},
						"routes": httpRoutes,
					},
				},
			},
		},
	}
	if len(tlsPolicies) > 0 {
		cfg["apps"].(map[string]any)["tls"] = map[string]any{
			"automation": map[string]any{
				"policies": tlsPolicies,
			},
		}
	}
	return cfg
}

func (c *CaddyDriver) pushConfig(ctx context.Context, payload map[string]any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.adminURL+"/load", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("caddy admin /load: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("caddy admin /load rejected config with HTTP %d", resp.StatusCode)
	}
	return nil
}

// TraefikDriver manages atomic dynamic YAML configs for Traefik v3 + wollomatic/socket-proxy compatibility.
type TraefikDriver struct {
	dynamicDir string
	mu         sync.RWMutex
	routes     map[string]RouteSpec
}

func NewTraefikDriver(dynamicDir string) (*TraefikDriver, error) {
	abs, err := filepath.Abs(dynamicDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, err
	}
	return &TraefikDriver{
		dynamicDir: abs,
		routes:     map[string]RouteSpec{},
	}, nil
}

func (t *TraefikDriver) Name() string { return "traefik" }

func (t *TraefikDriver) ApplyRoute(_ context.Context, spec RouteSpec) error {
	if err := validateRouteSpec(spec); err != nil {
		return err
	}
	t.mu.Lock()
	t.routes[spec.RouteID] = spec
	err := t.writeRouteFileLocked(spec)
	t.mu.Unlock()
	return err
}

func (t *TraefikDriver) SwitchUpstreams(_ context.Context, routeID string, newAddrs []string) error {
	t.mu.Lock()
	spec, ok := t.routes[routeID]
	if !ok {
		t.mu.Unlock()
		return fmt.Errorf("route %q not found", routeID)
	}
	spec.UpstreamAddrs = append([]string{}, newAddrs...)
	t.routes[routeID] = spec
	err := t.writeRouteFileLocked(spec)
	t.mu.Unlock()
	return err
}

func (t *TraefikDriver) RemoveRoute(_ context.Context, routeID string) error {
	if err := security.ValidateName("route", routeID); err != nil {
		return err
	}
	t.mu.Lock()
	delete(t.routes, routeID)
	t.mu.Unlock()
	root, err := os.OpenRoot(t.dynamicDir)
	if err != nil {
		return err
	}
	defer root.Close()
	_ = root.Remove(routeID + ".yaml")
	return nil
}

func (t *TraefikDriver) HealthCheck(_ context.Context) error {
	_, err := os.Stat(t.dynamicDir)
	return err
}

func (t *TraefikDriver) writeRouteFileLocked(spec RouteSpec) error {
	var hostRules []string
	for _, d := range spec.Domains {
		hostRules = append(hostRules, fmt.Sprintf("Host(`%s`)", d))
	}
	var servers []map[string]string
	for _, addr := range spec.UpstreamAddrs {
		servers = append(servers, map[string]string{"url": "http://" + addr})
	}
	for _, addr := range spec.FailoverAddrs {
		servers = append(servers, map[string]string{"url": "http://" + addr})
	}
	retries := spec.RetryAttempts
	if retries <= 0 {
		retries = 3
	}
	router := map[string]any{
		"rule":        strings.Join(hostRules, " || "),
		"service":     spec.RouteID,
		"middlewares": []string{spec.RouteID + "-retry"},
	}
	if spec.EnableTLS {
		resolver := "letsencrypt"
		if spec.ChallengeType == "dns-01" && spec.DNSProvider != "" {
			resolver = "dns-" + spec.DNSProvider
		}
		router["tls"] = map[string]any{"certResolver": resolver}
	}
	lbCfg := map[string]any{
		"servers": servers,
	}
	if spec.HealthCheckPath != "" {
		interval := spec.HealthIntervalSec
		if interval <= 0 {
			interval = 15
		}
		lbCfg["healthCheck"] = map[string]any{
			"path":     spec.HealthCheckPath,
			"interval": fmt.Sprintf("%ds", interval),
		}
	}
	doc := map[string]any{
		"http": map[string]any{
			"routers": map[string]any{spec.RouteID: router},
			"middlewares": map[string]any{
				spec.RouteID + "-retry": map[string]any{
					"retry": map[string]any{"attempts": retries, "initialInterval": "100ms"},
				},
			},
			"services": map[string]any{
				spec.RouteID: map[string]any{
					"loadBalancer": lbCfg,
				},
			},
		},
	}
	yamlBytes, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(t.dynamicDir)
	if err != nil {
		return err
	}
	defer root.Close()
	tmp := "." + spec.RouteID + ".yaml.tmp"
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(yamlBytes)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return cerr
	}
	return root.Rename(tmp, spec.RouteID+".yaml")
}

var validProxyDomainRegex = regexp.MustCompile(`^[a-zA-Z0-9*._-]+$`)

var allowedLBPolicies = map[string]bool{
	"":            true,
	"first":       true,
	"round_robin": true,
	"least_conn":  true,
	"random":      true,
}

func validateUpstreamAddr(addr string) error {
	addr = strings.TrimSpace(addr)
	if addr == "" || strings.ContainsAny(addr, " \t\r\n`$&|;\"'\\") {
		return fmt.Errorf("invalid proxy upstream address %q", addr)
	}
	return nil
}

func validateRouteSpec(spec RouteSpec) error {
	if err := security.ValidateName("route", spec.RouteID); err != nil {
		return err
	}
	if len(spec.Domains) == 0 || len(spec.UpstreamAddrs) == 0 {
		return fmt.Errorf("route %q requires at least one domain and one upstream address", spec.RouteID)
	}
	for _, d := range spec.Domains {
		d = strings.TrimSpace(d)
		if d == "" || !validProxyDomainRegex.MatchString(d) {
			return fmt.Errorf("invalid proxy domain %q", d)
		}
	}
	for _, addr := range spec.UpstreamAddrs {
		if err := validateUpstreamAddr(addr); err != nil {
			return err
		}
	}
	for _, addr := range spec.FailoverAddrs {
		if err := validateUpstreamAddr(addr); err != nil {
			return err
		}
	}
	if !allowedLBPolicies[strings.TrimSpace(spec.LBPolicy)] {
		return fmt.Errorf("unsupported load balancing policy %q", spec.LBPolicy)
	}
	if hp := strings.TrimSpace(spec.HealthCheckPath); hp != "" {
		if !strings.HasPrefix(hp, "/") || strings.ContainsAny(hp, " \t\r\n`$&|;\"'\\") {
			return fmt.Errorf("invalid health check path %q", hp)
		}
	}
	if spec.ChallengeType == "dns-01" && !AllowedDNSProviders[spec.DNSProvider] {
		return fmt.Errorf("unsupported or unsafe ACME DNS provider %q", spec.DNSProvider)
	}
	return nil
}
