package templates_test

import (
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/templates"
)

func TestDualFormatTemplateParsing(t *testing.T) {
	// 1. Dokploy template.toml
	item, err := templates.ParseDokployBlueprint(
		"app1",
		"Ghost",
		"Publishing platform",
		"CMS",
		"[variables]\nSECRET_KEY = \"${password:32}\"\n[[config.domains]]\nserviceName = \"ghost\"\nport = 2368\n",
		"services:\n  ghost:\n    image: ghost:5\n    environment:\n      URL: https://${domain}\n      KEY: ${SECRET_KEY}\n",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(item.Variables) < 2 || len(item.Variables[0].Default) != 32 {
		t.Fatalf("expected generated 32-char password variable, got %+v", item.Variables)
	}

	// 2. Portainer v3 JSON
	rawPortainer := []byte(`{
		"version": "3",
		"templates": [{
			"id": 1,
			"type": 1,
			"title": "Nginx",
			"description": "Web Server",
			"categories": ["Web"],
			"image": "nginx:1.27-alpine",
			"env": [{"name": "PORT", "label": "Port", "default": "80"}]
		}]
	}`)
	items, err := templates.ParsePortainerV3Catalog(rawPortainer)
	if err != nil || len(items) != 1 || items[0].Format != "portainer_v3" {
		t.Fatalf("unexpected Portainer v3 parse result: %+v (err=%v)", items, err)
	}
	if len(templates.BuiltinCatalog()) < 5 {
		t.Fatalf("expected starter catalog with >= 5 templates")
	}
}
