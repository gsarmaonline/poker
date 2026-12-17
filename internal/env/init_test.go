package env

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateConfig(t *testing.T) {
	var cfg obj
	if err := json.Unmarshal([]byte(`{"services": {
	  "api":    {"expose": ["8080"]},
	  "web":    {"ports": [{"target": 3000, "protocol": "tcp"}]},
	  "worker": {"image": "busybox"},
	  "db":     {"image": "ghcr.io:443/x/postgres:17", "environment": {"POSTGRES_DB": "shop"}},
	  "cache":  {"image": "redis:7"}
	}}`), &cfg); err != nil {
		t.Fatal(err)
	}
	out, _ := generateConfig(cfg, "myapp", []string{".env"})
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "poker.yaml"), []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(dir)
	if err != nil {
		t.Fatalf("generated config doesn't load: %v\n%s", err, out)
	}
	if c.Project != "myapp" || c.Default != "web" || len(c.Expose) != 2 || c.Expose["web"] != 3000 || c.Expose["api"] != 8080 {
		t.Errorf("got %+v\n%s", c, out)
	}
	if c.Databases["db"] != (DBConfig{Service: "db", Name: "shop", Mode: "fork"}) || c.Databases["cache"].Mode != "shared" || len(c.Databases) != 2 {
		t.Errorf("databases = %+v", c.Databases)
	}
}

func TestGenerateConfigGuesses(t *testing.T) {
	for name, tt := range map[string]struct{ json, want string }{
		"user as db name": {`{"services":{"db":{"image":"postgres","environment":{"POSTGRES_USER":"dev"}}}}`, "name: dev"},
		"no db name":      {`{"services":{"db":{"image":"postgres"}}}`, "assumed your database"},
		"no ports":        {`{"services":{"job":{"image":"busybox"}}}`, "nothing will get a URL"},
		"default not web": {`{"services":{"site":{"expose":["80"]}}}`, "default: site"},
	} {
		var cfg obj
		if err := json.Unmarshal([]byte(tt.json), &cfg); err != nil {
			t.Fatal(err)
		}
		out, notes := generateConfig(cfg, "p", nil)
		if all := out + strings.Join(notes, "\n"); !strings.Contains(all, tt.want) {
			t.Errorf("%s: want %q in:\n%s", name, tt.want, all)
		}
	}
}
