// Package pgproxy is a Postgres proxy that rewrites the database name in a
// connection's startup message, based on the network the client came in on.
package pgproxy

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"strings"
	"time"
)

const (
	codeCancel = 80877102
	codeSSL    = 80877103
	codeGSSENC = 80877104

	maxStartupLen    = 10000 // same limit Postgres applies
	handshakeTimeout = 10 * time.Second
)

// Route rewrites database From to To for connections accepted on a local
// address inside Network.
type Route struct {
	Network  netip.Prefix
	From, To string
}

// ParseRoute parses "172.30.1.0/24=myapp:myapp_feature_auth".
func ParseRoute(s string) (Route, error) {
	cidr, dbs, ok := strings.Cut(s, "=")
	from, to, ok2 := strings.Cut(dbs, ":")
	if !ok || !ok2 || from == "" || to == "" {
		return Route{}, fmt.Errorf("route %q: want CIDR=from:to", s)
	}
	p, err := netip.ParsePrefix(cidr)
	if err != nil {
		return Route{}, fmt.Errorf("route %q: %w", s, err)
	}
	return Route{Network: p, From: from, To: to}, nil
}

type Proxy struct {
	Upstream string
	Routes   []Route
	TLS      *tls.Config // nil means TLS requests are declined
}

func (p *Proxy) Serve(l net.Listener) error {
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go func() {
			if err := p.handle(c); err != nil {
				log.Printf("%s: %v", c.RemoteAddr(), err)
			}
		}()
	}
}

// resolve fails closed: a database with no route for this network is refused.
func (p *Proxy) resolve(local netip.Addr, db string) (string, bool) {
	for _, r := range p.Routes {
		if r.From == db && r.Network.Contains(local.Unmap()) {
			return r.To, true
		}
	}
	return "", false
}

func (p *Proxy) handle(raw net.Conn) error {
	defer raw.Close()
	raw.SetDeadline(time.Now().Add(handshakeTimeout))

	client, msg, err := p.negotiate(raw)
	if err != nil {
		return err
	}
	if len(msg) < 4 {
		return errors.New("short startup message")
	}

	// Cancel requests carry no database name, only the backend's key.
	if binary.BigEndian.Uint32(msg) != codeCancel {
		params, err := parseParams(msg)
		if err != nil {
			refuse(client, "08P01", err.Error())
			return err
		}
		if v, ok := get(params, "replication"); ok && v != "false" && v != "off" && v != "0" {
			refuse(client, "0A000", "poker: replication connections are not supported")
			return errors.New("refused replication connection")
		}
		db, ok := get(params, "database")
		if !ok || db == "" {
			db, _ = get(params, "user") // Postgres defaults the database to the user
		}
		local := raw.LocalAddr().(*net.TCPAddr).AddrPort().Addr()
		to, ok := p.resolve(local, db)
		if !ok {
			refuse(client, "3D000", fmt.Sprintf("poker: no route for database %q from this environment", db))
			return fmt.Errorf("no route for %q on %s", db, local)
		}
		msg = encodeParams(msg[:4], set(params, "database", to))
	}

	server, err := net.DialTimeout("tcp", p.Upstream, handshakeTimeout)
	if err != nil {
		refuse(client, "08006", "poker: cannot reach upstream database")
		return err
	}
	defer server.Close()
	if _, err := server.Write(frame(msg)); err != nil {
		return err
	}
	raw.SetDeadline(time.Time{})
	pipe(client, server)
	return nil
}

// negotiate handles TLS and GSS negotiation and returns the (possibly
// encrypted) client connection plus the first real startup message.
func (p *Proxy) negotiate(raw net.Conn) (net.Conn, []byte, error) {
	first := make([]byte, 1)
	if _, err := io.ReadFull(raw, first); err != nil {
		return nil, nil, err
	}
	var c net.Conn = &prefixConn{Conn: raw, r: io.MultiReader(bytes.NewReader(first), raw)}
	encrypted := false
	if first[0] == 0x16 { // direct TLS (sslnegotiation=direct, Postgres 17+)
		if p.TLS == nil {
			return nil, nil, errors.New("direct TLS requested but TLS is not configured")
		}
		c, encrypted = tls.Server(c, p.TLS), true
	}
	for {
		msg, err := readFrame(c)
		if err != nil {
			return nil, nil, err
		}
		if len(msg) != 4 {
			return c, msg, nil
		}
		switch binary.BigEndian.Uint32(msg) {
		case codeSSL:
			if p.TLS != nil && !encrypted {
				if _, err := c.Write([]byte{'S'}); err != nil {
					return nil, nil, err
				}
				c, encrypted = tls.Server(c, p.TLS), true
			} else if _, err := c.Write([]byte{'N'}); err != nil {
				return nil, nil, err
			}
		case codeGSSENC:
			if _, err := c.Write([]byte{'N'}); err != nil {
				return nil, nil, err
			}
		default:
			return c, msg, nil
		}
	}
}

type prefixConn struct {
	net.Conn
	r io.Reader
}

func (c *prefixConn) Read(b []byte) (int, error) { return c.r.Read(b) }

func readFrame(r io.Reader) ([]byte, error) {
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return nil, err
	}
	if n < 8 || n > maxStartupLen {
		return nil, fmt.Errorf("invalid startup length %d", n)
	}
	b := make([]byte, n-4)
	_, err := io.ReadFull(r, b)
	return b, err
}

func frame(msg []byte) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(msg)+4)), msg...)
}

type param struct{ key, value string }

func parseParams(msg []byte) ([]param, error) {
	if binary.BigEndian.Uint32(msg)>>16 != 3 {
		return nil, errors.New("poker: unsupported protocol version")
	}
	b := msg[4:]
	var out []param
	for {
		k, rest, ok := bytes.Cut(b, []byte{0})
		if !ok {
			return nil, errors.New("poker: malformed startup message")
		}
		if len(k) == 0 {
			if len(rest) != 0 {
				return nil, errors.New("poker: data after startup terminator")
			}
			return out, nil
		}
		v, rest, ok := bytes.Cut(rest, []byte{0})
		if !ok {
			return nil, errors.New("poker: malformed startup message")
		}
		out, b = append(out, param{string(k), string(v)}), rest
	}
}

func encodeParams(version []byte, params []param) []byte {
	out := append([]byte(nil), version...)
	for _, p := range params {
		out = append(append(out, p.key...), 0)
		out = append(append(out, p.value...), 0)
	}
	return append(out, 0)
}

// get returns the last value for key, matching how Postgres treats duplicates.
func get(params []param, key string) (v string, ok bool) {
	for _, p := range params {
		if p.key == key {
			v, ok = p.value, true
		}
	}
	return v, ok
}

// set drops every occurrence of key, so a duplicate can't bypass the rewrite.
func set(params []param, key, value string) []param {
	var out []param
	for _, p := range params {
		if p.key != key {
			out = append(out, p)
		}
	}
	return append(out, param{key, value})
}

func refuse(c net.Conn, code, message string) {
	body := []byte("SFATAL\x00VFATAL\x00C" + code + "\x00M" + message + "\x00\x00")
	c.Write(append([]byte{'E'}, frame(body)...))
}

func pipe(a, b net.Conn) {
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		io.Copy(dst, src)
		done <- struct{}{}
	}
	go cp(a, b)
	go cp(b, a)
	<-done
}
