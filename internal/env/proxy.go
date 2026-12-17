package env

import (
	"crypto/sha256"
	_ "embed"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// portFree reports an error if anything already answers on the port. Binding
// alone isn't a good enough test: macOS lets Docker bind 127.0.0.1:80 while
// another process holds *:80, and requests then go to the wrong server.
func portFree(port string) error {
	for _, host := range []string{"127.0.0.1", "::1"} {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 500*time.Millisecond)
		if err == nil {
			c.Close()
			return fmt.Errorf("something else is already listening on port %s; pick another with POKER_PORT=8088 poker up (poker will remember it)", port)
		}
	}
	return nil
}

//go:embed proxyimage/main.go.txt
var proxySource []byte

const proxyDockerfile = `FROM golang:1.24-alpine AS build
WORKDIR /src
COPY main.go .
RUN go mod init proxy && CGO_ENABLED=0 go build -o /proxy .
FROM scratch
COPY --from=build /proxy /proxy
ENTRYPOINT ["/proxy"]
`

func (m *Manager) ensureProxy() error {
	sum := sha256.Sum256(append([]byte(proxyDockerfile), proxySource...))
	image := fmt.Sprintf("poker-proxy:%x", sum[:6])
	state, _ := output("", "docker", "inspect", "-f", `{{.State.Running}} {{.Config.Image}} {{index .Config.Labels "dev.poker.port"}}`, m.proxyName)
	if state == "true "+image+" "+m.port {
		return nil
	}
	if _, err := output("", "docker", "image", "inspect", image); err != nil {
		m.say("building the poker proxy (first run only)")
		dir, err := os.MkdirTemp("", "poker-proxy-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		if err := os.WriteFile(filepath.Join(dir, "main.go"), proxySource, 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(proxyDockerfile), 0o644); err != nil {
			return err
		}
		if err := run("", "docker", "build", "-q", "-t", image, dir); err != nil {
			return fmt.Errorf("building proxy image: %w", err)
		}
	}
	if state != "" {
		if _, err := output("", "docker", "rm", "-f", m.proxyName); err != nil {
			return err
		}
	}
	if err := portFree(m.port); err != nil {
		return err
	}
	if _, err := output("", "docker", "run", "-d", "--name", m.proxyName, "--restart", "unless-stopped",
		"--label", "dev.poker.port="+m.port,
		"-p", "127.0.0.1:"+m.port+":8080", "-p", "[::1]:"+m.port+":8080", "-v", m.path("routes")+":/routes:ro", image); err != nil {
		output("", "docker", "rm", "-f", m.proxyName)
		if strings.Contains(err.Error(), "port is already allocated") || strings.Contains(err.Error(), "address already in use") {
			return fmt.Errorf("port %s is in use; set POKER_PORT to another port", m.port)
		}
		return fmt.Errorf("starting proxy: %w", err)
	}
	// A new proxy container has to rejoin the environments that already exist.
	envs, err := m.states("")
	if err != nil {
		return err
	}
	for _, s := range envs {
		m.connect(s.ComposeProject, m.proxyName)
	}
	return nil
}
