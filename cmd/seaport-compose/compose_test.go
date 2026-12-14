package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigResolvedPrecedenceAndPreflight(t *testing.T) {
	dir := t.TempDir()
	composeContent := `
services:
  web:
    image: nginx:${NGINX_TAG:-alpine}
    container_name: fixed-web
    ports:
      - "8080:80"
    environment:
      APP_MODE: production
      PORT: "80"
    networks:
      - app_net
    volumes:
      - ./html:/usr/share/nginx/html
networks:
  app_net:
    internal: true
`
	envContent := "NGINX_TAG=1.27-alpine\nAPP_MODE=staging\n"
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(composeContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(envContent), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := ConfigResolved(context.Background(), DeployOptions{
		StackDir:     dir,
		ProjectName:  "demo-stack",
		ComposeFiles: []string{"compose.yaml"},
	})
	if err != nil {
		t.Fatalf("ConfigResolved failed: %v", err)
	}
	if !strings.Contains(res.ResolvedYAML, "nginx:1.27-alpine") {
		t.Fatalf("expected interpolated nginx:1.27-alpine in resolved yaml:\n%s", res.ResolvedYAML)
	}
	if len(res.PreFlightIssues) < 2 {
		t.Fatalf("expected pre-flight warnings for container_name and static ports, got %+v", res.PreFlightIssues)
	}
	if len(res.Topology.Nodes) == 0 || len(res.Topology.Edges) == 0 {
		t.Fatalf("expected non-empty topology graph, got %+v", res.Topology)
	}
	foundOverride := false
	for _, entry := range res.EnvPrecedence {
		if entry.Key == "APP_MODE" && entry.Source == "compose_env" && entry.Overridden {
			foundOverride = true
		}
	}
	if !foundOverride {
		t.Fatalf("expected APP_MODE override flag in EnvPrecedence: %+v", res.EnvPrecedence)
	}
}
