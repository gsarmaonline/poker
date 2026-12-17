package env

import (
	"strings"
	"testing"
)

func TestPlanDBs(t *testing.T) {
	c := &Config{Databases: map[string]DBConfig{
		"app":       {Service: "postgres", Name: "myapp", Mode: "fork"},
		"analytics": {Service: "postgres", Name: "analytics", Mode: "shared"},
		"cache":     {Service: "redis", Mode: "shared"},
	}}
	dbs, err := planDBs(c, State{Name: "feature"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dbs["app"].Fork == "" || dbs["analytics"].Fork != "" {
		t.Fatalf("got %+v", dbs)
	}
	p, err := proxiedServices(dbs)
	if err != nil || len(p) != 1 || len(p["postgres"]) != 2 {
		t.Fatalf("proxied = %+v, %v", p, err)
	}

	main, err := planDBs(c, State{Name: "main"}, nil)
	if err != nil || main["app"].Mode != modeShared || main["app"].Fork != "" {
		t.Fatalf("main must never fork: %+v, %v", main, err)
	}
	over, err := planDBs(c, State{Name: "feature"}, map[string]string{"app": "shared"})
	if err != nil || over["app"].Mode != modeShared {
		t.Fatalf("override: %+v, %v", over, err)
	}
	for _, bad := range []map[string]string{{"nope": "shared"}, {"app": "typo"}, {"cache": "fork"}} {
		if _, err := planDBs(c, State{Name: "feature"}, bad); err == nil {
			t.Errorf("overrides %v should be rejected", bad)
		}
	}
}

func TestForkName(t *testing.T) {
	long := strings.Repeat("x", 80)
	if n := forkName(long, long); len(n) > 63 {
		t.Errorf("%d bytes", len(n))
	}
	if forkName(long, "a") == forkName(long, "b") {
		t.Error("truncated names collide across environments")
	}
}
