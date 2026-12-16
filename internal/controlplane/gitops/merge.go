package gitops

import (
	"fmt"
	"reflect"
	"strings"
)

// mergeComposeFiles layers overlay on top of base following the Docker Compose multi-file merge rules
// (`docker compose -f base -f overlay`): mappings merge by key, list options such as ports append,
// mounts are keyed by container path, and command/entrypoint are replaced.
func mergeComposeFiles(base, overlay map[string]any) map[string]any {
	out := deepMergeYAML(base, overlay)
	baseSvcs, ok1 := base["services"].(map[string]any)
	ovSvcs, ok2 := overlay["services"].(map[string]any)
	if !ok1 || !ok2 {
		return out
	}
	services := make(map[string]any, len(baseSvcs)+len(ovSvcs))
	for name, svc := range baseSvcs {
		services[name] = svc
	}
	for name, ov := range ovSvcs {
		baseSvc, bOK := services[name].(map[string]any)
		ovSvc, oOK := ov.(map[string]any)
		switch {
		case bOK && oOK:
			services[name] = mergeService(baseSvc, ovSvc)
		case ov != nil || services[name] == nil:
			services[name] = ov
		}
	}
	out["services"] = services
	return out
}

func mergeService(base, overlay map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(overlay))
	for k, v := range base {
		out[k] = v
	}
	for k, ov := range overlay {
		bv, exists := out[k]
		if !exists || bv == nil {
			out[k] = ov
			continue
		}
		if ov == nil {
			continue
		}
		out[k] = mergeServiceField(k, bv, ov)
	}
	return out
}

func mergeServiceField(key string, base, overlay any) any {
	switch key {
	case "command", "entrypoint":
		return overlay
	case "environment", "labels", "annotations", "sysctls":
		return mergeKeyValues(base, overlay)
	case "build":
		b, o := buildToMap(base), buildToMap(overlay)
		if b == nil || o == nil {
			return overlay
		}
		merged := deepMergeYAML(b, o)
		for _, kv := range []string{"args", "labels"} {
			if b[kv] != nil && o[kv] != nil {
				merged[kv] = mergeKeyValues(b[kv], o[kv])
			}
		}
		return merged
	case "volumes", "devices", "secrets", "configs":
		b, ok1 := base.([]any)
		o, ok2 := overlay.([]any)
		if ok1 && ok2 {
			return mergeMounts(b, o)
		}
		return overlay
	case "depends_on":
		return mergeNamedSet(base, overlay, func() any { return map[string]any{"condition": "service_started"} })
	case "networks":
		return mergeNamedSet(base, overlay, func() any { return nil })
	case "dns", "dns_search", "env_file", "tmpfs":
		return appendUnique(toList(base), toList(overlay))
	}
	if b, ok := base.([]any); ok {
		if o, ok := overlay.([]any); ok {
			return appendUnique(b, o)
		}
	}
	if b, ok := base.(map[string]any); ok {
		if o, ok := overlay.(map[string]any); ok {
			return deepMergeYAML(b, o)
		}
	}
	return overlay
}

func mergeKeyValues(base, overlay any) any {
	b, ok1 := keyValueMap(base)
	o, ok2 := keyValueMap(overlay)
	if !ok1 || !ok2 {
		return overlay
	}
	return deepMergeYAML(b, o)
}

// keyValueMap normalizes the mapping and "KEY=VALUE" list syntaxes; a bare KEY maps to null (inherit).
func keyValueMap(v any) (map[string]any, bool) {
	switch t := v.(type) {
	case map[string]any:
		return t, true
	case []any:
		out := make(map[string]any, len(t))
		for _, item := range t {
			k, val, hasValue := strings.Cut(fmt.Sprint(item), "=")
			if hasValue {
				out[k] = val
			} else {
				out[k] = nil
			}
		}
		return out, true
	}
	return nil, false
}

func buildToMap(v any) map[string]any {
	switch t := v.(type) {
	case map[string]any:
		return t
	case string:
		return map[string]any{"context": t}
	}
	return nil
}

func mergeNamedSet(base, overlay any, defaultValue func() any) any {
	bl, bIsList := base.([]any)
	ol, oIsList := overlay.([]any)
	if bIsList && oIsList {
		return appendUnique(bl, ol)
	}
	toMap := func(v any) (map[string]any, bool) {
		switch t := v.(type) {
		case map[string]any:
			return t, true
		case []any:
			m := make(map[string]any, len(t))
			for _, name := range t {
				m[fmt.Sprint(name)] = defaultValue()
			}
			return m, true
		}
		return nil, false
	}
	b, ok1 := toMap(base)
	o, ok2 := toMap(overlay)
	if !ok1 || !ok2 {
		return overlay
	}
	return deepMergeYAML(b, o)
}

func toList(v any) []any {
	if l, ok := v.([]any); ok {
		return l
	}
	return []any{v}
}

func appendUnique(base, overlay []any) []any {
	out := append([]any{}, base...)
	for _, item := range overlay {
		dup := false
		for _, existing := range out {
			if reflect.DeepEqual(existing, item) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, item)
		}
	}
	return out
}

func mergeMounts(base, overlay []any) []any {
	out := append([]any{}, base...)
	for _, item := range overlay {
		target := mountTarget(item)
		replaced := false
		for i, existing := range out {
			if mountTarget(existing) == target {
				out[i] = item
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, item)
		}
	}
	return out
}

// mountTarget returns the container-side path (or name) identifying a volume/device/secret/config entry.
func mountTarget(item any) string {
	if m, ok := item.(map[string]any); ok {
		for _, k := range []string{"target", "source"} {
			if s, ok := m[k].(string); ok && s != "" {
				return s
			}
		}
		return fmt.Sprint(m)
	}
	parts := splitMountSpec(fmt.Sprint(item))
	if len(parts) == 1 {
		return parts[0]
	}
	return parts[1]
}

// splitMountSpec splits SOURCE:TARGET[:MODE] while keeping ${VAR:-default} and Windows drive letters intact.
func splitMountSpec(spec string) []string {
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(spec); i++ {
		switch spec[i] {
		case '{':
			depth++
		case '}':
			if depth > 0 {
				depth--
			}
		case ':':
			if depth > 0 {
				continue
			}
			if i-start == 1 && i+1 < len(spec) && (spec[i+1] == '\\' || spec[i+1] == '/') {
				continue
			}
			parts = append(parts, spec[start:i])
			start = i + 1
		}
	}
	return append(parts, spec[start:])
}
