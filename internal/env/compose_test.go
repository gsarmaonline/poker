package env

import (
	"encoding/json"
	"testing"
)

const resolved = `{
  "name": "myapp",
  "networks": {"back": {"name": "myapp_back"}},
  "services": {
    "web": {"container_name": "fixed", "ports": [{"target": 3000}], "networks": {"back": null},
            "depends_on": {"db": {}, "worker": {}}},
    "worker": {"image": "x"},
    "db": {"image": "postgres", "ports": [{"target": 5432}], "depends_on": {"worker": {}}}
  },
  "volumes": {"data": {"name": "myapp_data"}, "ext": {"name": "outside", "external": true}}
}`

func load(t *testing.T) (obj, *Config) {
	t.Helper()
	var o obj
	if err := json.Unmarshal([]byte(resolved), &o); err != nil {
		t.Fatal(err)
	}
	return o, &Config{Default: "web", Expose: map[string]int{"web": 3000},
		Databases: map[string]DBConfig{"app": {Service: "db", Mode: "shared"}}}
}

func TestEnvCompose(t *testing.T) {
	o, c := load(t)
	if err := envCompose(o, c, "p", "n", func(s string) string { return "alias-" + s }); err != nil {
		t.Fatal(err)
	}
	s := o["services"].(obj)
	if _, ok := s["db"]; ok {
		t.Error("shared service left in environment")
	}
	web := s["web"].(obj)
	for _, k := range []string{"container_name", "ports"} {
		if _, ok := web[k]; ok {
			t.Errorf("%s not removed", k)
		}
	}
	deps := web["depends_on"].(obj)
	if _, ok := deps["db"]; ok || len(deps) != 1 {
		t.Errorf("depends_on = %v", deps)
	}
	if _, ok := web["networks"].(obj)["back"]; ok {
		t.Error("service still on the original network")
	}
}

func TestVolumesAreNotPinned(t *testing.T) {
	o, c := load(t)
	if err := envCompose(o, c, "p", "n", func(s string) string { return s }); err != nil {
		t.Fatal(err)
	}
	v := o["volumes"].(obj)
	if _, ok := v["data"].(obj)["name"]; ok {
		t.Error("volume name still pinned: environments would share it")
	}
	if v["ext"].(obj)["name"] != "outside" {
		t.Error("external volume name must be kept")
	}
}

func TestSharedCompose(t *testing.T) {
	o, c := load(t)
	if err := sharedCompose(o, c, "p"); err != nil {
		t.Fatal(err)
	}
	s := o["services"].(obj)
	if len(s) != 1 || s["db"] == nil {
		t.Fatalf("services = %v", s)
	}
	if _, ok := s["db"].(obj)["ports"]; !ok {
		t.Error("shared service should keep its published ports")
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{"feature/Auth": "feature-auth", "fix_42!": "fix-42", "../..": ""} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}
