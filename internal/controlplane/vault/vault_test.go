package vault_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/vault"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func TestEnvelopeEncryptionScopingAndRedaction(t *testing.T) {
	ctx := context.Background()
	store, err := db.Open(ctx, "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	redactor := security.NewSecretRedactor()
	v, err := vault.NewVault(store, kek, redactor)
	if err != nil {
		t.Fatal(err)
	}

	orgA := &types.Organization{Name: "Org A", Slug: "org-a"}
	orgB := &types.Organization{Name: "Org B", Slug: "org-b"}
	_ = store.CreateOrganization(ctx, orgA)
	_ = store.CreateOrganization(ctx, orgB)

	itemA, err := v.SetSecret(ctx, orgA.ID, "org", orgA.ID, "DB_PASS", "super_secret_org_a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.SetSecret(ctx, orgA.ID, "env", "env-prod", "DB_PASS", "env_override_secret"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.SetSecret(ctx, orgB.ID, "org", orgB.ID, "DB_PASS", "org_b_secret"); err != nil {
		t.Fatal(err)
	}

	// Verify ciphertext stored in DB does not contain plaintext
	var ct []byte
	if err := store.QueryRow(ctx, `SELECT ciphertext FROM secrets WHERE id = ?`, itemA.ID).Scan(&ct); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ct, []byte("super_secret_org_a")) {
		t.Fatalf("ciphertext contained plaintext secret!")
	}

	// Verify scoped inheritance: env overrides org
	envVars, err := v.ResolveScopedEnv(ctx, orgA.ID, "proj-1", "env-prod", "stack-1")
	if err != nil {
		t.Fatal(err)
	}
	if envVars["DB_PASS"] != "env_override_secret" {
		t.Fatalf("expected env override, got %q", envVars["DB_PASS"])
	}

	// Verify wrong KEK cannot decrypt
	wrongKEK := make([]byte, 32)
	_, _ = rand.Read(wrongKEK)
	wrongVault, _ := vault.NewVault(store, wrongKEK, nil)
	if _, err := wrongVault.GetSecretDecrypted(ctx, itemA.ID); err == nil {
		t.Fatalf("expected decryption failure with wrong KEK")
	}

	// Verify log redaction
	redacted := redactor.Redact("error connecting: password=env_override_secret")
	if strings.Contains(redacted, "env_override_secret") {
		t.Fatalf("secret leaked after redaction: %s", redacted)
	}
}
