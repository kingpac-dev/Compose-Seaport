package gitops

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const maxStackNameLen = 63

// PreviewStackName returns the stack and Compose project name of a pull request preview: "<parent>-pr-<number>".
// Parent names that would exceed the 63 character limit are shortened and tagged with a hash of the parent stack ID,
// so previews of two long, similar stack names can never collide.
func PreviewStackName(parentName, parentID string, prNumber int) string {
	suffix := "-pr-" + strconv.Itoa(prNumber)
	if len(parentName)+len(suffix) <= maxStackNameLen {
		return parentName + suffix
	}
	sum := sha256.Sum256([]byte(parentID))
	tag := "-" + hex.EncodeToString(sum[:])[:6]
	keep := maxStackNameLen - len(suffix) - len(tag)
	if keep > len(parentName) {
		keep = len(parentName)
	}
	return strings.TrimRight(parentName[:keep], "-_") + tag + suffix
}

// previewPassThroughKeys lists the service options copied unchanged into a preview. Every other option is either
// handled by a dedicated rule in isolatePreviewService or rejected, so options added to Docker Compose later stay
// blocked until they are reviewed here.
var previewPassThroughKeys = map[string]struct{}{
	"attach": {}, "cap_drop": {}, "command": {}, "configs": {}, "cpu_count": {}, "cpu_percent": {}, "cpu_period": {},
	"cpu_quota": {}, "cpu_shares": {}, "cpus": {}, "cpuset": {}, "depends_on": {}, "dns": {}, "dns_opt": {},
	"dns_search": {}, "domainname": {}, "entrypoint": {}, "environment": {}, "expose": {}, "extra_hosts": {},
	"group_add": {}, "healthcheck": {}, "hostname": {}, "image": {}, "init": {}, "links": {}, "logging": {},
	"mem_limit": {}, "mem_reservation": {}, "mem_swappiness": {}, "memswap_limit": {}, "pids_limit": {},
	"platform": {}, "profiles": {}, "pull_policy": {}, "read_only": {}, "restart": {}, "scale": {}, "secrets": {},
	"shm_size": {}, "stdin_open": {}, "stop_grace_period": {}, "stop_signal": {}, "sysctls": {}, "tmpfs": {},
	"tty": {}, "ulimits": {}, "user": {}, "working_dir": {},
}

// previewAllowedCaps are Docker's default capabilities plus two that databases commonly need. Adding any of them
// only matters after `cap_drop: [ALL]`, so they never grant more than an ordinary container already has.
var previewAllowedCaps = map[string]struct{}{
	"AUDIT_WRITE": {}, "CHOWN": {}, "DAC_OVERRIDE": {}, "FOWNER": {}, "FSETID": {}, "KILL": {}, "MKNOD": {},
	"NET_BIND_SERVICE": {}, "NET_RAW": {}, "SETFCAP": {}, "SETGID": {}, "SETPCAP": {}, "SETUID": {},
	"SYS_CHROOT": {}, "IPC_LOCK": {}, "SYS_NICE": {},
}

type previewNotes map[string]struct{}

func (n previewNotes) add(format string, args ...any) {
	n[fmt.Sprintf(format, args...)] = struct{}{}
}

// IsolatePreviewCompose rewrites the Compose file of a pull request branch so that the preview can run beside the
// stack it belongs to without sharing or disturbing anything on the node.
//
// Adapted automatically (each change is reported in notes): fixed host ports become random ones, container names,
// labels and fixed network addresses are removed, and every volume and network becomes a plain one that belongs to
// the preview's own Compose project.
//
// Rejected with an error: anything that reaches outside the preview's own folder and project (absolute host paths,
// host or foreign-container namespaces, included files, image builds without an image) and every service option
// that is not on the reviewed list above. Values in checked options must be literal, because a variable is only
// resolved when the preview starts and its value comes from the same unreviewed branch.
func IsolatePreviewCompose(composeYAML string) (isolated string, notes []string, err error) {
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(composeYAML), &doc); err != nil {
		return "", nil, fmt.Errorf("parse compose yaml: %w", err)
	}
	collected := previewNotes{}
	out := map[string]any{}

	for _, key := range sortedKeys(doc) {
		val := doc[key]
		switch {
		case key == "services":
			services, ok := val.(map[string]any)
			if !ok || len(services) == 0 {
				return "", nil, fmt.Errorf("compose file defines no services")
			}
			cleanServices := map[string]any{}
			for _, name := range sortedKeys(services) {
				svc, ok := services[name].(map[string]any)
				if !ok {
					return "", nil, fmt.Errorf("service %q has no definition", name)
				}
				clean, serr := isolatePreviewService(name, svc, collected)
				if serr != nil {
					return "", nil, serr
				}
				cleanServices[name] = clean
			}
			out["services"] = cleanServices
		case key == "volumes":
			volumes, ok := val.(map[string]any)
			if !ok && val != nil {
				return "", nil, fmt.Errorf("top-level volumes must be a mapping")
			}
			clean := map[string]any{}
			for _, name := range sortedKeys(volumes) {
				if def, isMap := volumes[name].(map[string]any); isMap && len(def) > 0 {
					collected.add("volume %s: replaced by an empty volume owned by the preview (name, external, driver and options removed)", name)
				}
				clean[name] = map[string]any{}
			}
			out["volumes"] = clean
		case key == "networks":
			networks, ok := val.(map[string]any)
			if !ok && val != nil {
				return "", nil, fmt.Errorf("top-level networks must be a mapping")
			}
			clean := map[string]any{}
			for _, name := range sortedKeys(networks) {
				def, _ := networks[name].(map[string]any)
				kept := map[string]any{}
				for _, k := range sortedKeys(def) {
					if k == "internal" {
						kept[k] = def[k]
					} else {
						collected.add("network %s: replaced by a network owned by the preview (name, external, driver and addressing removed)", name)
					}
				}
				clean[name] = kept
			}
			out["networks"] = clean
		case key == "secrets" || key == "configs":
			defs, ok := val.(map[string]any)
			if !ok && val != nil {
				return "", nil, fmt.Errorf("top-level %s must be a mapping", key)
			}
			clean := map[string]any{}
			for _, name := range sortedKeys(defs) {
				def, _ := defs[name].(map[string]any)
				kept := map[string]any{}
				for _, k := range sortedKeys(def) {
					switch k {
					case "file":
						p, _ := def[k].(string)
						if perr := previewLocalPath(p); perr != nil {
							return "", nil, fmt.Errorf("%s %q: file %q %v", key, name, p, perr)
						}
						kept[k] = def[k]
					case "environment", "content":
						kept[k] = def[k]
					case "name", "labels":
						collected.add("%s %s: removed %s", key, name, k)
					default:
						return "", nil, fmt.Errorf("%s %q: %q is not supported in pull request previews", key, name, k)
					}
				}
				clean[name] = kept
			}
			out[key] = clean
		case key == "name":
			collected.add("removed the top-level project name (the preview uses its own project name)")
		case key == "version" || strings.HasPrefix(key, "x-"):
			// Ignored by Docker Compose; anchors defined under x-* are already expanded into the services.
		default:
			return "", nil, fmt.Errorf("top-level %q is not supported in pull request previews", key)
		}
	}
	if _, ok := out["services"]; !ok {
		return "", nil, fmt.Errorf("compose file defines no services")
	}
	rendered, err := yaml.Marshal(out)
	if err != nil {
		return "", nil, fmt.Errorf("render isolated compose: %w", err)
	}
	for note := range collected {
		notes = append(notes, note)
	}
	sort.Strings(notes)
	return string(rendered), notes, nil
}

func isolatePreviewService(name string, svc map[string]any, notes previewNotes) (map[string]any, error) {
	out := map[string]any{}
	reject := func(format string, args ...any) (map[string]any, error) {
		return nil, fmt.Errorf("service %q: %s", name, fmt.Sprintf(format, args...))
	}
	for _, key := range sortedKeys(svc) {
		val := svc[key]
		if _, ok := previewPassThroughKeys[key]; ok {
			out[key] = val
			continue
		}
		switch key {
		case "container_name", "labels", "mac_address":
			notes.add("service %s: removed %s", name, key)
		case "develop":
			// Only used by `docker compose watch`, which previews never run.
		case "build":
			if img, _ := svc["image"].(string); strings.TrimSpace(img) == "" {
				return reject("has build but no image; previews only run images that already exist, because only the compose file and .env are fetched from the repository")
			}
			notes.add("service %s: removed build (the preview pulls the image instead)", name)
		case "privileged":
			if b, ok := val.(bool); !ok || b {
				return reject("privileged is not allowed in pull request previews")
			}
		case "ports":
			ports, changed, perr := isolatePreviewPorts(val)
			if perr != nil {
				return reject("%v", perr)
			}
			if changed {
				notes.add("service %s: fixed host ports replaced by random host ports", name)
			}
			out[key] = ports
		case "volumes":
			if verr := checkPreviewVolumes(val, name, notes); verr != nil {
				return reject("%v", verr)
			}
			out[key] = val
		case "networks":
			nets, changed, nerr := isolatePreviewServiceNetworks(val)
			if nerr != nil {
				return reject("%v", nerr)
			}
			if changed {
				notes.add("service %s: removed fixed network addresses and driver options", name)
			}
			out[key] = nets
		case "network_mode":
			mode, _ := val.(string)
			if !(mode == "none" || mode == "bridge" || isPreviewServiceRef(mode)) {
				return reject("network_mode %q is not allowed in pull request previews (only none, bridge or service:<name>)", fmt.Sprint(val))
			}
			out[key] = val
		case "pid":
			if mode, _ := val.(string); !isPreviewServiceRef(mode) {
				return reject("pid %q is not allowed in pull request previews (only service:<name>)", fmt.Sprint(val))
			}
			out[key] = val
		case "ipc":
			mode, _ := val.(string)
			if !(mode == "none" || mode == "private" || mode == "shareable" || isPreviewServiceRef(mode)) {
				return reject("ipc %q is not allowed in pull request previews (only none, private, shareable or service:<name>)", fmt.Sprint(val))
			}
			out[key] = val
		case "volumes_from":
			for _, item := range asList(val) {
				ref, ok := item.(string)
				if !ok || strings.Contains(ref, "$") || strings.HasPrefix(strings.TrimSpace(ref), "container:") {
					return reject("volumes_from %q is not allowed in pull request previews (only services of the same file)", fmt.Sprint(item))
				}
			}
			out[key] = val
		case "env_file":
			if eerr := checkPreviewEnvFiles(val); eerr != nil {
				return reject("%v", eerr)
			}
			out[key] = val
		case "security_opt":
			for _, item := range asList(val) {
				opt, _ := item.(string)
				switch strings.ToLower(strings.TrimSpace(opt)) {
				case "no-new-privileges", "no-new-privileges:true", "no-new-privileges=true":
				default:
					return reject("security_opt %q is not allowed in pull request previews (only no-new-privileges)", fmt.Sprint(item))
				}
			}
			out[key] = val
		case "cap_add":
			for _, item := range asList(val) {
				capName, _ := item.(string)
				norm := strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(capName)), "CAP_")
				if _, ok := previewAllowedCaps[norm]; !ok {
					return reject("cap_add %q is not allowed in pull request previews", fmt.Sprint(item))
				}
			}
			out[key] = val
		case "extends":
			switch ext := val.(type) {
			case string:
			case map[string]any:
				for k := range ext {
					if k != "service" {
						return reject("extends.%s is not allowed in pull request previews (only services of the same file can be extended)", k)
					}
				}
			default:
				return reject("extends has an unsupported form")
			}
			out[key] = val
		case "deploy":
			deploy, derr := isolatePreviewDeploy(val, name, notes)
			if derr != nil {
				return reject("%v", derr)
			}
			out[key] = deploy
		default:
			if strings.HasPrefix(key, "x-") {
				continue
			}
			return reject("%q is not supported in pull request previews", key)
		}
	}
	return out, nil
}

func isolatePreviewDeploy(val any, name string, notes previewNotes) (any, error) {
	deploy, ok := val.(map[string]any)
	if !ok {
		if val == nil {
			return nil, nil
		}
		return nil, fmt.Errorf("deploy has an unsupported form")
	}
	out := map[string]any{}
	for _, k := range sortedKeys(deploy) {
		switch k {
		case "labels":
			notes.add("service %s: removed deploy.labels", name)
		case "resources":
			res, _ := deploy[k].(map[string]any)
			if reservations, _ := res["reservations"].(map[string]any); reservations != nil {
				for rk := range reservations {
					if rk != "cpus" && rk != "memory" {
						return nil, fmt.Errorf("deploy.resources.reservations.%s is not allowed in pull request previews", rk)
					}
				}
			}
			out[k] = deploy[k]
		default:
			out[k] = deploy[k]
		}
	}
	return out, nil
}

// isolatePreviewPorts removes every published host port. Entries that only name a container port are kept; all
// others are rewritten to the long syntax, where the container port must still be a number after variables are
// resolved and can therefore never smuggle a host port back in.
func isolatePreviewPorts(val any) (any, bool, error) {
	list, ok := val.([]any)
	if !ok {
		if val == nil {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("ports must be a list")
	}
	out := make([]any, 0, len(list))
	changed := false
	for _, item := range list {
		switch p := item.(type) {
		case int, int64, uint64, float64:
			out = append(out, p)
		case map[string]any:
			entry := map[string]any{}
			for _, k := range sortedKeys(p) {
				if k == "published" {
					changed = true
					continue
				}
				entry[k] = p[k]
			}
			out = append(out, entry)
		case string:
			entries, rewritten, err := isolatePreviewPortString(p)
			if err != nil {
				return nil, false, err
			}
			changed = changed || rewritten
			out = append(out, entries...)
		default:
			return nil, false, fmt.Errorf("port mapping %q has an unsupported form", fmt.Sprint(item))
		}
	}
	return out, changed, nil
}

func isolatePreviewPortString(raw string) ([]any, bool, error) {
	spec := strings.TrimSpace(raw)
	parts, protocol := splitPortSpec(spec)
	container := parts[len(parts)-1]
	if container == "" {
		return nil, false, fmt.Errorf("port mapping %q has no container port", raw)
	}
	if len(parts) == 1 && !strings.Contains(spec, "$") {
		return []any{raw}, false, nil
	}
	hostIP := ""
	if len(parts) >= 3 {
		hostIP = strings.Trim(strings.Join(parts[:len(parts)-2], ":"), "[]")
	}
	var targets []any
	switch {
	case strings.Contains(container, "$"):
		if strings.ContainsAny(stripVariables(container), "-") {
			return nil, false, fmt.Errorf("port mapping %q uses a variable inside a port range, which cannot be isolated", raw)
		}
		targets = []any{container}
	default:
		first, last, found := strings.Cut(container, "-")
		lo, err := strconv.Atoi(first)
		if err != nil {
			return nil, false, fmt.Errorf("port mapping %q has an invalid container port", raw)
		}
		hi := lo
		if found {
			if hi, err = strconv.Atoi(last); err != nil || hi < lo || hi-lo > 255 {
				return nil, false, fmt.Errorf("port mapping %q has an invalid or too large container port range", raw)
			}
		}
		for port := lo; port <= hi; port++ {
			targets = append(targets, port)
		}
	}
	out := make([]any, 0, len(targets))
	for _, target := range targets {
		entry := map[string]any{"target": target}
		if hostIP != "" {
			entry["host_ip"] = hostIP
		}
		if protocol != "" {
			entry["protocol"] = protocol
		}
		out = append(out, entry)
	}
	return out, len(parts) > 1, nil
}

// splitPortSpec splits "[ip:][host:]container[/protocol]" on colons that are outside ${...} and [...].
func splitPortSpec(spec string) (parts []string, protocol string) {
	depth, bracket, start, slash := 0, 0, 0, -1
	for i := 0; i < len(spec); i++ {
		switch c := spec[i]; {
		case c == '{':
			depth++
		case c == '}' && depth > 0:
			depth--
		case c == '[':
			bracket++
		case c == ']' && bracket > 0:
			bracket--
		case depth > 0 || bracket > 0:
		case c == ':':
			parts = append(parts, spec[start:i])
			start = i + 1
			slash = -1
		case c == '/':
			slash = i
		}
	}
	last := spec[start:]
	if slash >= start {
		protocol = spec[slash+1:]
		last = spec[start:slash]
	}
	return append(parts, last), protocol
}

// stripVariables removes ${...} groups so that the remaining literal text can be inspected.
func stripVariables(s string) string {
	var b strings.Builder
	depth := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '{':
			depth++
		case c == '}' && depth > 0:
			depth--
		case depth == 0:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func checkPreviewVolumes(val any, service string, notes previewNotes) error {
	list, ok := val.([]any)
	if !ok {
		if val == nil {
			return nil
		}
		return fmt.Errorf("volumes must be a list")
	}
	for _, item := range list {
		switch v := item.(type) {
		case string:
			if strings.Contains(v, "$") {
				return fmt.Errorf("volume %q uses a variable, which cannot be checked before the preview starts", v)
			}
			source, _, hasTarget := strings.Cut(v, ":")
			if hasWindowsDrive(v) || (hasTarget && isAbsoluteHostPath(source)) {
				return fmt.Errorf("volume %q mounts a host path; previews may only use named volumes and folders inside the preview", v)
			}
			if !hasTarget {
				continue // anonymous volume: a container path only
			}
			if strings.HasPrefix(source, ".") {
				if err := previewLocalPath(source); err != nil {
					return fmt.Errorf("volume %q %v", v, err)
				}
				notes.add("service %s: %s is mounted from the preview folder, which holds only the compose file and .env", service, source)
			}
		case map[string]any:
			kind, _ := v["type"].(string)
			source, hasSource := v["source"]
			src, _ := source.(string)
			if hasSource && (src == "" || strings.Contains(src, "$")) {
				return fmt.Errorf("volume source %q must be literal text", fmt.Sprint(source))
			}
			switch kind {
			case "volume":
				if isAbsoluteHostPath(src) || strings.HasPrefix(src, ".") {
					return fmt.Errorf("volume source %q is a path, not a volume name", src)
				}
			case "bind":
				if err := previewLocalPath(src); err != nil {
					return fmt.Errorf("bind mount %q %v", src, err)
				}
				notes.add("service %s: %s is mounted from the preview folder, which holds only the compose file and .env", service, src)
			case "tmpfs", "image":
			default:
				return fmt.Errorf("volume type %q is not allowed in pull request previews", fmt.Sprint(v["type"]))
			}
		default:
			return fmt.Errorf("volume %q has an unsupported form", fmt.Sprint(item))
		}
	}
	return nil
}

func isolatePreviewServiceNetworks(val any) (any, bool, error) {
	switch nets := val.(type) {
	case nil, []any:
		return val, false, nil
	case map[string]any:
		out := map[string]any{}
		changed := false
		for _, name := range sortedKeys(nets) {
			cfg, _ := nets[name].(map[string]any)
			if cfg == nil {
				out[name] = nil
				continue
			}
			kept := map[string]any{}
			for _, k := range sortedKeys(cfg) {
				switch k {
				case "aliases", "priority", "gw_priority":
					kept[k] = cfg[k]
				default:
					changed = true
				}
			}
			out[name] = kept
		}
		return out, changed, nil
	default:
		return nil, false, fmt.Errorf("networks has an unsupported form")
	}
}

func checkPreviewEnvFiles(val any) error {
	for _, item := range asList(val) {
		var p string
		switch e := item.(type) {
		case string:
			p = e
		case map[string]any:
			for k := range e {
				if k != "path" && k != "required" && k != "format" {
					return fmt.Errorf("env_file.%s is not supported in pull request previews", k)
				}
			}
			p, _ = e["path"].(string)
		default:
			return fmt.Errorf("env_file has an unsupported form")
		}
		if err := previewLocalPath(p); err != nil {
			return fmt.Errorf("env_file %q %v", p, err)
		}
	}
	return nil
}

// previewLocalPath accepts only literal paths that stay inside the preview's own stack folder.
func previewLocalPath(raw string) error {
	p := strings.TrimSpace(raw)
	switch {
	case p == "":
		return fmt.Errorf("is empty")
	case strings.Contains(p, "$"):
		return fmt.Errorf("uses a variable, which cannot be checked before the preview starts")
	case isAbsoluteHostPath(p):
		return fmt.Errorf("is a host path outside the preview folder")
	}
	cleaned := path.Clean(strings.ReplaceAll(p, "\\", "/"))
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return fmt.Errorf("leaves the preview folder")
	}
	return nil
}

func isAbsoluteHostPath(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	return p[0] == '/' || p[0] == '\\' || p[0] == '~' || hasWindowsDrive(p)
}

// hasWindowsDrive reports a "C:" prefix. Docker Compose reads a single letter before a colon the same way.
func hasWindowsDrive(p string) bool {
	return len(p) >= 2 && p[1] == ':' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z'))
}

func isPreviewServiceRef(mode string) bool {
	rest, ok := strings.CutPrefix(mode, "service:")
	return ok && rest != "" && !strings.Contains(rest, "$")
}

// asList treats a single value as a one-element list, as Docker Compose does for options such as env_file.
func asList(val any) []any {
	switch v := val.(type) {
	case nil:
		return nil
	case []any:
		return v
	default:
		return []any{v}
	}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
