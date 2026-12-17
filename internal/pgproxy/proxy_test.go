package pgproxy

import (
	"encoding/binary"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func startup(params ...param) []byte {
	return frame(encodeParams(binary.BigEndian.AppendUint32(nil, 3<<16), params))
}

// run sends req through a proxy and returns what upstream received (nil if
// nothing) and what the client got back if it was refused.
func run(t *testing.T, routes []string, req []byte) ([]param, string) {
	t.Helper()
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	got := make(chan []param, 1)
	go func() {
		c, err := up.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		msg, err := readFrame(c)
		if err != nil {
			return
		}
		p, _ := parseParams(msg)
		got <- p
	}()

	p := &Proxy{Upstream: up.Addr().String()}
	for _, s := range routes {
		r, err := ParseRoute(s)
		if err != nil {
			t.Fatal(err)
		}
		p.Routes = append(p.Routes, r)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go p.Serve(l)

	c, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write(req); err != nil {
		t.Fatal(err)
	}
	reply, _ := io.ReadAll(c)
	select {
	case params := <-got:
		return params, string(reply)
	case <-time.After(100 * time.Millisecond):
		return nil, string(reply)
	}
}

func TestRouting(t *testing.T) {
	routes := []string{"10.0.0.0/8=myapp:wrong_network", "127.0.0.0/8=myapp:myapp_feature"}
	tests := []struct {
		name   string
		params []param
		want   string // empty means refused
	}{
		{"rewrites", []param{{"user", "dev"}, {"database", "myapp"}}, "myapp_feature"},
		{"defaults to user", []param{{"user", "myapp"}}, "myapp_feature"},
		{"unknown database", []param{{"user", "dev"}, {"database", "other"}}, ""},
		{"another env's fork", []param{{"user", "dev"}, {"database", "wrong_network"}}, ""},
		{"duplicate key", []param{{"database", "myapp"}, {"database", "other"}}, ""},
		{"replication", []param{{"database", "myapp"}, {"replication", "database"}}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, reply := run(t, routes, startup(tt.params...))
			if tt.want == "" {
				if got != nil || !strings.Contains(reply, "poker:") {
					t.Fatalf("want refusal, upstream got %v, reply %q", got, reply)
				}
				return
			}
			if db, _ := get(got, "database"); db != tt.want {
				t.Fatalf("database = %q, want %q (reply %q)", db, tt.want, reply)
			}
		})
	}
}

func TestSetRemovesDuplicates(t *testing.T) {
	out := set([]param{{"database", "a"}, {"user", "u"}, {"database", "b"}}, "database", "c")
	if len(out) != 2 || out[1] != (param{"database", "c"}) {
		t.Fatalf("got %v", out)
	}
}
