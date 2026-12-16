// Command holder-bot is an example Mikan addon v3 bot holder written with the
// standard library only, so authors can read the whole protocol in one place
// before the Go SDK exists.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
)

// The signed manifest is the only source of ref and version: the panel compares
// what the handshake sends with the installation (the addons-v3/runtime docs), so they must not drift.
//
//go:embed mikan.addon.json
var manifestJSON []byte

type manifestIdentity struct {
	Ref     string `json:"ref"`
	Version string `json:"version"`
}

func main() {
	dryRun := flag.Bool("dry-run", false, "print the request plan and exit without network")
	flag.Parse()

	identity, err := readManifestIdentity()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	cfg := loadConfig()
	if *dryRun {
		printPlan(os.Stdout, cfg, identity)
		return
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, identity, log); err != nil && !errors.Is(err, context.Canceled) {
		// The admin sees the exit reason on the addon card (the addons-v3/runtime docs), so it goes to stderr as is.
		log.Error("holder stopped", "err", err)
		os.Exit(1)
	}
}

func readManifestIdentity() (manifestIdentity, error) {
	var id manifestIdentity
	if err := json.Unmarshal(manifestJSON, &id); err != nil {
		return id, fmt.Errorf("embedded manifest: %w", err)
	}
	if id.Ref == "" || id.Version == "" {
		return id, errors.New("embedded manifest: ref and version are required")
	}
	return id, nil
}
