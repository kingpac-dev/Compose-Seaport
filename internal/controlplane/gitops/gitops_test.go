package gitops_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
)

func TestGitHubHMACAndWatchPaths(t *testing.T) {
	secret := "whsec_compose_seaport_test"
	payload := []byte(`{"ref":"refs/heads/main","after":"abc123","commits":[{"modified":["apps/web/index.ts"]}]}`)

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	if !gitops.VerifyGitHubSignature(secret, payload, sig) {
		t.Fatalf("expected valid HMAC signature to verify")
	}
	if gitops.VerifyGitHubSignature(secret, payload, "sha256=deadbeef") {
		t.Fatalf("expected invalid HMAC signature to fail")
	}

	ev, err := gitops.ParseGitHubPayload("push", payload)
	if err != nil {
		t.Fatal(err)
	}
	gs := &gitops.GitSource{
		Branch:           "main",
		WatchPaths:       []string{"apps/web/**"},
		PRPreviewEnabled: true,
	}
	if ok, action := gitops.ShouldTrigger(gs, ev); !ok || action != "deploy" {
		t.Fatalf("expected watch path match to trigger deploy, got (%v, %q)", ok, action)
	}

	gsAPIOnly := &gitops.GitSource{Branch: "main", WatchPaths: []string{"apps/api/**"}}
	if ok, _ := gitops.ShouldTrigger(gsAPIOnly, ev); ok {
		t.Fatalf("expected non-matching watch path to skip deploy")
	}

	prClose := &gitops.WebhookEvent{PREvent: "closed", PRNumber: 42}
	if ok, action := gitops.ShouldTrigger(gs, prClose); !ok || action != "cleanup_preview" {
		t.Fatalf("expected closed PR to trigger cleanup_preview, got (%v, %q)", ok, action)
	}
}
