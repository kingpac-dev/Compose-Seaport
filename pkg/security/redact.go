package security

import (
	"sort"
	"strings"
	"sync"
)

// SecretRedactor masks sensitive plaintext secrets before logs or errors leave the process.
type SecretRedactor struct {
	mu      sync.RWMutex
	secrets []string
}

// NewSecretRedactor creates a thread-safe log/output redactor.
func NewSecretRedactor(initial ...string) *SecretRedactor {
	r := &SecretRedactor{}
	for _, s := range initial {
		r.Add(s)
	}
	return r
}

// Add registers a secret value (ignores very short values < 4 chars to avoid corrupting normal output).
func (r *SecretRedactor) Add(secret string) {
	if len(secret) < 4 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.secrets {
		if existing == secret {
			return
		}
	}
	r.secrets = append(r.secrets, secret)
	// Keep longest-first ordering so overlapping substrings never leak partial secrets.
	sort.SliceStable(r.secrets, func(i, j int) bool { return len(r.secrets[i]) > len(r.secrets[j]) })
}

// Redact replaces every registered secret in input with [REDACTED].
func (r *SecretRedactor) Redact(input string) string {
	if r == nil || input == "" {
		return input
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := input
	for _, s := range r.secrets {
		if strings.Contains(out, s) {
			out = strings.ReplaceAll(out, s, "[REDACTED]")
		}
	}
	return out
}
