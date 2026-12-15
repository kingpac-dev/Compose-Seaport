package templates

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

var genPattern = regexp.MustCompile(`\$\{(password|base64|jwt|hex):?(\d*)\}`)

// ParseDokployBlueprint parses a Dokploy template.toml + docker-compose.yml into a TemplateItem.
func ParseDokployBlueprint(id, name, description, category, tomlContent, composeYAML string) (*types.TemplateItem, error) {
	var parsed struct {
		Variables map[string]string `toml:"variables"`
		Config    struct {
			Domains []struct {
				ServiceName string `toml:"serviceName"`
				Port        int    `toml:"port"`
			} `toml:"domains"`
		} `toml:"config"`
	}
	if _, err := toml.Decode(tomlContent, &parsed); err != nil {
		return nil, fmt.Errorf("parse template.toml: %w", err)
	}

	var vars []types.TemplateVariable
	for k, val := range parsed.Variables {
		v := types.TemplateVariable{
			Name:    k,
			Label:   k,
			Default: val,
		}
		if m := genPattern.FindStringSubmatch(val); len(m) > 0 {
			v.Generator = m[1]
			if m[2] != "" {
				v.Generator += ":" + m[2]
			}
			v.Default = evalGenerator(m[1], m[2])
		} else if strings.Contains(val, "${domain}") {
			v.Generator = "domain"
		}
		vars = append(vars, v)
	}
	if len(parsed.Config.Domains) > 0 {
		vars = append(vars, types.TemplateVariable{
			Name:      "DOMAIN",
			Label:     "Primary Domain",
			Default:   "app.localhost",
			Generator: "domain",
			Required:  true,
		})
	}
	return &types.TemplateItem{
		ID:          id,
		Format:      "dokploy_toml",
		Name:        name,
		Description: description,
		Category:    category,
		ComposeYAML: composeYAML,
		Variables:   vars,
	}, nil
}

// ParsePortainerV3Catalog parses a Portainer App Templates v3 JSON document.
func ParsePortainerV3Catalog(rawJSON []byte) ([]types.TemplateItem, error) {
	var doc struct {
		Version   string `json:"version"`
		Templates []struct {
			ID          int      `json:"id"`
			Type        int      `json:"type"`
			Title       string   `json:"title"`
			Description string   `json:"description"`
			Categories  []string `json:"categories"`
			Logo        string   `json:"logo"`
			Image       string   `json:"image"`
			Ports       []string `json:"ports"`
			Env         []struct {
				Name        string `json:"name"`
				Label       string `json:"label"`
				Default     string `json:"default"`
				Description string `json:"description"`
			} `json:"env"`
		} `json:"templates"`
	}
	if err := json.Unmarshal(rawJSON, &doc); err != nil {
		return nil, fmt.Errorf("parse portainer v3 json: %w", err)
	}
	out := []types.TemplateItem{}
	for idx, t := range doc.Templates {
		cat := "General"
		if len(t.Categories) > 0 {
			cat = t.Categories[0]
		}
		var vars []types.TemplateVariable
		var envLines []string
		for _, e := range t.Env {
			vars = append(vars, types.TemplateVariable{
				Name:        e.Name,
				Label:       e.Label,
				Default:     e.Default,
				Description: e.Description,
			})
			envLines = append(envLines, fmt.Sprintf("      %s: \"${%s:-%s}\"", e.Name, e.Name, e.Default))
		}
		img := t.Image
		if img == "" {
			img = "nginx:alpine"
		}
		compose := fmt.Sprintf("services:\n  app:\n    image: %s\n    restart: unless-stopped\n", img)
		if len(envLines) > 0 {
			compose += "    environment:\n" + strings.Join(envLines, "\n") + "\n"
		}
		out = append(out, types.TemplateItem{
			ID:          fmt.Sprintf("portainer-v3-%d-%d", t.ID, idx),
			Format:      "portainer_v3",
			Name:        t.Title,
			Description: t.Description,
			Category:    cat,
			Logo:        t.Logo,
			ComposeYAML: compose,
			Variables:   vars,
		})
	}
	return out, nil
}

// RenderTemplate substitutes template variables into Compose YAML and generates a .env file.
func RenderTemplate(tpl types.TemplateItem, values map[string]string) (composeYAML, dotEnv string) {
	merged := map[string]string{}
	for _, v := range tpl.Variables {
		val := v.Default
		if custom, ok := values[v.Name]; ok && custom != "" {
			val = custom
		}
		merged[v.Name] = val
	}
	for k, v := range values {
		merged[k] = v
	}

	composeYAML = tpl.ComposeYAML
	var envLines []string
	for k, v := range merged {
		cleanVal := strings.Map(func(r rune) rune {
			if r == '\r' || r == '\n' || r == 0 {
				return -1
			}
			return r
		}, v)
		composeYAML = strings.ReplaceAll(composeYAML, "${"+k+"}", cleanVal)
		envLines = append(envLines, fmt.Sprintf("%s=%s", k, cleanVal))
	}
	if dom, ok := merged["DOMAIN"]; ok {
		cleanDom := strings.Map(func(r rune) rune {
			if r == '\r' || r == '\n' || r == 0 {
				return -1
			}
			return r
		}, dom)
		composeYAML = strings.ReplaceAll(composeYAML, "${domain}", cleanDom)
	}
	return composeYAML, strings.Join(envLines, "\n") + "\n"
}

func evalGenerator(kind, lengthStr string) string {
	n := 32
	if lengthStr != "" {
		if parsed, err := strconv.Atoi(lengthStr); err == nil && parsed > 0 && parsed <= 128 {
			n = parsed
		}
	}
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	switch kind {
	case "base64":
		return base64.RawURLEncoding.EncodeToString(buf)[:n]
	case "hex":
		return hex.EncodeToString(buf)[:n]
	default:
		const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
		out := make([]byte, n)
		for i, b := range buf {
			out[i] = alphabet[int(b)%len(alphabet)]
		}
		return string(out)
	}
}

// BuiltinCatalog returns curated production-ready one-click templates across both formats.
func BuiltinCatalog() []types.TemplateItem {
	pg, _ := ParseDokployBlueprint(
		"postgres-16",
		"PostgreSQL 16",
		"Production PostgreSQL 16 relational database with persistent volume and healthcheck.",
		"Database",
		"[variables]\nPOSTGRES_PASSWORD = \"${password:32}\"\nPOSTGRES_USER = \"seaport\"\nPOSTGRES_DB = \"app\"\n",
		"services:\n  postgres:\n    image: postgres:16-alpine\n    restart: unless-stopped\n    environment:\n      POSTGRES_USER: ${POSTGRES_USER}\n      POSTGRES_PASSWORD: ${POSTGRES_PASSWORD}\n      POSTGRES_DB: ${POSTGRES_DB}\n    volumes:\n      - pg_data:/var/lib/postgresql/data\n    healthcheck:\n      test: [\"CMD-SHELL\", \"pg_isready -U ${POSTGRES_USER}\"]\n      interval: 10s\n      timeout: 5s\n      retries: 5\nvolumes:\n  pg_data:\n",
	)
	redis, _ := ParseDokployBlueprint(
		"redis-7",
		"Redis 7 Cache",
		"High-speed in-memory cache with password authentication.",
		"Database",
		"[variables]\nREDIS_PASSWORD = \"${password:24}\"\n",
		"services:\n  redis:\n    image: redis:7-alpine\n    restart: unless-stopped\n    command: [\"redis-server\", \"--requirepass\", \"${REDIS_PASSWORD}\"]\n    volumes:\n      - redis_data:/data\nvolumes:\n  redis_data:\n",
	)
	uptime, _ := ParseDokployBlueprint(
		"uptime-kuma",
		"Uptime Kuma",
		"Self-hosted monitoring dashboard for services, HTTP/S, and TCP endpoints.",
		"Monitoring",
		"[variables]\nPORT = \"3001\"\n",
		"services:\n  uptime-kuma:\n    image: louislam/uptime-kuma:1\n    restart: unless-stopped\n    volumes:\n      - kuma_data:/app/data\n    healthcheck:\n      test: [\"CMD\", \"node\", \"extra/healthcheck.js\"]\n      interval: 30s\nvolumes:\n  kuma_data:\n",
	)
	minio, _ := ParseDokployBlueprint(
		"minio-s3",
		"MinIO S3 Storage",
		"S3-compatible object storage ready for Restic/Rclone backup targets.",
		"Storage",
		"[variables]\nMINIO_ROOT_USER = \"minioadmin\"\nMINIO_ROOT_PASSWORD = \"${password:32}\"\n",
		"services:\n  minio:\n    image: minio/minio:latest\n    command: server /data --console-address \":9001\"\n    restart: unless-stopped\n    environment:\n      MINIO_ROOT_USER: ${MINIO_ROOT_USER}\n      MINIO_ROOT_PASSWORD: ${MINIO_ROOT_PASSWORD}\n    volumes:\n      - minio_data:/data\nvolumes:\n  minio_data:\n",
	)
	gitea, _ := ParseDokployBlueprint(
		"gitea",
		"Gitea Git Server",
		"Lightweight self-hosted Git service with Webhook support.",
		"Developer Tools",
		"[variables]\nGITEA_SECRET_KEY = \"${hex:32}\"\n",
		"services:\n  gitea:\n    image: gitea/gitea:1.22\n    restart: unless-stopped\n    environment:\n      GITEA__security__SECRET_KEY: ${GITEA_SECRET_KEY}\n    volumes:\n      - gitea_data:/data\nvolumes:\n  gitea_data:\n",
	)

	out := []types.TemplateItem{}
	for _, t := range []*types.TemplateItem{pg, redis, uptime, minio, gitea} {
		if t != nil {
			out = append(out, *t)
		}
	}
	return out
}
