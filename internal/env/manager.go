// Package env creates and removes per-worktree Docker environments.
package env

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
)

type State struct {
	Project        string        `json:"project"`
	Name           string        `json:"name"` // "main" or the branch slug
	Root           string        `json:"root"` // the repo's main worktree
	Worktree       string        `json:"worktree"`
	Created        bool          `json:"created"` // poker created the worktree, so rm may remove it
	ComposeProject string        `json:"compose_project"`
	DBs            map[string]DB `json:"databases,omitempty"`
}

type Manager struct {
	home, port, proxyName string
	out                   io.Writer
}

func New(out io.Writer) (*Manager, error) {
	m := &Manager{home: os.Getenv("POKER_HOME"), port: os.Getenv("POKER_PORT"), proxyName: os.Getenv("POKER_PROXY_NAME"), out: out}
	if m.home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		m.home = filepath.Join(h, ".poker")
	}
	saved := m.path("port")
	if m.port == "" {
		if b, err := os.ReadFile(saved); err == nil {
			m.port = strings.TrimSpace(string(b))
		} else {
			m.port = "80"
		}
	} else {
		if err := os.MkdirAll(m.home, 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(saved, []byte(m.port), 0o644); err != nil {
			return nil, err
		}
	}
	if m.proxyName == "" {
		m.proxyName = "poker-proxy"
	}
	for _, d := range []string{"routes", "envs", "compose"} {
		if err := os.MkdirAll(m.path(d), 0o755); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func (m *Manager) path(parts ...string) string {
	return filepath.Join(append([]string{m.home}, parts...)...)
}

func (m *Manager) say(format string, a ...any) { fmt.Fprintf(m.out, "→ "+format+"\n", a...) }

func output(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(b)), nil
}

func run(dir, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	return cmd.Run()
}

// repo returns the main worktree and the worktree containing the cwd.
func repo() (root, current string, err error) {
	current, err = output("", "git", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", errors.New("not inside a git repository")
	}
	list, err := output("", "git", "worktree", "list", "--porcelain")
	if err != nil {
		return "", "", err
	}
	first, _, _ := strings.Cut(list, "\n")
	return strings.TrimPrefix(first, "worktree "), current, nil
}

func (m *Manager) statePath(project, name string) string {
	return m.path("envs", project+"--"+name+".json")
}

func (m *Manager) states(project string) ([]State, error) {
	files, err := filepath.Glob(m.path("envs", "*.json"))
	if err != nil {
		return nil, err
	}
	var out []State
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var s State
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if project == "" || s.Project == project {
			out = append(out, s)
		}
	}
	return out, nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// plan works out which environment a branch maps to, and refuses anything
// that would collide with an existing one.
func (m *Manager) plan(c *Config, root, worktree, name string) (State, error) {
	if name == "" {
		return State{}, errors.New("can't derive a hostname from this branch name")
	}
	if name == "shared" || (name == "main") != (worktree == root) {
		return State{}, fmt.Errorf("%q is reserved by poker; use a different branch name", name)
	}
	if _, clash := c.Expose[name]; clash && name != c.Default {
		return State{}, fmt.Errorf("branch %q would get the same hostname as main's %q service; use a different branch name", name, name)
	}
	s := State{Project: c.Project, Name: name, Root: root, Worktree: worktree, ComposeProject: "poker-" + c.Project + "--" + name}
	all, err := m.states(c.Project)
	if err != nil {
		return State{}, err
	}
	for _, o := range all {
		if o.Root != root {
			return State{}, fmt.Errorf("project name %q is already used by %s; set a different `project` in poker.yaml", c.Project, o.Root)
		}
		if o.Name == name && o.Worktree != worktree {
			return State{}, fmt.Errorf("environment %q already belongs to %s", name, o.Worktree)
		}
		if o.Worktree == worktree {
			if o.Name != name {
				return State{}, fmt.Errorf("this worktree is already running as %q; `poker rm %s` first", o.Name, o.Name)
			}
			s.Created, s.DBs = o.Created, o.DBs
		}
	}
	return s, nil
}

func (m *Manager) Up() error {
	root, wt, err := repo()
	if err != nil {
		return err
	}
	c, err := LoadConfig(root)
	if err != nil {
		return err
	}
	name := "main"
	if wt != root {
		branch, err := output(wt, "git", "branch", "--show-current")
		if err != nil {
			return err
		}
		name = Slug(branch)
		// Keep the existing name if this worktree has switched branches.
		all, err := m.states(c.Project)
		if err != nil {
			return err
		}
		for _, o := range all {
			if o.Worktree == wt {
				name = o.Name
			}
		}
	}
	s, err := m.plan(c, root, wt, name)
	if err != nil {
		return err
	}
	if s.DBs == nil {
		if s.DBs, err = planDBs(c, s, nil); err != nil {
			return err
		}
	}
	return m.start(c, s)
}

func (m *Manager) Add(branch string, dbModes map[string]string) error {
	root, _, err := repo()
	if err != nil {
		return err
	}
	c, err := LoadConfig(root)
	if err != nil {
		return err
	}
	for _, f := range c.Copy {
		if !filepath.IsLocal(f) {
			return fmt.Errorf("poker.yaml: copy path %q must be inside the repo", f)
		}
	}
	name := Slug(branch)
	wt := filepath.Join(filepath.Dir(root), filepath.Base(root)+"-"+name)
	s, err := m.plan(c, root, wt, name)
	if err != nil {
		return err
	}
	s.Created = true
	if s.DBs != nil && len(dbModes) > 0 {
		return fmt.Errorf("environment %q already exists; `poker rm %s` first to change its database modes", name, name)
	}
	if s.DBs == nil {
		if s.DBs, err = planDBs(c, s, dbModes); err != nil {
			return err
		}
	}
	args := []string{"worktree", "add", wt, branch}
	if _, err := output(root, "git", "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err != nil {
		args = []string{"worktree", "add", "-b", branch, wt}
	}
	m.say("creating worktree %s", wt)
	if _, err := output(root, "git", args...); err != nil {
		return err
	}
	if err := writeJSON(m.statePath(s.Project, s.Name), s); err != nil {
		return err
	}
	for _, f := range c.Copy {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			return fmt.Errorf("copying %s: %w", f, err)
		}
		dst := filepath.Join(wt, f)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o600); err != nil {
			return err
		}
	}
	if err := m.start(c, s); err != nil {
		return fmt.Errorf("%w\n\nthe worktree was created. Fix the problem and run `poker up` in %s, or undo with `poker rm %s`", err, wt, name)
	}
	return nil
}

func composeConfig(dir string) (obj, error) {
	raw, err := output(dir, "docker", "compose", "config", "--format", "json")
	if err != nil {
		return nil, err
	}
	var cfg obj
	return cfg, json.Unmarshal([]byte(raw), &cfg)
}

func (m *Manager) connect(network, container string, aliases ...string) error {
	args := []string{"network", "connect"}
	for _, a := range aliases {
		args = append(args, "--alias", a)
	}
	_, err := output("", "docker", append(args, network, container)...)
	if err != nil && strings.Contains(err.Error(), "already exists in network") {
		return nil
	}
	return err
}

func (m *Manager) start(c *Config, s State) error {
	if err := writeJSON(m.statePath(s.Project, s.Name), s); err != nil {
		return err
	}
	if err := m.ensureProxy(); err != nil {
		return err
	}
	network := s.ComposeProject
	if _, err := output("", "docker", "network", "inspect", network); err != nil {
		if _, err := output("", "docker", "network", "create", "--label", "dev.poker=env", network); err != nil {
			return err
		}
	}
	if err := m.connect(network, m.proxyName); err != nil {
		return err
	}
	proxied, err := proxiedServices(s.DBs)
	if err != nil {
		return err
	}
	if shared := c.SharedServices(); len(shared) > 0 {
		project := sharedProject(c.Project)
		cfg, err := composeConfig(s.Root)
		if err != nil {
			return err
		}
		if err := sharedCompose(cfg, c, project); err != nil {
			return err
		}
		file := m.path("compose", project+".json")
		if err := writeJSON(file, cfg); err != nil {
			return err
		}
		m.say("starting shared services")
		if err := run(s.Root, "docker", "compose", "-p", project, "-f", file, "--project-directory", s.Root, "up", "-d", "--build", "--wait"); err != nil {
			return fmt.Errorf("starting shared services: %w", err)
		}
		for _, d := range s.DBs {
			if d.Mode == modeFork {
				if err := m.ensureFork(s, d); err != nil {
					return err
				}
			}
		}
		for svc, dbs := range proxied {
			if err := m.ensureDBProxy(s, svc, dbs); err != nil {
				return err
			}
		}
		for svc := range shared {
			if _, ok := proxied[svc]; ok {
				continue // reached through its proxy instead
			}
			ids, err := output("", "docker", "ps", "-q", "--filter", "label=com.docker.compose.project="+project, "--filter", "label=com.docker.compose.service="+svc)
			if err != nil {
				return err
			}
			for _, id := range strings.Fields(ids) {
				if err := m.connect(network, id, svc); err != nil {
					return err
				}
			}
		}
	}
	alias := func(svc string) string {
		return svc + "." + s.Project + "--" + s.Name + ".poker.internal"
	}
	cfg, err := composeConfig(s.Worktree)
	if err != nil {
		return err
	}
	if err := envCompose(cfg, c, s.ComposeProject, network, alias); err != nil {
		return err
	}
	file := m.path("compose", s.ComposeProject+".json")
	if err := writeJSON(file, cfg); err != nil {
		return err
	}
	if services, _ := cfg["services"].(obj); len(services) > 0 {
		m.say("starting %s", s.Name)
		if err := run(s.Worktree, "docker", "compose", "-p", s.ComposeProject, "-f", file, "--project-directory", s.Worktree, "up", "-d", "--build", "--remove-orphans"); err != nil {
			return fmt.Errorf("starting services: %w", err)
		}
	}
	routes := map[string]string{}
	for svc, port := range c.Expose {
		routes[host(c, s, svc)] = fmt.Sprintf("%s:%d", alias(svc), port)
	}
	if err := writeJSON(m.path("routes", s.ComposeProject+".json"), routes); err != nil {
		return err
	}
	hosts := make([]string, 0, len(routes))
	for h := range routes {
		hosts = append(hosts, h)
	}
	sort.Strings(hosts)
	for _, h := range hosts {
		fmt.Fprintf(m.out, "  %s\n", m.url(h))
	}
	return nil
}

func host(c *Config, s State, svc string) string {
	h := s.Project + ".poker.localhost"
	if s.Name != "main" {
		h = s.Name + "." + h
	}
	if svc != c.Default {
		h = svc + "." + h
	}
	return h
}

func (m *Manager) url(host string) string {
	if m.port == "80" {
		return "http://" + host
	}
	return "http://" + host + ":" + m.port
}

func (m *Manager) List() error {
	project := ""
	var c *Config
	if root, _, err := repo(); err == nil {
		if c, err = LoadConfig(root); err != nil {
			return err
		}
		project = c.Project
	}
	all, err := m.states(project)
	if err != nil {
		return err
	}
	w := tabwriter.NewWriter(m.out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "PROJECT\tNAME\tSTATUS\tDATABASES\tURL\tWORKTREE")
	for _, s := range all {
		ids, err := output("", "docker", "ps", "-q", "--filter", "label=com.docker.compose.project="+s.ComposeProject)
		if err != nil {
			return err
		}
		status := "stopped"
		if ids != "" {
			status = "running"
		}
		h := s.Project + ".poker.localhost"
		if s.Name != "main" {
			h = s.Name + "." + h
		}
		var dbs []string
		for k, d := range s.DBs {
			dbs = append(dbs, k+"="+d.Mode)
		}
		sort.Strings(dbs)
		if len(dbs) == 0 {
			dbs = []string{"-"}
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", s.Project, s.Name, status, strings.Join(dbs, ","), m.url(h), s.Worktree)
	}
	return w.Flush()
}

func (m *Manager) Remove(arg string, force bool) error {
	root, _, err := repo()
	if err != nil {
		return err
	}
	c, err := LoadConfig(root)
	if err != nil {
		return err
	}
	name := Slug(arg)
	all, err := m.states(c.Project)
	if err != nil {
		return err
	}
	var s *State
	for i := range all {
		if all[i].Name == name && all[i].Root == root {
			s = &all[i]
		}
	}
	if s == nil {
		return fmt.Errorf("no environment %q in %s (see `poker ls`)", name, c.Project)
	}
	removeTree := s.Created && s.Worktree != s.Root
	if _, err := os.Stat(s.Worktree); errors.Is(err, os.ErrNotExist) {
		removeTree = false
	}
	// Check before touching anything, so a refusal leaves the environment intact.
	if removeTree && !force {
		dirty, err := output(s.Worktree, "git", "status", "--porcelain")
		if err != nil {
			return err
		}
		if dirty != "" {
			return fmt.Errorf("%s has uncommitted changes:\n%s\ncommit or stash them, or use --force to discard them", s.Worktree, dirty)
		}
	}
	p := s.ComposeProject
	file := m.path("compose", p+".json")
	if _, err := os.Stat(file); err == nil {
		m.say("removing containers and volumes for %s", name)
		args := []string{"compose", "-p", p, "-f", file}
		if removeTree {
			args = append(args, "--project-directory", s.Worktree)
		}
		if err := run("", "docker", append(args, "down", "-v", "--remove-orphans")...); err != nil {
			return fmt.Errorf("removing containers: %w", err)
		}
	}
	if err := m.removeDBProxies(*s); err != nil {
		return err
	}
	// Before the worktree and state go, so a failure here can be retried.
	for _, d := range s.DBs {
		if d.Mode == modeFork {
			if err := m.dropFork(*s, d); err != nil {
				return err
			}
		}
	}
	if attached, err := output("", "docker", "network", "inspect", "-f", "{{range $id, $c := .Containers}}{{$id}} {{end}}", p); err == nil {
		for _, id := range strings.Fields(attached) {
			if _, err := output("", "docker", "network", "disconnect", "-f", p, id); err != nil {
				return err
			}
		}
		if _, err := output("", "docker", "network", "rm", p); err != nil {
			return err
		}
	}
	for _, f := range []string{m.path("routes", p+".json"), file} {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if removeTree {
		m.say("removing worktree %s", s.Worktree)
		args := []string{"worktree", "remove", s.Worktree}
		if force {
			args = append(args, "--force")
		}
		if _, err := output(root, "git", args...); err != nil {
			return err
		}
	}
	return os.Remove(m.statePath(s.Project, s.Name))
}
