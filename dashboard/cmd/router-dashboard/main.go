// Command router-dashboard collects local router status or serves it on loopback.
package main

import (
	"errors"
	"log"
	"os"

	"github.com/mihakrumpestar/nixos-router/dashboard/internal/collector"
	"github.com/mihakrumpestar/nixos-router/dashboard/internal/web"
)

const snapshotPath = "/run/router-dashboard/status.json"

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	if len(args) == 2 {
		switch args[0] {
		case "collect":
			return collector.Run(args[1], snapshotPath, func() {
				log.Fatal("collector timed out")
			})
		case "serve":
			return web.Serve(args[1], snapshotPath)
		}
	}
	return errors.New("usage: router-dashboard collect CONFIG | serve LOOPBACK:PORT")
}
