package rollout

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/agent/proxy"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
	"gopkg.in/yaml.v3"
)

// RolloutBackend abstracts container start/healthcheck/stop operations during a rolling update,
// enabling deterministic unit & load testing as well as live Moby v29 orchestration.
type RolloutBackend interface {
	StartV2Replica(ctx context.Context, stackID string) (v2ID string, v2Addr string, err error)
	CheckHealth(ctx context.Context, v2ID, v2Addr string) (healthy bool, err error)
	StopAndRemove(ctx context.Context, containerID string) error
}

// RolloutSpec defines the parameters for a 4-step Zero-Downtime Rolling Update.
type RolloutSpec struct {
	StackID          string
	RouteID          string
	Domains          []string
	OldContainerID   string
	ComposeYAML      string
	StartPeriod      time.Duration
	HealthPollEvery  time.Duration
	DrainGracePeriod time.Duration
	EnableTLS        bool
}

// ValidateStaticYAMLPreFlight inspects Compose YAML for settings incompatible with zero-downtime parallel rollout.
func ValidateStaticYAMLPreFlight(composeYAML string) ([]types.PreFlightIssue, error) {
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(composeYAML), &doc); err != nil {
		return nil, fmt.Errorf("parse compose yaml: %w", err)
	}
	services, _ := doc["services"].(map[string]any)
	var issues []types.PreFlightIssue
	for svcName, raw := range services {
		svc, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if cn, ok := svc["container_name"].(string); ok && cn != "" {
			issues = append(issues, types.PreFlightIssue{
				Severity: "error",
				Service:  svcName,
				Field:    "container_name",
				Message:  fmt.Sprintf("service %q defines static container_name %q which conflicts during parallel v2 start", svcName, cn),
			})
		}
		if ports, ok := svc["ports"].([]any); ok {
			for _, p := range ports {
				ps := fmt.Sprint(p)
				if strings.Contains(ps, ":") {
					issues = append(issues, types.PreFlightIssue{
						Severity: "error",
						Service:  svcName,
						Field:    "ports",
						Message:  fmt.Sprintf("service %q binds static host port %q which blocks parallel v2 container", svcName, ps),
					})
				}
			}
		}
	}
	return issues, nil
}

// Controller executes the 4-step Non-Swarm Zero-Downtime Rolling Update with Auto-Rollback.
type Controller struct {
	proxy   proxy.ProxyDriver
	backend RolloutBackend
}

func NewController(proxyDrv proxy.ProxyDriver, backend RolloutBackend) *Controller {
	return &Controller{proxy: proxyDrv, backend: backend}
}

// Execute runs:
// 0. Pre-Flight YAML Validation
// 1. Parallel Start v2 (traffic stays 100% on v1)
// 2. Healthcheck Gate (auto-rollback v2 if unhealthy within StartPeriod)
// 3. Atomic Traffic Cutover via ProxyDriver.SwitchUpstreams
// 4. Drain Grace Period (default 15s) -> Stop & Remove v1
func (c *Controller) Execute(ctx context.Context, spec RolloutSpec, emit func(types.RolloutEvent)) error {
	send := func(step, status, msg string) {
		if emit != nil {
			emit(types.RolloutEvent{
				StackID:   spec.StackID,
				Step:      step,
				Status:    status,
				Message:   msg,
				Timestamp: time.Now().UnixMilli(),
			})
		}
	}

	if spec.StartPeriod <= 0 {
		spec.StartPeriod = 30 * time.Second
	}
	if spec.HealthPollEvery <= 0 {
		spec.HealthPollEvery = 500 * time.Millisecond
	}
	if spec.DrainGracePeriod == 0 {
		spec.DrainGracePeriod = 15 * time.Second
	}

	// Step 0: Pre-Flight YAML check
	if spec.ComposeYAML != "" {
		send("preflight", "running", "Validating Compose YAML for zero-downtime compatibility")
		issues, err := ValidateStaticYAMLPreFlight(spec.ComposeYAML)
		if err != nil {
			send("preflight", "failed", err.Error())
			return err
		}
		for _, iss := range issues {
			if iss.Severity == "error" {
				send("preflight", "failed", iss.Message)
				return fmt.Errorf("pre-flight check failed: %s", iss.Message)
			}
		}
		send("preflight", "ok", "Pre-flight YAML validation passed")
	}

	// Step 1: Parallel Start v2
	send("parallel_start", "running", "Starting v2 container alongside v1")
	v2ID, v2Addr, err := c.backend.StartV2Replica(ctx, spec.StackID)
	if err != nil {
		send("parallel_start", "failed", err.Error())
		return fmt.Errorf("parallel start v2: %w", err)
	}
	send("parallel_start", "ok", fmt.Sprintf("v2 container %s listening on %s", v2ID, v2Addr))

	// Step 2: Healthcheck Gate (auto-rollback on failure)
	send("healthcheck_gate", "running", "Waiting for v2 healthcheck gate")
	deadline := time.Now().Add(spec.StartPeriod)
	healthy := false
	for time.Now().Before(deadline) {
		ok, herr := c.backend.CheckHealth(ctx, v2ID, v2Addr)
		if herr == nil && ok {
			healthy = true
			break
		}
		select {
		case <-ctx.Done():
			_ = c.backend.StopAndRemove(context.Background(), v2ID)
			return ctx.Err()
		case <-time.After(spec.HealthPollEvery):
		}
	}
	if !healthy {
		send("rollback", "running", fmt.Sprintf("v2 %s failed healthcheck within %s; rolling back", v2ID, spec.StartPeriod))
		_ = c.backend.StopAndRemove(context.Background(), v2ID)
		send("rollback", "ok", "Auto-rollback complete; v1 continues serving 100% traffic")
		return fmt.Errorf("v2 failed healthcheck gate; auto-rolled back to v1")
	}
	send("healthcheck_gate", "ok", "v2 passed healthcheck gate")

	// Step 3: Atomic Traffic Cutover
	send("traffic_cutover", "running", fmt.Sprintf("Switching proxy route %s to %s", spec.RouteID, v2Addr))
	if err := c.proxy.SwitchUpstreams(ctx, spec.RouteID, []string{v2Addr}); err != nil {
		send("rollback", "running", "Proxy cutover failed; removing v2")
		_ = c.backend.StopAndRemove(context.Background(), v2ID)
		return fmt.Errorf("proxy cutover: %w", err)
	}
	send("traffic_cutover", "ok", "100% traffic switched to v2")

	// Step 4: Drain & Cleanup v1
	send("drain_cleanup", "running", fmt.Sprintf("Draining in-flight requests (%s) before stopping v1", spec.DrainGracePeriod))
	if spec.DrainGracePeriod > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(spec.DrainGracePeriod):
		}
	}
	if spec.OldContainerID != "" {
		if err := c.backend.StopAndRemove(context.Background(), spec.OldContainerID); err != nil {
			send("drain_cleanup", "failed", fmt.Sprintf("warning: cleanup v1 failed: %v", err))
		}
	}
	send("completed", "ok", "Zero-downtime rolling update completed")
	return nil
}
