package env

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Config is the contents of poker.yaml, read from the main worktree.
type Config struct {
	Project   string              `yaml:"project"`
	Default   string              `yaml:"default"`
	Expose    map[string]int      `yaml:"expose"`
	Copy      []string            `yaml:"copy"`
	Databases map[string]DBConfig `yaml:"databases"`
}

type DBConfig struct {
	Service string `yaml:"service"`
	Name    string `yaml:"name"`
	Mode    string `yaml:"mode"`
	Port    int    `yaml:"port"`
}

func LoadConfig(root string) (*Config, error) {
	b, err := os.ReadFile(filepath.Join(root, "poker.yaml"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no poker.yaml in %s", root)
	} else if err != nil {
		return nil, err
	}
	c := &Config{}
	if err := yaml.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("poker.yaml: %w", err)
	}
	if c.Project == "" {
		c.Project = filepath.Base(root)
	}
	c.Project = Slug(c.Project)
	if c.Project == "" {
		return nil, errors.New("poker.yaml: set `project` to a name with letters or digits")
	}
	if c.Default == "" {
		c.Default = "web"
	}
	if _, ok := c.Expose[c.Default]; len(c.Expose) > 0 && !ok {
		return nil, fmt.Errorf("poker.yaml: default service %q is not listed under `expose`", c.Default)
	}
	for k, db := range c.Databases {
		if db.Service == "" {
			return nil, fmt.Errorf("poker.yaml: database %q needs a `service`", k)
		}
		// An omitted mode means isolation. Anything unrecognised is an error,
		// and never falls back to sharing main's data.
		if db.Mode == "" {
			db.Mode = modeFork
			c.Databases[k] = db
		}
		if db.Mode != modeShared && db.Mode != modeFork {
			return nil, fmt.Errorf("poker.yaml: database %q: mode %q is not supported (use shared or fork)", k, db.Mode)
		}
	}
	return c, nil
}

func (c *Config) SharedServices() map[string]bool {
	out := map[string]bool{}
	for _, db := range c.Databases {
		out[db.Service] = true
	}
	return out
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slug turns a branch or project name into a DNS label.
func Slug(s string) string {
	s = strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 50 {
		s = strings.TrimRight(s[:50], "-")
	}
	return s
}
