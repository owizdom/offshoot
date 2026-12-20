//go:build devnet

// Command devnetup boots the local coordinator fixture and keeps it running
// until interrupted. It prints the addresses a node and a consumer need.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"os"
	"os/signal"

	"github.com/owizdom/offshoot/devnet"
)

func main() {
	model := flag.String("model", "offshoot/devnet", "catalog model id to seed")
	logPath := flag.String("log", "", "coordinator log file")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	net, err := devnet.Start(ctx, devnet.Options{ModelID: *model, LogPath: *logPath})
	if err != nil {
		log.Fatal(err)
	}
	defer net.Stop()

	if err := json.NewEncoder(os.Stdout).Encode(net); err != nil {
		log.Fatal(err)
	}
	<-ctx.Done()
}
