package gitops_test

import (
	"context"
	"crypto/rand"
	"os"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/vault"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// TestPostgresPreviewStore applies every migration to a real PostgreSQL server and exercises the pull request
// preview storage there. It runs only with SEAPORT_TEST_POSTGRES_DSN set to an empty, disposable database.
func TestPostgresPreviewStore(t *testing.T) {
	dsn := os.Getenv("SEAPORT_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set SEAPORT_TEST_POSTGRES_DSN to test against PostgreSQL")
	}
	ctx := context.Background()
	store, err := db.Open(ctx, "postgres", dsn)
	if err != nil {
		t.Fatalf("open + migrate: %v", err)
	}
	defer store.Close()
	// Migrations run again on every start and must stay repeatable.
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("second migration run: %v", err)
	}
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	v, err := vault.NewVault(store, kek, security.NewSecretRedactor())
	if err != nil {
		t.Fatal(err)
	}

	org := &types.Organization{Name: "pg-org", Slug: "pg-org"}
	if err := store.CreateOrganization(ctx, org); err != nil {
		t.Fatal(err)
	}
	project := &types.Project{OrgID: org.ID, Name: "core", Slug: "core"}
	if err := store.CreateProject(ctx, project); err != nil {
		t.Fatal(err)
	}
	env := &types.Environment{ProjectID: project.ID, Name: "prod", Slug: "prod"}
	if err := store.CreateEnvironment(ctx, env); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertNode(ctx, &types.Node{ID: "local-node", OrgID: org.ID, Name: "local", Role: "hybrid", Status: "online"}); err != nil {
		t.Fatal(err)
	}
	parent := &types.Stack{EnvID: env.ID, NodeID: "local-node", Name: "web", ProjectSlug: "core", Status: "saved"}
	preview := &types.Stack{EnvID: env.ID, NodeID: "local-node", Name: "web-pr-7", ProjectSlug: "core", Status: "saved"}
	for _, st := range []*types.Stack{parent, preview} {
		if err := store.UpsertStack(ctx, st); err != nil {
			t.Fatal(err)
		}
	}

	svc := gitops.NewService(store)
	if err := svc.UpsertGitSource(ctx, &gitops.GitSource{StackID: parent.ID, Provider: "github", RepoURL: "https://example.com/r.git", PRPreviewEnabled: true}); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"A=1\n", "A=2\n"} {
		if err := svc.SavePreviewEnv(ctx, parent.ID, value, v); err != nil {
			t.Fatalf("save preview env: %v", err)
		}
	}
	if got, err := svc.LoadPreviewEnv(ctx, parent.ID, v); err != nil || got != "A=2\n" {
		t.Fatalf("load preview env: %q %v", got, err)
	}
	sources, err := svc.ListGitSources(ctx)
	if err != nil || len(sources) != 1 || !sources[0].HasPreviewEnv || !sources[0].PRPreviewEnabled {
		t.Fatalf("list git sources: %+v %v", sources, err)
	}
	for _, branch := range []string{"feature", "feature-2"} {
		if err := svc.SavePreviewLink(ctx, &gitops.StackPreview{StackID: preview.ID, ParentStackID: parent.ID, PRNumber: 7, Branch: branch}); err != nil {
			t.Fatalf("save preview link: %v", err)
		}
	}
	link, err := svc.GetPreviewByPR(ctx, parent.ID, 7)
	if err != nil || link == nil || link.StackID != preview.ID || link.Branch != "feature-2" {
		t.Fatalf("get preview by pr: %+v %v", link, err)
	}
	if none, err := svc.GetPreviewLink(ctx, parent.ID); err != nil || none != nil {
		t.Fatalf("an ordinary stack is not a preview: %+v %v", none, err)
	}
	if list, err := svc.ListPreviews(ctx, ""); err != nil || len(list) != 1 {
		t.Fatalf("list previews: %+v %v", list, err)
	}
	// Deleting the stack a preview belongs to removes the link and the preview variables with it.
	if err := store.DeleteStackRecord(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	if gone, err := svc.GetPreviewLink(ctx, preview.ID); err != nil || gone != nil {
		t.Fatalf("link must cascade: %+v %v", gone, err)
	}
	if got, err := svc.LoadPreviewEnv(ctx, parent.ID, v); err != nil || got != "" {
		t.Fatalf("preview variables must cascade: %q %v", got, err)
	}
}
