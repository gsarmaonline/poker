package env

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/gsarmaonline/poker/internal/pgproxy"
)

const (
	modeShared = "shared"
	modeFork   = "fork"
)

// DB is how one environment uses one database. It is recorded in the
// environment's state when the environment is created, and that record (not
// poker.yaml) decides what `rm` may drop.
type DB struct {
	Service string `json:"service"`
	Name    string `json:"name,omitempty"`
	Port    int    `json:"port,omitempty"`
	Mode    string `json:"mode"`
	Fork    string `json:"fork,omitempty"`
}

func planDBs(c *Config, s State, overrides map[string]string) (map[string]DB, error) {
	for k := range overrides {
		if _, ok := c.Databases[k]; !ok {
			return nil, fmt.Errorf("--db %s: no database called %q in poker.yaml", k, k)
		}
	}
	out := map[string]DB{}
	seen := map[string]string{}
	for k, d := range c.Databases {
		mode := d.Mode
		if o, ok := overrides[k]; ok {
			mode = o
		}
		if mode != modeShared && mode != modeFork {
			return nil, fmt.Errorf("database %q: mode %q is not supported (use shared or fork)", k, mode)
		}
		if s.Name == "main" {
			mode = modeShared // main owns the original databases
		}
		db := DB{Service: d.Service, Name: d.Name, Port: d.Port, Mode: mode}
		if db.Port == 0 {
			db.Port = 5432
		}
		if mode == modeFork {
			if d.Name == "" {
				return nil, fmt.Errorf("database %q: `name` is required for mode fork (for an engine other than Postgres, set mode: shared)", k)
			}
			id := d.Service + "/" + d.Name
			if other, dup := seen[id]; dup {
				return nil, fmt.Errorf("databases %q and %q both fork %s", other, k, id)
			}
			seen[id] = k
			db.Fork = forkName(d.Name, s.Name)
		}
		out[k] = db
	}
	return out, nil
}

// forkName is readable, unique per (database, environment), and within
// Postgres's 63-byte identifier limit.
func forkName(db, env string) string {
	sum := sha256.Sum256([]byte(db + "\x00" + env))
	readable := db + "_" + strings.ReplaceAll(env, "-", "_")
	if len(readable) > 48 {
		readable = readable[:48]
	}
	return fmt.Sprintf("%s_poker_%x", readable, sum[:4])
}

// proxiedServices returns the services that need a rewriting proxy, with the
// databases reachable through each. A service with no forks is absent.
func proxiedServices(dbs map[string]DB) (map[string][]DB, error) {
	out := map[string][]DB{}
	for _, d := range dbs {
		if d.Mode == modeFork {
			out[d.Service] = nil
		}
	}
	for k, d := range dbs {
		if _, ok := out[d.Service]; !ok {
			continue
		}
		if d.Name == "" {
			return nil, fmt.Errorf("database %q: `name` is required, because another database on service %q is forked", k, d.Service)
		}
		out[d.Service] = append(out[d.Service], d)
	}
	for svc, list := range out {
		sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
		for _, d := range list {
			if d.Port != list[0].Port {
				return nil, fmt.Errorf("databases on service %q must use the same port", svc)
			}
		}
	}
	return out, nil
}

func quoteIdent(s string) string   { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func quoteLiteral(s string) string { return `'` + strings.ReplaceAll(s, `'`, `''`) + `'` }

func (s State) marker(status string) string {
	return fmt.Sprintf("poker:%s:%s:%s:%s", status, s.Project, s.Name, s.Root)
}

func sharedProject(project string) string { return "poker-" + project + "--shared" }

func (m *Manager) serviceContainer(project, svc string) (string, error) {
	id, err := output("", "docker", "ps", "-q", "--filter", "label=com.docker.compose.project="+sharedProject(project), "--filter", "label=com.docker.compose.service="+svc)
	if err != nil {
		return "", err
	}
	ids := strings.Fields(id)
	if len(ids) != 1 {
		return "", fmt.Errorf("expected one running container for shared service %q, found %d", svc, len(ids))
	}
	return output("", "docker", "inspect", "-f", `{{slice .Name 1}}`, ids[0])
}

func psql(container, sql string) (string, error) {
	return output("", "docker", "exec", container, "sh", "-c",
		`exec psql -XtA -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d template1 -c "$1"`, "sh", sql)
}

// databaseComment reports whether a database exists, and its comment.
func databaseComment(container, name string) (exists bool, comment string, err error) {
	out, err := psql(container, "select 'x' || coalesce(shobj_description(oid, 'pg_database'), '') from pg_database where datname = "+quoteLiteral(name))
	if err != nil || out == "" {
		return false, "", err
	}
	return true, strings.TrimPrefix(out, "x"), nil
}

func (m *Manager) ensureFork(s State, d DB) error {
	c, err := m.serviceContainer(s.Project, d.Service)
	if err != nil {
		return err
	}
	exists, comment, err := databaseComment(c, d.Fork)
	if err != nil {
		return err
	}
	switch {
	case exists && comment == s.marker("ready"):
		return nil
	case exists && comment == s.marker("copying"):
		// A previous run died mid-copy.
		if _, err := psql(c, "drop database "+quoteIdent(d.Fork)+" with (force)"); err != nil {
			return err
		}
	case exists:
		return fmt.Errorf("database %q already exists on %s and was not created by poker for this environment; refusing to touch it", d.Fork, d.Service)
	}
	if ok, _, err := databaseComment(c, d.Name); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("can't fork %q: no such database on service %q. Create it from main first", d.Name, d.Service)
	}
	m.say("forking database %s → %s", d.Name, d.Fork)
	owner, err := psql(c, "select pg_get_userbyid(datdba) from pg_database where datname = "+quoteLiteral(d.Name))
	if err != nil {
		return err
	}
	if _, err := psql(c, "create database "+quoteIdent(d.Fork)+" template template0 owner "+quoteIdent(owner)); err != nil {
		return err
	}
	if _, err := psql(c, "comment on database "+quoteIdent(d.Fork)+" is "+quoteLiteral(s.marker("copying"))); err != nil {
		return err
	}
	// Dump to a file first: in a pipe, a pg_dump failure would be masked.
	_, err = output("", "docker", "exec", c, "sh", "-c", `set -e
f=$(mktemp)
trap 'rm -f "$f"' EXIT
u="${POSTGRES_USER:-postgres}"
pg_dump -U "$u" -Fc -f "$f" -d "$1"
pg_restore -U "$u" --exit-on-error -d "$2" "$f"`, "sh", conninfo(d.Name), conninfo(d.Fork))
	if err != nil {
		if _, dropErr := psql(c, "drop database "+quoteIdent(d.Fork)+" with (force)"); dropErr != nil {
			return fmt.Errorf("%w (and cleaning up failed: %v)", err, dropErr)
		}
		return fmt.Errorf("copying %s: %w", d.Name, err)
	}
	_, err = psql(c, "comment on database "+quoteIdent(d.Fork)+" is "+quoteLiteral(s.marker("ready")))
	return err
}

// conninfo makes sure a database name is never parsed as a connection string.
func conninfo(db string) string {
	return "dbname='" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(db) + "'"
}

func (m *Manager) dropFork(s State, d DB) error {
	c, err := m.serviceContainer(s.Project, d.Service)
	if err != nil {
		return fmt.Errorf("can't drop database %s: %w (start it with `poker up` and retry)", d.Fork, err)
	}
	exists, comment, err := databaseComment(c, d.Fork)
	if err != nil || !exists {
		return err
	}
	if comment != s.marker("ready") && comment != s.marker("copying") {
		m.say("leaving database %s in place: it isn't marked as created by poker for this environment", d.Fork)
		return nil
	}
	m.say("dropping database %s", d.Fork)
	_, err = psql(c, "drop database "+quoteIdent(d.Fork)+" with (force)")
	return err
}

const pgProxyMain = `package main

import (
	"log"
	"net"
	"os"

	"proxy/pgproxy"
)

func main() {
	p := &pgproxy.Proxy{Upstream: os.Args[1]}
	for _, s := range os.Args[2:] {
		r, err := pgproxy.ParseRoute(s)
		if err != nil {
			log.Fatal(err)
		}
		p.Routes = append(p.Routes, r)
	}
	l, err := net.Listen("tcp", os.Getenv("LISTEN"))
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(p.Serve(l))
}
`

const pgProxyDockerfile = `FROM golang:1.24-alpine AS build
WORKDIR /src
COPY . .
RUN CGO_ENABLED=0 go build -o /pgproxy .
FROM scratch
COPY --from=build /pgproxy /pgproxy
ENTRYPOINT ["/pgproxy"]
`

func (m *Manager) pgProxyImage() (string, error) {
	h := sha256.New()
	h.Write([]byte(pgProxyMain + pgProxyDockerfile))
	h.Write(pgproxy.Source)
	image := fmt.Sprintf("poker-pgproxy:%x", h.Sum(nil)[:6])
	if _, err := output("", "docker", "image", "inspect", image); err == nil {
		return image, nil
	}
	m.say("building the database proxy (first run only)")
	dir, err := os.MkdirTemp("", "poker-pgproxy-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	if err := os.Mkdir(filepath.Join(dir, "pgproxy"), 0o755); err != nil {
		return "", err
	}
	for name, body := range map[string][]byte{
		"go.mod": []byte("module proxy\n\ngo 1.24\n"), "main.go": []byte(pgProxyMain),
		"Dockerfile": []byte(pgProxyDockerfile), "pgproxy/proxy.go": pgproxy.Source,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			return "", err
		}
	}
	if err := run("", "docker", "build", "-q", "-t", image, dir); err != nil {
		return "", fmt.Errorf("building database proxy image: %w", err)
	}
	return image, nil
}

// ensureDBProxy runs the container that answers as `svc` on the environment's
// network and forwards to the shared service, rewriting database names.
func (m *Manager) ensureDBProxy(s State, svc string, dbs []DB) error {
	image, err := m.pgProxyImage()
	if err != nil {
		return err
	}
	upstream, err := m.serviceContainer(s.Project, svc)
	if err != nil {
		return err
	}
	name := s.ComposeProject + "-dbproxy-" + svc
	output("", "docker", "rm", "-f", name)
	port := fmt.Sprint(dbs[0].Port)
	args := []string{"create", "--name", name, "--restart", "unless-stopped", "--label", "dev.poker.env=" + s.ComposeProject,
		"--network", s.ComposeProject, "--network-alias", svc, "-e", "LISTEN=:" + port, image, upstream + ":" + port}
	for _, d := range dbs {
		to := d.Name
		if d.Mode == modeFork {
			to = d.Fork
			args = append(args, "0.0.0.0/0="+to+":"+to)
		}
		args = append(args, "0.0.0.0/0="+d.Name+":"+to)
	}
	if _, err := output("", "docker", args...); err != nil {
		return err
	}
	// Connected without an alias, so it never answers as svc to shared services.
	if err := m.connect(sharedProject(s.Project)+"_default", name); err != nil {
		return err
	}
	_, err = output("", "docker", "start", name)
	return err
}

func (m *Manager) removeDBProxies(s State) error {
	ids, err := output("", "docker", "ps", "-aq", "--filter", "label=dev.poker.env="+s.ComposeProject)
	if err != nil || ids == "" {
		return err
	}
	_, err = output("", "docker", append([]string{"rm", "-f"}, strings.Fields(ids)...)...)
	return err
}
