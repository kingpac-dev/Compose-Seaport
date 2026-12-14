package security

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"strings"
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
		"/var/run/docker.sock",
		"/run/docker.sock",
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
		if src == "" || strings.HasPrefix(src, ".") {
			continue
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
		if err == nil {
			for _, ip := range ips {
				if isDisallowedIP(ip) {
					return fmt.Errorf("SSRF guard: host %q resolves to blocked IP %s", host, ip.String())
				}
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
