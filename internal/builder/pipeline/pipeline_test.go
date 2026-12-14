package pipeline_test

import (
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/builder/pipeline"
	"github.com/kingpac-dev/compose-seaport/internal/builder/scanner"
)

func TestBuildCommandPlanRailpackAndDockerfile(t *testing.T) {
	bin, args, err := pipeline.BuildCommandPlan(pipeline.BuildRequest{
		Builder:   "railpack",
		SourceDir: "/tmp/app",
		ImageTag:  "ghcr.io/demo/app:v1",
	}, map[string]string{"NPM_TOKEN": "/tmp/s1"})
	if err != nil {
		t.Fatal(err)
	}
	if bin != "railpack" || args[0] != "build" {
		t.Fatalf("unexpected railpack command: %s %v", bin, args)
	}

	bin2, args2, err := pipeline.BuildCommandPlan(pipeline.BuildRequest{
		Builder:   "dockerfile",
		SourceDir: "/tmp/app",
		ImageTag:  "ghcr.io/demo/app:v2",
		Push:      true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bin2 != "docker" || args2[0] != "buildx" {
		t.Fatalf("unexpected buildx command: %s %v", bin2, args2)
	}
}

func TestComposeSecurityLinter(t *testing.T) {
	yml := `
services:
  risky:
    image: ubuntu:latest
    privileged: true
    network_mode: host
    volumes:
      - /etc:/host-etc
`
	findings, err := scanner.LintComposeSecurity(yml, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) < 4 {
		t.Fatalf("expected >= 4 lint findings, got %+v", findings)
	}
}
