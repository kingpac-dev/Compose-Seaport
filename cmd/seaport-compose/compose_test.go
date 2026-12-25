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

func TestComposeEnvHidesControlPlaneSecrets(t *testing.T) {
	host := []string{
		"PATH=/usr/bin", "HOME=/root", "DOCKER_HOST=unix:///var/run/docker.sock",
		"SEAPORT_MASTER_KEK=kek", "Seaport_Jwt_Secret=jwt", "RESTIC_PASSWORD=repo", "AWS_SECRET_ACCESS_KEY=aws", "APP_TOKEN=tok",
	}
	has := func(env []string, name string) bool {
		for _, kv := range env {
			if strings.HasPrefix(kv, name+"=") {
				return true
			}
		}
		return false
	}
	normal := composeEnv(host, map[string]string{"VAULT_KEY": "v"}, false)
	for _, name := range []string{"SEAPORT_MASTER_KEK", "Seaport_Jwt_Secret", "RESTIC_PASSWORD"} {
		if has(normal, name) {
			t.Fatalf("%s must never reach docker compose: %v", name, normal)
		}
	}
	for _, name := range []string{"PATH", "DOCKER_HOST", "AWS_SECRET_ACCESS_KEY", "APP_TOKEN", "VAULT_KEY"} {
		if !has(normal, name) {
			t.Fatalf("%s must be kept for ordinary stacks: %v", name, normal)
		}
	}
	isolated := composeEnv(host, nil, true)
	if len(isolated) != 3 || !has(isolated, "PATH") || !has(isolated, "HOME") || !has(isolated, "DOCKER_HOST") {
		t.Fatalf("a preview may only inherit what the docker CLI needs: %v", isolated)
	}
}

func TestComposeDownRejectsBadProjectNameBeforeRunningDocker(t *testing.T) {
	err := ComposeDown(context.Background(), DeployOptions{ProjectName: "../etc", ProjectOnly: true}, true)
	if err == nil || !strings.Contains(err.Error(), "invalid project_name") {
		t.Fatalf("expected project name validation, got %v", err)
	}
}
