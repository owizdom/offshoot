// Command offshoot runs a Windows-friendly Darkbloom-style provider node.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"

	"github.com/owizdom/offshoot/node"
	"github.com/owizdom/offshoot/router"
)

const version = "0.1.0"

func main() {
	coord := flag.String("coordinator", "", "coordinator provider URL (ws://127.0.0.1:port/ws/provider)")
	eng := flag.String("engine", "http://127.0.0.1:8081", "OpenAI-compatible engine URL")
	listen := flag.String("listen", "", "local API address, for example 127.0.0.1:8001")
	route := flag.String("route", "local", "local, mine or mine-first")
	upstream := flag.String("upstream", "", "upstream URL for the local router")
	mem := flag.Int("memory-gb", 16, "memory reported to the coordinator")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	switch router.Route(*route) {
	case router.Local, router.Mine, router.MineFirst:
	default:
		log.Fatalf("offshoot: unknown -route %q", *route)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := node.Run(ctx, node.Config{
		CoordinatorURL: *coord, EngineURL: *eng, Listen: *listen,
		Route: router.Route(*route), UpstreamURL: *upstream,
		AccountKey: os.Getenv("OFFSHOOT_ACCOUNT_KEY"), MemoryGB: *mem, Version: version,
		Logf: log.Printf,
	})
	if err != nil && ctx.Err() == nil {
		log.Fatalf("offshoot: %v", err)
	}
}
