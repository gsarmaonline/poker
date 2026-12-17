// Command pgproxy is the prototype of poker's database-rewriting proxy.
package main

import (
	"crypto/tls"
	"flag"
	"log"
	"net"

	"github.com/gsarmaonline/poker/internal/pgproxy"
)

func main() {
	listen := flag.String("listen", ":5432", "address to listen on")
	upstream := flag.String("upstream", "", "host:port of the real Postgres")
	cert := flag.String("tls-cert", "", "TLS certificate for client connections (optional)")
	key := flag.String("tls-key", "", "TLS key for client connections (optional)")
	p := &pgproxy.Proxy{}
	flag.Func("route", "CIDR=from:to, repeatable", func(s string) error {
		r, err := pgproxy.ParseRoute(s)
		p.Routes = append(p.Routes, r)
		return err
	})
	flag.Parse()
	if *upstream == "" || len(p.Routes) == 0 {
		log.Fatal("-upstream and at least one -route are required")
	}
	p.Upstream = *upstream
	if *cert != "" {
		c, err := tls.LoadX509KeyPair(*cert, *key)
		if err != nil {
			log.Fatal(err)
		}
		p.TLS = &tls.Config{Certificates: []tls.Certificate{c}, NextProtos: []string{"postgresql"}}
	}
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("listening on %s, upstream %s", l.Addr(), p.Upstream)
	log.Fatal(p.Serve(l))
}
