package gitops_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
	"gopkg.in/yaml.v3"
)

func TestV23PreviewStackName(t *testing.T) {
	valid := regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	if got := gitops.PreviewStackName("prod-web", "id1", 7); got != "prod-web-pr-7" {
		t.Fatalf("short name: got %q", got)
	}
	long := strings.Repeat("a", 60)
	a, b := gitops.PreviewStackName(long, "id1", 123), gitops.PreviewStackName(long, "id2", 123)
	if !valid.MatchString(a) || !strings.HasSuffix(a, "-pr-123") || a == b {
		t.Fatalf("long names must stay valid and differ per stack: %q %q", a, b)
	}
	if c := gitops.PreviewStackName(long, "id1", 124); c == a {
		t.Fatalf("different pull requests must get different names: %q", c)
	}
}

func TestV23IsolatePreviewComposeAdapts(t *testing.T) {
	in := `
name: shop
x-common: &common
  restart: unless-stopped
  labels:
    traefik.http.routers.web.rule: Host(` + "`shop.example.com`" + `)
services:
  web:
    <<: *common
    image: registry.example.com/shop:${TAG:-latest}
    build: .
    container_name: shop-web
    ports:
      - "8080:80"
      - "127.0.0.1:9000:9000/udp"
      - "${APP_PORT:-3000}:3000"
      - "9090-9091:8080-8081"
      - "4000"
      - target: 5000
        published: "5000"
    environment:
      VERSION: "1.10"
    networks:
      front:
        ipv4_address: 172.30.0.10
        aliases: [shop]
    volumes:
      - data:/var/lib/shop
      - /var/cache/shop
      - ./conf:/etc/shop:ro
    deploy:
      labels: {a: b}
      resources:
        limits: {memory: 256M}
  db:
    image: postgres:16
    cap_drop: [ALL]
    cap_add: [CHOWN, SETUID, SETGID]
    security_opt: [no-new-privileges:true]
    volumes:
      - type: volume
        source: pgdata
        target: /var/lib/postgresql/data
volumes:
  data:
    name: shop_production_data
    external: true
  pgdata:
    driver: local
    driver_opts: {type: none, o: bind, device: /srv/pg}
networks:
  front:
    name: proxy
    external: true
  back:
    internal: true
`
	out, notes, err := gitops.IsolatePreviewCompose(in)
	if err != nil {
		t.Fatalf("isolate: %v", err)
	}
	var doc struct {
		Name     string `yaml:"name"`
		Services map[string]struct {
			Image         string         `yaml:"image"`
			Build         any            `yaml:"build"`
			ContainerName string         `yaml:"container_name"`
			Labels        any            `yaml:"labels"`
			Restart       string         `yaml:"restart"`
			Ports         []any          `yaml:"ports"`
			Environment   map[string]any `yaml:"environment"`
			Networks      map[string]any `yaml:"networks"`
			Deploy        map[string]any `yaml:"deploy"`
		} `yaml:"services"`
		Volumes  map[string]map[string]any `yaml:"volumes"`
		Networks map[string]map[string]any `yaml:"networks"`
	}
	if err := yaml.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("output is not yaml: %v\n%s", err, out)
	}
	web := doc.Services["web"]
	if doc.Name != "" || web.ContainerName != "" || web.Labels != nil || web.Build != nil || web.Deploy["labels"] != nil {
		t.Fatalf("name, container_name, labels and build must be removed:\n%s", out)
	}
	if web.Restart != "unless-stopped" || web.Image != "registry.example.com/shop:${TAG:-latest}" || web.Environment["VERSION"] != "1.10" {
		t.Fatalf("merged anchors, variables and quoted values must survive:\n%s", out)
	}
	for _, host := range []string{"8080:", "9000:9000", "published", "9090", "shop_production_data", "/srv/pg", "proxy", "172.30.0.10", "external"} {
		if strings.Contains(out, host) {
			t.Fatalf("output still contains %q:\n%s", host, out)
		}
	}
	// 1 + 1 + 1 + 2 (range) + 1 + 1 entries, none with a published port.
	if len(web.Ports) != 7 {
		t.Fatalf("want 7 port entries, got %d:\n%s", len(web.Ports), out)
	}
	udp, _ := web.Ports[1].(map[string]any)
	if udp["host_ip"] != "127.0.0.1" || udp["protocol"] != "udp" || udp["target"] != 9000 {
		t.Fatalf("host ip and protocol must be kept without a host port: %v", udp)
	}
	if variable, _ := web.Ports[2].(map[string]any); variable["target"] != 3000 {
		t.Fatalf("variable host port must be dropped: %v", web.Ports[2])
	}
	if web.Ports[5] != "4000" {
		t.Fatalf("container-only port must stay as written: %v", web.Ports[5])
	}
	if len(doc.Volumes["data"]) != 0 || len(doc.Volumes["pgdata"]) != 0 || len(doc.Networks["front"]) != 0 || doc.Networks["back"]["internal"] != true {
		t.Fatalf("volumes and networks must become plain project resources:\n%s", out)
	}
	if front, _ := web.Networks["front"].(map[string]any); front["ipv4_address"] != nil || front["aliases"] == nil {
		t.Fatalf("fixed address must go, aliases must stay: %v", web.Networks["front"])
	}
	if len(notes) < 6 {
		t.Fatalf("every adaptation must be reported, got %q", notes)
	}
	again, notesAgain, err := gitops.IsolatePreviewCompose(out)
	if err != nil || again != out {
		t.Fatalf("isolation must be idempotent: err=%v\n--- first\n%s\n--- second\n%s", err, out, again)
	}
	for _, n := range notesAgain {
		if !strings.Contains(n, "preview folder") {
			t.Fatalf("second pass changed something: %q", n)
		}
	}
}

func TestV23IsolatePreviewComposeRejects(t *testing.T) {
	svc := func(body string) string { return "services:\n  web:\n    image: nginx:1\n" + body }
	cases := map[string]string{
		"absolute bind":            svc("    volumes: [\"/srv/data:/data\"]\n"),
		"read-only docker socket":  svc("    volumes: [\"/var/run/docker.sock:/var/run/docker.sock:ro\"]\n"),
		"home bind":                svc("    volumes: [\"~/secrets:/s\"]\n"),
		"variable bind":            svc("    volumes: [\"${DIR}:/data\"]\n"),
		"variable anonymous":       svc("    volumes: [\"${DIR}\"]\n"),
		"windows bind":             svc("    volumes: [\"C:\\\\data:/data\"]\n"),
		"escaping bind":            svc("    volumes: [\"./../other:/data\"]\n"),
		"long bind":                svc("    volumes:\n      - {type: bind, source: /etc, target: /host}\n"),
		"long bind variable":       svc("    volumes:\n      - {type: bind, source: \"${X}\", target: /host}\n"),
		"npipe":                    svc("    volumes:\n      - {type: npipe, source: \"\\\\\\\\.\\\\pipe\\\\docker_engine\", target: /p}\n"),
		"privileged bool":          svc("    privileged: true\n"),
		"privileged string":        svc("    privileged: \"true\"\n"),
		"privileged variable":      svc("    privileged: ${P}\n"),
		"host network":             svc("    network_mode: host\n"),
		"container network":        svc("    network_mode: container:prod-db\n"),
		"variable network mode":    svc("    network_mode: ${MODE}\n"),
		"host pid":                 svc("    pid: host\n"),
		"container ipc":            svc("    ipc: container:prod-db\n"),
		"volumes_from container":   svc("    volumes_from: [\"container:prod-db\"]\n"),
		"external_links":           svc("    external_links: [\"prod-db:db\"]\n"),
		"absolute env_file":        svc("    env_file: /opt/stacks/core/prod-web/.env\n"),
		"escaping env_file":        svc("    env_file: [../prod-web/.env]\n"),
		"env_file path variable":   svc("    env_file:\n      - path: ${F}\n"),
		"devices":                  svc("    devices: [\"/dev/sda:/dev/sda\"]\n"),
		"device rules":             svc("    device_cgroup_rules: [\"b 8:* rwm\"]\n"),
		"api socket":               svc("    use_api_socket: true\n"),
		"provider":                 "services:\n  web:\n    provider: {type: sh}\n",
		"post_start":               svc("    post_start:\n      - {command: id, privileged: true}\n"),
		"cap_add":                  svc("    cap_add: [SYS_TIME]\n"),
		"cap_add variable":         svc("    cap_add: [\"${CAP}\"]\n"),
		"security_opt":             svc("    security_opt: [\"seccomp:unconfined\"]\n"),
		"userns":                   svc("    userns_mode: host\n"),
		"runtime":                  svc("    runtime: sysbox-runc\n"),
		"cgroup parent":            svc("    cgroup_parent: system.slice\n"),
		"gpu reservation":          svc("    deploy:\n      resources:\n        reservations:\n          devices: [{capabilities: [gpu]}]\n"),
		"extends file":             svc("    extends: {file: ../prod/compose.yaml, service: web}\n"),
		"build only":               "services:\n  web:\n    build: .\n",
		"include":                  "include: [/opt/stacks/core/prod-web/compose.yaml]\n" + svc(""),
		"secret file":              svc("") + "secrets:\n  key:\n    file: /etc/shadow\n",
		"config external":          svc("") + "configs:\n  c:\n    external: true\n",
		"port range with variable": svc("    ports: [\"8080:${A}-${B}\"]\n"),
		"no services":              "volumes:\n  data: {}\n",
		"not yaml":                 "services: [",
	}
	for name, in := range cases {
		if out, _, err := gitops.IsolatePreviewCompose(in); err == nil {
			t.Errorf("%s: expected rejection, got:\n%s", name, out)
		}
	}
	// A variable that hides a full host mapping can only ever become a container port.
	out, _, err := gitops.IsolatePreviewCompose(svc("    ports: [\"${SPEC}\"]\n"))
	if err != nil || !strings.Contains(out, "target: ${SPEC}") || strings.Contains(out, "- ${SPEC}") {
		t.Fatalf("variable port must become a long-syntax target: err=%v\n%s", err, out)
	}
}

func TestV23WebhookPullRequestRules(t *testing.T) {
	gs := &gitops.GitSource{Branch: "main", PRPreviewEnabled: true}
	gh := func(action, headRepo, baseRef string) *gitops.WebhookEvent {
		head := `null`
		if headRepo != "" {
			head = `{"id":0,"full_name":"` + headRepo + `"}`
		}
		ev, err := gitops.ParseGitHubPayload("pull_request", []byte(`{"action":"`+action+`","number":7,"pull_request":{"head":{"ref":"feature","sha":"abc","repo":`+head+`},"base":{"ref":"`+baseRef+`","repo":{"id":0,"full_name":"Org/App"}}}}`))
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	for _, tc := range []struct {
		name string
		ev   *gitops.WebhookEvent
		want string
	}{
		{"same repo opened", gh("opened", "org/app", "main"), "deploy_preview"},
		{"same repo synchronize", gh("synchronize", "org/app", "main"), "deploy_preview"},
		{"fork", gh("opened", "attacker/app", "main"), ""},
		{"deleted fork", gh("opened", "", "main"), ""},
		{"other base branch", gh("opened", "org/app", "develop"), ""},
		{"labeled", gh("labeled", "org/app", "main"), ""},
		{"fork closed still cleans up", gh("closed", "attacker/app", "main"), "cleanup_preview"},
	} {
		if got, reason := gitops.EvaluateTrigger(gs, tc.ev); got != tc.want || (got == "" && reason == "") {
			t.Errorf("%s: got (%q, %q), want %q", tc.name, got, reason, tc.want)
		}
	}
	if got, _ := gitops.EvaluateTrigger(&gitops.GitSource{Branch: "main"}, gh("opened", "org/app", "main")); got != "" {
		t.Errorf("previews are off by default, got %q", got)
	}
	// GitHub IDs win over names when both are present.
	ev, _ := gitops.ParseGitHubPayload("pull_request", []byte(`{"action":"opened","number":1,"pull_request":{"head":{"ref":"f","repo":{"id":2,"full_name":"org/app"}},"base":{"ref":"main","repo":{"id":1,"full_name":"org/app"}}}}`))
	if !ev.FromFork {
		t.Errorf("different repository ids must count as a fork")
	}

	gl := func(action string, source, target int) *gitops.WebhookEvent {
		ev, err := gitops.ParseGitLabPayload([]byte(`{"object_kind":"merge_request","object_attributes":{"action":"` + action + `","state":"opened","iid":3,"source_branch":"feature","target_branch":"main","source_project_id":` + string(rune('0'+source)) + `,"target_project_id":` + string(rune('0'+target)) + `,"last_commit":{"id":"def"}}}`))
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	if got, _ := gitops.EvaluateTrigger(gs, gl("open", 5, 5)); got != "deploy_preview" {
		t.Errorf("gitlab same project: got %q", got)
	}
	if got, _ := gitops.EvaluateTrigger(gs, gl("update", 6, 5)); got != "" {
		t.Errorf("gitlab fork: got %q", got)
	}
	if got, _ := gitops.EvaluateTrigger(gs, gl("approved", 5, 5)); got != "" {
		t.Errorf("gitlab approval must not redeploy: got %q", got)
	}
	// An ignored merge request event must never fall through to a branch deploy.
	if got, _ := gitops.EvaluateTrigger(&gitops.GitSource{Branch: "feature"}, gl("approved", 5, 5)); got != "" {
		t.Errorf("gitlab approval deployed the stack: got %q", got)
	}
}
