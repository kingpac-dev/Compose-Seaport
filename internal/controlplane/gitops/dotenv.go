package gitops

import "strings"

type envEntry struct {
	key string
	val string // raw right-hand side, quotes included
}

// parseDotEnv reads KEY=VALUE entries in order, keeping quoted multi-line values (e.g. PEM keys) whole.
func parseDotEnv(raw string) []envEntry {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var out []envEntry
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		k, v, ok := strings.Cut(trimmed, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) > 0 && (v[0] == '"' || v[0] == '\'') && !hasClosingQuote(v[1:], v[0]) {
			for j := i + 1; j < len(lines); j++ {
				if hasClosingQuote(lines[j], v[0]) {
					v = v + "\n" + strings.Join(lines[i+1:j+1], "\n")
					i = j
					break
				}
			}
		}
		out = append(out, envEntry{key: k, val: v})
	}
	return out
}

func hasClosingQuote(s string, quote byte) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && quote == '"' {
			i++
			continue
		}
		if s[i] == quote {
			return true
		}
	}
	return false
}

// MergeDotEnv applies override entries on top of base. When only one side has content it is returned verbatim.
func MergeDotEnv(base, override string) string {
	if strings.TrimSpace(override) == "" {
		if strings.TrimSpace(base) == "" {
			return ""
		}
		return base
	}
	if strings.TrimSpace(base) == "" {
		return override
	}
	var order []string
	vals := map[string]string{}
	for _, e := range append(parseDotEnv(base), parseDotEnv(override)...) {
		if _, exists := vals[e.key]; !exists {
			order = append(order, e.key)
		}
		vals[e.key] = e.val
	}
	var b strings.Builder
	for _, k := range order {
		b.WriteString(k + "=" + vals[k] + "\n")
	}
	return b.String()
}

// RebaseDotEnv performs a three-way merge for GitOps syncs: keys in current that still carry the value of the
// previously synced repository .env follow the new repository .env, while keys edited in Seaport are preserved.
func RebaseDotEnv(prevRepo, nextRepo, current string) string {
	prev := map[string]string{}
	for _, e := range parseDotEnv(prevRepo) {
		prev[e.key] = e.val
	}
	var overrides strings.Builder
	for _, e := range parseDotEnv(current) {
		if old, ok := prev[e.key]; ok && old == e.val {
			continue
		}
		overrides.WriteString(e.key + "=" + e.val + "\n")
	}
	return MergeDotEnv(nextRepo, overrides.String())
}
