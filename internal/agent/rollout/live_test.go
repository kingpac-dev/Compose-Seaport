package rollout

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/agent/composeclient"
	"github.com/kingpac-dev/compose-seaport/internal/agent/proxy"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// fakeStack simulates the Docker side of a rollout and records every step in order.
type fakeStack struct {
	containers []ContainerInfo
	issues     []types.PreFlightIssue
	events     []string
	healthy    bool
	nextIP     int
}

func (f *fakeStack) ConfigResolved(context.Context, composeclient.DeployOptions) (*types.ResolvedComposeResult, error) {
	return &types.ResolvedComposeResult{PreFlightIssues: f.issues}, nil
}

func (f *fakeStack) Pull(context.Context, composeclient.DeployOptions, func(string)) error {
	f.events = append(f.events, "pull")
	return nil
}

func (f *fakeStack) Up(_ context.Context, o composeclient.DeployOptions, _ func(string)) error {
	if len(o.Services) == 0 {
		f.events = append(f.events, "up all")
		if len(f.containers) == 0 {
			f.containers = append(f.containers, ContainerInfo{ID: "c1", Name: "shop-web-1", Service: "web", Running: true, IPs: map[string]string{"shop_default": "10.0.0.2"}})
		}
		return nil
	}
	svc := o.Services[0]
	f.events = append(f.events, fmt.Sprintf("up %s scale=%d no-deps=%v no-recreate=%v", svc, o.ScaleOverrides[svc], o.NoDeps, o.NoRecreate))
	f.nextIP++
	f.containers = append(f.containers, ContainerInfo{
		ID: fmt.Sprintf("new%d", f.nextIP), Name: fmt.Sprintf("shop-%s-%d", svc, f.nextIP+1), Service: svc, Running: true,
		IPs: map[string]string{"shop_default": fmt.Sprintf("10.0.0.%d", 2+f.nextIP)},
	})
	return nil
}

func (f *fakeStack) ProjectContainers(context.Context, string) ([]ContainerInfo, error) {
	return append([]ContainerInfo{}, f.containers...), nil
}

func (f *fakeStack) StopAndRemove(_ context.Context, id string) error {
	f.events = append(f.events, "remove "+id)
	kept := f.containers[:0]
	for _, c := range f.containers {
		if c.ID != id {
			kept = append(kept, c)
		}
	}
	f.containers = kept
	return nil
}

func (f *fakeStack) ForceRemove(ctx context.Context, id string) error {
	return f.StopAndRemove(ctx, id)
}
func (f *fakeStack) TailLogs(context.Context, string, int) []string {
	return []string{"fatal: cannot bind port"}
}

func (f *fakeStack) Name() string                      { return "fake" }
func (f *fakeStack) HealthCheck(context.Context) error { return nil }
func (f *fakeStack) RemoveRoute(context.Context, string) error {
	return nil
}
func (f *fakeStack) ApplyRoute(_ context.Context, spec proxy.RouteSpec) error {
	f.events = append(f.events, "apply "+spec.RouteID+" -> "+strings.Join(spec.UpstreamAddrs, ","))
	return nil
}
func (f *fakeStack) SwitchUpstreams(_ context.Context, routeID string, addrs []string) error {
	f.events = append(f.events, "switch "+routeID+" -> "+strings.Join(addrs, ","))
	return nil
}

func newFakeRollout(upstream string) (*fakeStack, *Live, RunRequest) {
	f := &fakeStack{
		healthy: true,
		containers: []ContainerInfo{
			{ID: "old", Name: "shop-web-1", Service: "web", Running: true, IPs: map[string]string{"shop_default": "10.0.0.2"}},
			{ID: "db", Name: "shop-db-1", Service: "db", Running: true, IPs: map[string]string{"shop_default": "10.0.0.9"}},
		},
	}
	live := &Live{Compose: f, Containers: f, Proxy: f, Probe: func(context.Context, string, string) bool { return f.healthy }}
	route := proxy.RouteSpec{RouteID: "shop", Domains: []string{"shop.example.com"}, UpstreamAddrs: []string{upstream}}
	other := proxy.RouteSpec{RouteID: "blog", Domains: []string{"blog.example.com"}, UpstreamAddrs: []string{"10.0.1.5:80"}}
	req := RunRequest{
		Options: composeclient.DeployOptions{ProjectName: "shop", StackDir: "/opt/stacks/core/shop"},
		Route:   route, NodeRoutes: []proxy.RouteSpec{other, route}, StartPeriodSec: 1, DrainSec: -1,
	}
	return f, live, req
}

func TestLiveRolloutMovesTrafficOnlyAfterTheNewContainerIsHealthy(t *testing.T) {
	f, live, req := newFakeRollout("10.0.0.2:8080")
	res := live.Run(context.Background(), req)
	if !res.OK || res.Mode != "zero_downtime" || res.Service != "web" || len(res.NewUpstreams) != 1 || res.NewUpstreams[0] != "10.0.0.3:8080" {
		t.Fatalf("unexpected result: %+v", res)
	}
	want := []string{
		"apply blog -> 10.0.1.5:80", // every route of the node is re-applied so none is lost
		"apply shop -> 10.0.0.2:8080",
		"pull",
		"up web scale=2 no-deps=true no-recreate=true", // second container beside the old one
		"switch shop -> 10.0.0.3:8080",                 // only after the health gate
		"remove old",                                   // only after the switch
		"up all",                                       // remaining services follow the compose file
	}
	if strings.Join(f.events, "\n") != strings.Join(want, "\n") {
		t.Fatalf("steps out of order:\n%s\nwant:\n%s", strings.Join(f.events, "\n"), strings.Join(want, "\n"))
	}
}

func TestLiveRolloutKeepsTheOldContainerWhenTheNewOneNeverGetsHealthy(t *testing.T) {
	f, live, req := newFakeRollout("10.0.0.2:8080")
	f.healthy = false
	res := live.Run(context.Background(), req)
	if res.OK || !strings.Contains(res.Error, "healthcheck") {
		t.Fatalf("expected a health gate failure: %+v", res)
	}
	events := strings.Join(f.events, "\n")
	if strings.Contains(events, "switch") || strings.Contains(events, "remove old") || !strings.Contains(events, "remove new1") {
		t.Fatalf("traffic must stay on the old container and the new one must be removed:\n%s", events)
	}
	if len(f.containers) != 2 || f.containers[0].ID != "old" {
		t.Fatalf("old containers must be untouched: %+v", f.containers)
	}
	if !strings.Contains(strings.Join(res.Logs, "\n"), "fatal: cannot bind port") {
		t.Fatalf("the failed container's output must be in the rollout log: %q", res.Logs)
	}
	if f.events[len(f.events)-1] != "apply shop -> 10.0.0.2:8080" {
		t.Fatalf("the previous route must be re-applied last:\n%s", events)
	}
}

func TestLiveRolloutRefusesBeforeChangingAnything(t *testing.T) {
	// The route does not lead to a container of this stack.
	f, live, req := newFakeRollout("172.18.0.99:8080")
	if res := live.Run(context.Background(), req); res.OK || !strings.Contains(res.Error, "does not point at a running container") || len(f.events) != 0 {
		t.Fatalf("expected refusal without side effects: %+v / %v", res, f.events)
	}

	// The routed service cannot run twice; the same setting on another service does not matter.
	f, live, req = newFakeRollout("10.0.0.2:8080")
	f.issues = []types.PreFlightIssue{{Service: "db", Field: "container_name", Message: "static container_name"}}
	if res := live.Run(context.Background(), req); !res.OK {
		t.Fatalf("a fixed name on an unrouted service must not block: %+v", res)
	}
	f, live, req = newFakeRollout("10.0.0.2:8080")
	f.issues = []types.PreFlightIssue{{Service: "web", Field: "ports", Message: "static host port 8080:80"}}
	if res := live.Run(context.Background(), req); res.OK || !strings.Contains(res.Error, "static host port") || len(f.events) != 0 {
		t.Fatalf("a fixed host port on the routed service must stop the rollout first: %+v / %v", res, f.events)
	}

	// Two containers of the routed service.
	f, live, req = newFakeRollout("10.0.0.2:8080")
	f.containers = append(f.containers, ContainerInfo{ID: "old2", Name: "shop-web-2", Service: "web", Running: true, IPs: map[string]string{"shop_default": "10.0.0.4"}})
	if res := live.Run(context.Background(), req); res.OK || !strings.Contains(res.Error, "runs 2 containers") || len(f.events) != 0 {
		t.Fatalf("expected refusal for a scaled service: %+v", res)
	}
}

func TestLiveRolloutFindsTheServiceByNameAndStartsAStoppedStack(t *testing.T) {
	f, live, req := newFakeRollout("web:8080")
	if res := live.Run(context.Background(), req); !res.OK || res.NewUpstreams[0] != "10.0.0.3:8080" {
		t.Fatalf("an upstream given as service name must work and become an address: %+v", res)
	}

	f, live, req = newFakeRollout("10.0.0.2:8080")
	f.containers = nil
	res := live.Run(context.Background(), req)
	if !res.OK || res.Mode != "started" || strings.Join(f.events, ",") != "pull,up all" || len(res.NewUpstreams) != 0 {
		t.Fatalf("a stopped stack is simply started: %+v / %v", res, f.events)
	}
}

func TestParseInspect(t *testing.T) {
	raw := `[{"Id":"abc","Name":"/shop-web-1","Config":{"Labels":{"com.docker.compose.service":"web"}},
	  "State":{"Running":true,"Health":{"Status":"starting"}},
	  "NetworkSettings":{"Networks":{"shop_default":{"IPAddress":"172.20.0.3"},"none":{"IPAddress":""}}}},
	 {"Id":"def","Name":"/shop-db-1","Config":{"Labels":{}},"State":{"Running":false},"NetworkSettings":{"Networks":{}}}]`
	got, err := parseInspect([]byte(raw))
	if err != nil || len(got) != 2 {
		t.Fatalf("parse: %v %+v", err, got)
	}
	web := got[1]
	if web.Name != "shop-web-1" || web.Service != "web" || !web.Running || web.Health != "starting" || len(web.IPs) != 1 || web.IPs["shop_default"] != "172.20.0.3" {
		t.Fatalf("unexpected container info: %+v", web)
	}
	if got[0].Running || got[0].Health != "" {
		t.Fatalf("stopped container without healthcheck parsed wrong: %+v", got[0])
	}
}
