package db_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func TestSQLiteWALAndMigrations(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "seaport.db")
	store, err := db.Open(ctx, "sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite WAL: %v", err)
	}
	defer store.Close()

	var mode string
	if err := store.QueryRow(ctx, `PRAGMA journal_mode;`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Fatalf("expected WAL journal_mode, got %q", mode)
	}

	org := &types.Organization{Name: "Acme", Slug: "acme"}
	if err := store.CreateOrganization(ctx, org); err != nil {
		t.Fatal(err)
	}
	proj := &types.Project{OrgID: org.ID, Name: "Core", Slug: "core"}
	if err := store.CreateProject(ctx, proj); err != nil {
		t.Fatal(err)
	}
	env := &types.Environment{ProjectID: proj.ID, Name: "prod", Slug: "prod"}
	if err := store.CreateEnvironment(ctx, env); err != nil {
		t.Fatal(err)
	}
	gotOrg, gotProj, err := store.GetEnvironmentScope(ctx, env.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotOrg != org.ID || gotProj != proj.ID {
		t.Fatalf("scope mismatch: got (%s, %s), want (%s, %s)", gotOrg, gotProj, org.ID, proj.ID)
	}
}

func TestPostgresPlaceholderRebind(t *testing.T) {
	d := &db.DB{Driver: "postgres"}
	got := d.Rebind(`SELECT * FROM stacks WHERE env_id = ? AND name = ? AND status != '?'`)
	want := `SELECT * FROM stacks WHERE env_id = $1 AND name = $2 AND status != '?'`
	if got != want {
		t.Fatalf("Rebind mismatch:\ngot:  %s\nwant: %s", got, want)
	}
}
