package security

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

var (
	// StrictNameRegex enforces lowercase alphanumeric names starting with alnum, max 63 chars.
	StrictNameRegex = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

	// AllowedStackFiles restricts writable/readable stack filenames.
	AllowedStackFiles = map[string]struct{}{
		"compose.yaml":        {},
		"compose.yml":         {},
		"docker-compose.yaml": {},
		"docker-compose.yml":  {},
		".env":                {},
	}

	// SystemMountDenylist blocks dangerous host directories from non-superadmin bind mounts.
	SystemMountDenylist = []string{
		"/",
		"/etc",
		"/proc",
		"/sys",
		"/dev",
		"/boot",
		"/root",
		"/var/run",
		"/run",
		"/var/lib/docker",
		"/var/lib/containerd",
		"/var/run/docker.sock",
		"/run/docker.sock",
	}

	// dangerousCaps blocks privilege-escalation Linux capabilities for non-superadmins.
	dangerousCaps = map[string]struct{}{
		"ALL":             {},
		"SYS_ADMIN":       {},
		"SYS_PTRACE":      {},
		"SYS_MODULE":      {},
		"DAC_READ_SEARCH": {},
		"NET_ADMIN":       {},
		"SYS_RAWIO":       {},
	}
)

// ValidateName checks project, stack, and service identifiers across all endpoints (Read, Write, Delete).
func ValidateName(kind, value string) error {
	if !StrictNameRegex.MatchString(value) {
		return fmt.Errorf("invalid %s name %q: must match ^[a-z0-9][a-z0-9_-]{0,62}$", kind, value)
	}
	return nil
}

// ValidateStackFilename ensures only approved Compose and .env files can be accessed inside a stack directory.
func ValidateStackFilename(filename string) error {
	if filename == "" || strings.ContainsAny(filename, "/\\\x00") {
		return fmt.Errorf("invalid stack filename %q", filename)
	}
	if _, ok := AllowedStackFiles[filename]; !ok {
		return fmt.Errorf("file %q is not in stack allowlist", filename)
	}
	return nil
}

// ValidateBindMounts checks host bind mount source paths against the system directory denylist.
func ValidateBindMounts(sources []string, isSuperAdmin bool) error {
	if isSuperAdmin {
		return nil
	}
	for _, raw := range sources {
		src := strings.TrimSpace(raw)
		if src == "" {
			continue
		}
		if strings.Contains(src, "$") {
			return fmt.Errorf("bind mount %q is forbidden: variable interpolation in volume source is denied for non-superadmin", raw)
		}
		norm := strings.ReplaceAll(src, "\\", "/")
		if strings.HasPrefix(norm, ".") || strings.Contains(norm, "..") {
			if !strings.HasPrefix(norm, "/") {
				cleanedRel := path.Clean(norm)
				if cleanedRel == ".." || strings.HasPrefix(cleanedRel, "../") {
					return fmt.Errorf("bind mount %q is forbidden: relative path escapes stack directory", raw)
				}
				continue
			}
		}
		if !strings.HasPrefix(src, "/") && !(len(src) >= 3 && src[1] == ':' && (src[2] == '\\' || src[2] == '/')) {
			// Named Docker volume, not a host bind mount.
			continue
		}
		cleaned := path.Clean(strings.ReplaceAll(src, "\\", "/"))
		for _, denied := range SystemMountDenylist {
			if denied == "/" {
				if cleaned == "/" {
					return fmt.Errorf("bind mount %q is forbidden: system root mount denied", raw)
				}
				continue
			}
			if cleaned == denied || strings.HasPrefix(cleaned, denied+"/") {
				return fmt.Errorf("bind mount %q is forbidden: matches denied system path %q", raw, denied)
			}
		}
	}
	return nil
}

// ComposeSecurityRisks summarizes host bind mounts and privileged flags parsed from Compose YAML.
type ComposeSecurityRisks struct {
	BindMounts          []string
	PrivilegedServices  []string
	HostNamespaceSvcs   []string
	DeviceServices      []string
	DangerousCapSvcs    []string
}

// ExtractComposeSecurityRisks parses Compose YAML and returns host bind sources and privileged services.
func ExtractComposeSecurityRisks(composeYAML string) (*ComposeSecurityRisks, error) {
	out := &ComposeSecurityRisks{
		BindMounts:         []string{},
		PrivilegedServices: []string{},
		HostNamespaceSvcs:  []string{},
		DeviceServices:     []string{},
		DangerousCapSvcs:   []string{},
	}
	if strings.TrimSpace(composeYAML) == "" {
		return out, nil
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(composeYAML), &doc); err != nil {
		return nil, fmt.Errorf("parse compose yaml: %w", err)
	}
	services, _ := doc["services"].(map[string]any)
	for name, raw := range services {
		svc, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if priv, ok := svc["privileged"].(bool); ok && priv {
			out.PrivilegedServices = append(out.PrivilegedServices, name)
		}
		if pidMode, _ := svc["pid"].(string); strings.EqualFold(strings.TrimSpace(pidMode), "host") {
			out.HostNamespaceSvcs = append(out.HostNamespaceSvcs, name+":pid=host")
		}
		if ipcMode, _ := svc["ipc"].(string); strings.EqualFold(strings.TrimSpace(ipcMode), "host") {
			out.HostNamespaceSvcs = append(out.HostNamespaceSvcs, name+":ipc=host")
		}
		if devs, ok := svc["devices"].([]any); ok && len(devs) > 0 {
			out.DeviceServices = append(out.DeviceServices, name)
		}
		if caps, ok := svc["cap_add"].([]any); ok {
			for _, c := range caps {
				capStr, _ := c.(string)
				normCap := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(capStr)), "CAP_")
				if _, dangerous := dangerousCaps[normCap]; dangerous {
					out.DangerousCapSvcs = append(out.DangerousCapSvcs, name+":"+normCap)
				}
			}
		}
		vols, _ := svc["volumes"].([]any)
		for _, v := range vols {
			switch vv := v.(type) {
			case string:
				src := vv
				// Windows drive letters (C:\...) contain a colon at index 1
				if len(vv) >= 2 && vv[1] == ':' {
					if idx := strings.Index(vv[2:], ":"); idx >= 0 {
						src = vv[:idx+2]
					}
				} else if s, _, ok := strings.Cut(vv, ":"); ok {
					src = s
				} else {
					continue // anonymous volume
				}
				out.BindMounts = append(out.BindMounts, src)
			case map[string]any:
				t, _ := vv["type"].(string)
				src, _ := vv["source"].(string)
				if src != "" && (t == "" || t == "bind") {
					out.BindMounts = append(out.BindMounts, src)
				}
			}
		}
	}
	return out, nil
}

// ValidateComposeSecurity enforces bind-mount denylist and privileged restriction for non-superadmins.
func ValidateComposeSecurity(composeYAML string, isSuperAdmin bool) error {
	if isSuperAdmin {
		return nil
	}
	risks, err := ExtractComposeSecurityRisks(composeYAML)
	if err != nil {
		return err
	}
	if len(risks.PrivilegedServices) > 0 {
		return fmt.Errorf("privileged: true is forbidden for non-superadmin (services: %s)", strings.Join(risks.PrivilegedServices, ", "))
	}
	if len(risks.HostNamespaceSvcs) > 0 {
		return fmt.Errorf("host pid/ipc namespace sharing is forbidden for non-superadmin (%s)", strings.Join(risks.HostNamespaceSvcs, ", "))
	}
	if len(risks.DeviceServices) > 0 {
		return fmt.Errorf("host device passthrough is forbidden for non-superadmin (services: %s)", strings.Join(risks.DeviceServices, ", "))
	}
	if len(risks.DangerousCapSvcs) > 0 {
		return fmt.Errorf("dangerous capabilities are forbidden for non-superadmin (%s)", strings.Join(risks.DangerousCapSvcs, ", "))
	}
	return ValidateBindMounts(risks.BindMounts, false)
}

// ValidateExternalURL protects Webhook and custom DNS endpoints against SSRF (CWE-918).
// Unless allowPrivate is true (explicitly opted in for trusted LAN / tests), loopback,
// link-local (169.254.169.254), and RFC1918 private addresses are blocked.
func ValidateExternalURL(rawURL string, allowPrivate bool) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("unsupported URL scheme %q: only http/https allowed", u.Scheme)
	}
	if !allowPrivate && u.Scheme != "https" {
		// Allow http only when allowPrivate is true or public explicit? Keeping http allowed for external if needed,
		// but strictly validate host IP ranges.
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("URL missing hostname")
	}
	lowerHost := strings.ToLower(host)
	if !allowPrivate && (lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") || strings.HasSuffix(lowerHost, ".local") || strings.HasSuffix(lowerHost, ".internal")) {
		return fmt.Errorf("SSRF guard: private/local hostname %q is blocked", host)
	}

	if ip := net.ParseIP(host); ip != nil {
		if !allowPrivate && isDisallowedIP(ip) {
			return fmt.Errorf("SSRF guard: IP %s is in a blocked private/link-local/loopback range", ip.String())
		}
		return nil
	}

	if !allowPrivate {
		ips, err := net.LookupIP(host)
		if err != nil {
			return fmt.Errorf("SSRF guard: cannot resolve host %q: %w", host, err)
		}
		for _, ip := range ips {
			if isDisallowedIP(ip) {
				return fmt.Errorf("SSRF guard: host %q resolves to blocked IP %s", host, ip.String())
			}
		}
	}
	return nil
}

func isDisallowedIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || ip.IsPrivate() {
		return true
	}
	// Cloud metadata IPv4 169.254.169.254 is covered by IsLinkLocalUnicast, also check CGNAT 100.64.0.0/10
	if ip4 := ip.To4(); ip4 != nil {
		if ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127 {
			return true
		}
	}
	return false
}

// controlPlaneEnvPrefixes name the variables that hold Compose Seaport's own secrets (master key, JWT secret,
// database DSN, bootstrap password) and the backup repository password.
var controlPlaneEnvPrefixes = []string{"SEAPORT_", "RESTIC_"}

// ScrubControlPlaneEnv removes Compose Seaport's own secrets from an environment before it is handed to a process
// that runs user-supplied definitions. Docker Compose resolves ${VAR} in a compose file from its process
// environment, so without this any stack author could read the master key with `${SEAPORT_MASTER_KEK}`.
func ScrubControlPlaneEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(name)
		denied := false
		for _, prefix := range controlPlaneEnvPrefixes {
			if strings.HasPrefix(upper, prefix) {
				denied = true
			}
		}
		if !denied {
			out = append(out, kv)
		}
	}
	return out
}
