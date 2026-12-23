// Command mikan-egress is the way out of an addon of protocol v3 that runs in a container (spec
// §10.4): the proxy on the gateway of the addons' bridge, which takes CONNECT to the hosts the
// panel's policy lets each of them reach. It runs from the panel's image as a user of its own, in
// the server's network, with none of the panel's secrets and no way to its database:
//
//	MIKAN_EGRESS_LISTEN      where it listens: the bridge's gateway and a port
//	MIKAN_ADDONS_SUBNET      the bridge's subnet
//	MIKAN_EGRESS_POLICY_DIR  where the panel puts the policy (/run/mikan-egress/policy)
//	MIKAN_EGRESS_SPOOL_DIR   where the journal and the status go (/run/mikan-egress/spool)
//	MIKAN_LOG_LEVEL          debug says of each host that was not reached why (info)
//
// It serves without arguments. "mikan-egress health" is the health check of its container, and
// "mikan-egress version" says its version.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"mikan/internal/egress/proxy"
	"mikan/internal/panel/config"
)

// version is set at build time (-ldflags -X main.version=...).
var version = "dev"

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "mikan-egress:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	switch command := strings.Join(args, " "); command {
	case "", "serve": // serve is what the image runs its entrypoint with
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return serve(ctx)
	case "health":
		return health(out)
	case "version", "--version":
		_, err := fmt.Fprintln(out, version)
		return err
	default:
		return fmt.Errorf("no such command: %q, there are serve, health and version", command)
	}
}

// serve runs the proxy until ctx ends.
func serve(ctx context.Context) error {
	listen, subnet, err := config.EgressListen()
	if err != nil {
		return err
	}
	level := slog.LevelInfo
	if name := os.Getenv("MIKAN_LOG_LEVEL"); name != "" {
		if err := level.UnmarshalText([]byte(name)); err != nil {
			return fmt.Errorf("MIKAN_LOG_LEVEL: %w", err)
		}
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	policy, spool := config.EgressDirs()
	server, err := proxy.New(proxy.Options{Listen: listen, Subnet: subnet, PolicyDir: policy, SpoolDir: spool, Log: log})
	if err != nil {
		return fmt.Errorf("the spool: %w", err)
	}
	log.Info("mikan-egress starting", "version", version, "listen", listen.String(), "bridge", subnet.String())
	server.Run(ctx)
	log.Info("mikan-egress stopped")
	return nil
}

// health says whether the proxy of this container does its work, by the status it writes. It does
// not connect to it: the kernel lets this user reach no address of the server (§10.2).
func health(out io.Writer) error {
	_, spool := config.EgressDirs()
	status, err := proxy.ReadStatus(spool)
	if err != nil {
		return err
	}
	if err := status.Check(time.Now()); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "ok")
	return err
}
