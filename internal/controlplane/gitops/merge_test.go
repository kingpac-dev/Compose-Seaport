package gitops

import (
	"reflect"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestV22MergeComposeFilesFollowsComposeRules(t *testing.T) {
	parse := func(s string) map[string]any {
		var m map[string]any
		if err := yaml.Unmarshal([]byte(s), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	got := mergeComposeFiles(parse(`
services:
  web:
    image: nginx:1
    command: ["a", "b"]
    ports: ["80:80"]
    environment: ["A=1", "B=2"]
    volumes: ["data:/data", "./x:/x"]
    depends_on: [db]
  db: {image: postgres}
`), parse(`
services:
  web:
    image: nginx:2
    command: ["c"]
    ports: ["80:80", "443:443"]
    environment: {B: "3"}
    volumes: ["${DIR:-./y}:/x:ro"]
    depends_on: {cache: {condition: service_healthy}}
  cache: {image: redis}
`))
	want := parse(`
services:
  web:
    image: nginx:2
    command: ["c"]
    ports: ["80:80", "443:443"]
    environment: {A: "1", B: "3"}
    volumes: ["data:/data", "${DIR:-./y}:/x:ro"]
    depends_on: {db: {condition: service_started}, cache: {condition: service_healthy}}
  db: {image: postgres}
  cache: {image: redis}
`)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}

func TestV22DotEnvMultilineAndRebase(t *testing.T) {
	pem := "KEY=\"-----BEGIN\nabc=\n-----END\"\n"
	if got := MergeDotEnv("A=1\n", pem); got != "A=1\n"+pem {
		t.Fatalf("multi-line value broken: %q", got)
	}
	// A follows the repo, B was edited in Seaport, C was removed from the repo, D exists only in Seaport.
	got := RebaseDotEnv("A=1\nB=1\nC=1\n", "A=2\nB=2\n", "A=1\nB=ui\nC=1\nD=ui\n")
	if got != "A=2\nB=ui\nD=ui\n" {
		t.Fatalf("unexpected rebase: %q", got)
	}
}
