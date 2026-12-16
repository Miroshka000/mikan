package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

const (
	// Long polls (getUpdates, inbox) wait up to ~25 s on the panel side; the
	// client timeout leaves room for the reply itself.
	panelClientTimeout = 40 * time.Second
	updatesTimeoutSec  = 25
)

type bot struct {
	log      *slog.Logger
	panel    *panelClient
	session  *session
	tg       *botAPI
	egress   *http.Client
	settings *settingsStore
	chats    *staffChats
	stop     context.CancelFunc // a control «stop» item ends the process gracefully
}

func run(ctx context.Context, cfg config, id manifestIdentity, log *slog.Logger) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	b, err := newBot(cfg, id, log)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b.stop = cancel

	// The first handshake is outside the loops: if the grant is not active the
	// process exits with the panel's reason instead of retrying forever.
	if err := b.session.renew(ctx); err != nil {
		return fmt.Errorf("handshake: %w", err)
	}
	if err := b.reloadSettings(ctx); err != nil {
		return err
	}
	if err := b.chats.reload(ctx, b.panel); err != nil {
		// Staff posts are optional; the bot still serves subscribers.
		log.Warn("staff chats unavailable", "err", err)
	}
	return runLoops(ctx, cancel, b.updatesLoop, b.eventsLoop, b.controlLoop)
}

func newBot(cfg config, id manifestIdentity, log *slog.Logger) (*bot, error) {
	bootstrap, err := readSecretFile(cfg.bootstrapFile)
	if err != nil {
		return nil, err
	}
	botToken, err := readSecretFile(cfg.botTokenFile)
	if err != nil {
		return nil, err
	}
	// Panel calls never go through the egress proxy: it refuses panel addresses
	// (the addons-v3/proxy docs), and the host puts the gateway into NO_PROXY anyway.
	direct := &http.Client{Timeout: panelClientTimeout, Transport: &http.Transport{Proxy: nil}}
	s := newSession(cfg.apiBase, direct, bootstrap, id)
	return &bot{
		log:      log,
		session:  s,
		panel:    newPanelClient(cfg.apiBase, direct, s),
		tg:       newBotAPI(cfg.botAPIBase, botToken, direct),
		egress:   newEgressClient(),
		settings: &settingsStore{},
		chats:    &staffChats{},
	}, nil
}

// runLoops runs every loop until the first one fails or ctx ends, then waits
// for all of them, so no goroutine outlives run().
func runLoops(ctx context.Context, cancel context.CancelFunc, loops ...func(context.Context) error) error {
	var wg sync.WaitGroup
	errs := make(chan error, len(loops))
	for _, loop := range loops {
		wg.Go(func() {
			if err := loop(ctx); err != nil && !errors.Is(err, context.Canceled) {
				errs <- err
				cancel()
			}
		})
	}
	wg.Wait()
	close(errs)
	return errors.Join(collect(errs)...)
}

func collect(errs <-chan error) []error {
	var out []error
	for err := range errs {
		out = append(out, err)
	}
	return out
}

// isFatal reports errors after which retrying cannot help (the addons-v3/runtime docs).
func isFatal(err error) bool {
	var problem *apiError
	if errors.As(err, &problem) {
		return problem.fatal()
	}
	var tgErr *botError
	return errors.As(err, &tgErr) && tgErr.fatal()
}

// pause waits before the next poll after a transient failure.
func pause(ctx context.Context, attempt int) error {
	return sleepCtx(ctx, min(backoff(attempt), 30*time.Second))
}
