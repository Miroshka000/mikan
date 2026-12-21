// Command holder-bot is an example Mikan addon v3 bot holder. It calls the panel
// with the standard library alone, so authors can read the whole protocol in one
// place before the Go SDK exists; of the SDK it takes only the package that reads
// the manifest as the panel does.
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The signed manifest is the only source of ref and version: the panel compares
// what the handshake sends with the installation (the addons-v3/runtime docs), so they must not drift.
//
//go:embed mikan.addon.json
var manifestJSON []byte

type manifestIdentity struct {
	Ref     string
	Version string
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

// readManifestIdentity refuses a manifest the panel would refuse, so a mistake in it shows
// at the first --dry-run and not at the install.
func readManifestIdentity() (manifestIdentity, error) {
	m, err := manifest.Parse(manifestJSON)
	if err != nil {
		return manifestIdentity{}, fmt.Errorf("embedded mikan.addon.json: %w", err)
	}
	return manifestIdentity{Ref: m.Ref, Version: m.Version}, nil
}
