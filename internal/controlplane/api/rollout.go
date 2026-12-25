package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/agent/composeclient"
	"github.com/kingpac-dev/compose-seaport/internal/agent/proxy"
	"github.com/kingpac-dev/compose-seaport/internal/agent/rollout"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// stackActionAttempts returns how often a stack action may run. A rollout replaces containers step by step, so
// repeating a failed one blindly could start again from a half-finished state; every other action keeps the
// queue default.
func stackActionAttempts(action string) int {
	if action == "rollout" {
		return 1
	}
	return 0
}

type savedRoute struct {
	RowID   string
	StackID string
	Spec    proxy.RouteSpec
}

// nodeRoutes loads every saved reverse proxy route of a node. The route ID a proxy driver knows is the stack name.
func (s *Server) nodeRoutes(ctx context.Context, nodeID string) ([]savedRoute, error) {
	if nodeID == "" {
		nodeID = "local-node"
	}
	rows, err := s.Store.Query(ctx, `
		SELECT r.id, r.stack_id, st.name, COALESCE(st.node_id, ''), r.domains_json, r.upstream_addrs_json, r.enable_tls, r.challenge_type, r.dns_provider,
		       COALESCE(p.geo_region, ''), COALESCE(p.lb_policy, ''), COALESCE(p.health_path, ''), COALESCE(p.health_interval_sec, 0), COALESCE(p.failover_addrs_json, '[]')
		FROM proxy_routes r
		JOIN stacks st ON st.id = r.stack_id
		LEFT JOIN proxy_route_policies p ON p.route_id = r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []savedRoute
	for rows.Next() {
		var route savedRoute
		var stackNode, domJ, upJ, failoverJ string
		var tlsInt int
		spec := &route.Spec
		if err := rows.Scan(&route.RowID, &route.StackID, &spec.RouteID, &stackNode, &domJ, &upJ, &tlsInt, &spec.ChallengeType, &spec.DNSProvider,
			&spec.GeoRegion, &spec.LBPolicy, &spec.HealthCheckPath, &spec.HealthIntervalSec, &failoverJ); err != nil {
			continue
		}
		if stackNode == "" {
			stackNode = "local-node"
		}
		if stackNode != nodeID {
			continue
		}
		_ = json.Unmarshal([]byte(domJ), &spec.Domains)
		_ = json.Unmarshal([]byte(upJ), &spec.UpstreamAddrs)
		_ = json.Unmarshal([]byte(failoverJ), &spec.FailoverAddrs)
		spec.EnableTLS = tlsInt == 1
		out = append(out, route)
	}
	return out, rows.Err()
}

// rolloutTimeout bounds one rollout: image pull, start period of the new container, drain and cleanup.
const rolloutTimeout = 30 * time.Minute

// executeRollout replaces the container behind the stack's proxy route without interrupting traffic. It needs a
// proxy route, because switching that route is what moves the traffic; without one it fails before anything is
// changed instead of quietly restarting the stack.
func (s *Server) executeRollout(ctx context.Context, st *types.Stack, opts composeclient.DeployOptions, sink func(string)) error {
	routes, err := s.nodeRoutes(ctx, st.NodeID)
	if err != nil {
		return fmt.Errorf("load proxy routes: %w", err)
	}
	var own *savedRoute
	specs := make([]proxy.RouteSpec, 0, len(routes))
	for i := range routes {
		specs = append(specs, routes[i].Spec)
		if routes[i].StackID == st.ID {
			own = &routes[i]
		}
	}
	if own == nil {
		return fmt.Errorf("stack %s has no reverse proxy route, so there is no traffic to switch between an old and a new container. Add a proxy route for it, or use Pull and Up, which restarts the stack with a short interruption", st.Name)
	}
	if err := s.requireAgentCapability(ctx, st.NodeID, "rollout.run"); err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, rolloutTimeout)
	defer cancel()
	var res rollout.RunResult
	err = s.callAgent(runCtx, st.NodeID, "rollout.run", rollout.RunRequest{
		Options: opts, Route: own.Spec, NodeRoutes: specs, StartPeriodSec: 120, DrainSec: 15,
	}, &res)
	for _, line := range res.Logs {
		sink(s.Vault.Redactor().Redact(line))
	}
	if err != nil {
		return fmt.Errorf("rollout did not finish on node %s: %w", st.NodeID, err)
	}
	if len(res.NewUpstreams) > 0 {
		// The route now points at the new container; remember that for the next restart of the proxy.
		upJ, _ := json.Marshal(res.NewUpstreams)
		if _, uerr := s.Store.Exec(ctx, `UPDATE proxy_routes SET upstream_addrs_json = ?, updated_at = ? WHERE id = ?`, string(upJ), db.NowMillis(), own.RowID); uerr != nil {
			sink("warning: the new upstream address could not be saved: " + uerr.Error())
		}
	}
	if !res.OK {
		return errors.New(s.Vault.Redactor().Redact(res.Error))
	}
	return nil
}
