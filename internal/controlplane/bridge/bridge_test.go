package bridge_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/agent/securefs"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/bridge"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/vault"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

type testStackWriter struct {
	fs *securefs.Manager
}

func (w *testStackWriter) WriteStackFiles(_ context.Context, _, projectSlug, stackName string, files types.StackFiles) (string, error) {
	return w.fs.WriteStackFiles(projectSlug, stackName, files)
}

func TestPortainerCoexistenceDryRunAndTakeover(t *testing.T) {
	var stopCalled atomic.Bool
	mockPortainer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "ptr_test_key_123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/endpoints":
			_ = json.NewEncoder(w).Encode([]bridge.PortainerEndpoint{
				{ID: 1, Name: "primary-vps", Type: 1, Status: 1},
			})
		case "/api/stacks":
			_ = json.NewEncoder(w).Encode([]bridge.PortainerStack{
				{
					ID:         7,
					Name:       "blog-app",
					Type:       2, // Compose
					EndpointID: 1,
					Status:     1,
					Env:        []bridge.PortainerEnvVar{{Name: "BLOG_URL", Value: "https://blog.example.com"}},
				},
			})
		case "/api/stacks/7/file":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"StackFileContent": "services:\n  web:\n    image: ghost:5-alpine\n    volumes:\n      - ./content:/var/lib/ghost/content\n",
			})
		case "/api/endpoints/1/docker/containers/json":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "ctr-1", "Names": []string{"/blog-app-web-1"}}})
		case "/api/endpoints/1/docker/containers/ctr-1/stop":
			stopCalled.Store(true)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockPortainer.Close()

	ctx := context.Background()
	store, err := db.Open(ctx, "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	org := &types.Organization{Name: "Org", Slug: "org"}
	_ = store.CreateOrganization(ctx, org)
	proj := &types.Project{OrgID: org.ID, Name: "Web", Slug: "web"}
	_ = store.CreateProject(ctx, proj)
	env := &types.Environment{ProjectID: proj.ID, Name: "prod", Slug: "prod"}
	_ = store.CreateEnvironment(ctx, env)
	node := &types.Node{ID: "node-1", OrgID: org.ID, Name: "vps-1", Role: "runtime", Status: "online"}
	_ = store.UpsertNode(ctx, node)

	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	v, _ := vault.NewVault(store, kek, nil)

	br := bridge.NewService(store, v, true)
	conn, err := br.Connect(ctx, org.ID, "Legacy Portainer", mockPortainer.URL, "ptr_test_key_123", false)
	if err != nil {
		t.Fatal(err)
	}
	if conn.Status != "connected" {
		t.Fatalf("expected connected status, got %s", conn.Status)
	}

	// Phase 1: Co-existence listing
	eps, err := br.ListEndpoints(ctx, org.ID, conn.ID)
	if err != nil || len(eps) != 1 {
		t.Fatalf("expected 1 Portainer endpoint, got %+v (err=%v)", eps, err)
	}

	// Phase 2: Dry-run Readiness Audit
	rep, err := br.AnalyzeMigrationReadiness(ctx, org.ID, conn.ID, 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.RelativeMounts) != 1 {
		t.Fatalf("expected relative mount warning in dry-run audit, got %+v", rep)
	}

	// Phase 3: Guided File-First Takeover (MUST NOT stop running containers)
	stacksDir := filepath.Join(t.TempDir(), "stacks")
	fsMgr, _ := securefs.NewManager(stacksDir)
	adopted, err := br.ExecuteFileFirstTakeover(ctx, org.ID, bridge.TakeoverRequest{
		ConnectionID:     conn.ID,
		PortainerStackID: 7,
		TargetEnvID:      env.ID,
		TargetNodeID:     node.ID,
		ProjectSlug:      "web",
		StackSlug:        "blog-app",
	}, &testStackWriter{fs: fsMgr})
	if err != nil {
		t.Fatal(err)
	}
	if stopCalled.Load() {
		t.Fatalf("Portainer takeover MUST NOT stop running containers!")
	}
	files, _, err := fsMgr.ReadStackFiles("web", "blog-app")
	if err != nil {
		t.Fatal(err)
	}
	if files.DotEnv != "BLOG_URL=https://blog.example.com\n" || adopted.DiskPath == "" {
		t.Fatalf("unexpected adopted stack files: %+v / %+v", files, adopted)
	}
}
