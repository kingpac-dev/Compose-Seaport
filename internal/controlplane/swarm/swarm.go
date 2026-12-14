package swarm

import (
	"encoding/json"
	"os"
)

// SwarmStatus reports optional Swarm mode inspection and live-restore conflict checks.
type SwarmStatus struct {
	Enabled             bool   `json:"enabled"`
	LiveRestoreEnabled  bool   `json:"live_restore_enabled"`
	ConflictWarning     string `json:"conflict_warning,omitempty"`
}

// InspectDockerDaemonConfig checks /etc/docker/daemon.json (or provided path) for live-restore:true conflicts with Swarm.
func InspectDockerDaemonConfig(daemonJSONPath string, swarmActive bool) SwarmStatus {
	if daemonJSONPath == "" {
		daemonJSONPath = "/etc/docker/daemon.json"
	}
	st := SwarmStatus{Enabled: swarmActive}
	raw, err := os.ReadFile(daemonJSONPath)
	if err == nil {
		var cfg map[string]any
		if json.Unmarshal(raw, &cfg) == nil {
			if lr, ok := cfg["live-restore"].(bool); ok && lr {
				st.LiveRestoreEnabled = true
			}
		}
	}
	if st.Enabled && st.LiveRestoreEnabled {
		st.ConflictWarning = "Docker daemon has live-restore:true enabled which conflicts with Docker Swarm mode."
	}
	return st
}
