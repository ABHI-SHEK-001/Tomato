// Command devca writes a development CA certificate, a server certificate and
// one client certificate per workload.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/devpki"
	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/registry"
)

func main() {
	out := flag.String("out", ".certs", "output directory, which must not exist")
	hosts := flag.String("hosts", "localhost,127.0.0.1,service-registry", "server names")
	clients := flag.String("clients", "order-service,api-gateway,load-balancer", "workload names")
	flag.Parse()
	if err := run(*out, strings.Split(*hosts, ","), strings.Split(*clients, ",")); err != nil {
		fmt.Fprintln(os.Stderr, "devca:", err)
		os.Exit(1)
	}
}

func run(out string, hosts, clients []string) error {
	for _, name := range clients {
		if !registry.ValidServiceName(name) {
			return fmt.Errorf("invalid workload name %q", name)
		}
	}
	if err := os.Mkdir(out, 0o700); err != nil {
		return err
	}
	const validity = 90 * 24 * time.Hour
	ca, err := devpki.NewCA(validity)
	if err != nil {
		return err
	}
	files := map[string][]byte{"ca.crt": ca.PEM}
	issue := func(name string, leaf devpki.Leaf) error {
		leaf.NotAfter = time.Now().Add(validity)
		cert, key, err := ca.Issue(leaf)
		files[name+".crt"], files[name+".key"] = cert, key
		return err
	}
	if err := issue("server", devpki.Leaf{Hosts: hosts, Server: true}); err != nil {
		return err
	}
	for _, name := range clients {
		if err := issue(name, devpki.Leaf{URIs: []string{"spiffe://tomato.local/" + name}}); err != nil {
			return err
		}
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(out, name), data, 0o600); err != nil {
			return err
		}
	}
	fmt.Println("certificates written to", out)
	return nil
}
