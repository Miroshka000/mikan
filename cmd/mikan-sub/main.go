// Command mikan-sub serves subscriptions away from the panel, without its database.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	"mikan/internal/subrelay"
)

var version = "dev"

func main() {
	if err := run(); err != nil {
		slog.Error("mikan-sub", "error", err)
		os.Exit(1)
	}
}

func run() error {
	o := parseFlags()
	if o.showVersion {
		fmt.Printf("mikan-sub %s\n", version)
		return nil
	}
	if err := o.check(); err != nil {
		return err
	}
	p, err := o.relay()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go p.RunMaintenance(ctx)
	slog.Info("mikan-sub starting", "listen", o.listen, "http", o.plain, "cache_entries", o.cacheEntries, "offline_ttl", o.offlineTTL)
	srv := &http.Server{Addr: o.listen, Handler: p, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	var challenge *http.Server
	if !o.plain {
		if challenge, err = o.https(srv); err != nil {
			return err
		}
	}
	var metrics *http.Server
	if o.metricsListen != "" {
		metrics = &http.Server{Addr: o.metricsListen, Handler: p.Metrics(), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10}
	}
	return serve(ctx, srv, challenge, metrics, o.plain)
}

// options are the command's flags.
type options struct {
	upstream, prefix, domain, listen, email, data string
	metricsListen, directory, proxies, ipHeader   string
	plain, showVersion, roaming                   bool
	offlineTTL, retryDelay                        time.Duration
	failureThreshold, cacheEntries, cacheBytes    int
}

func parseFlags() options {
	var o options
	flag.StringVar(&o.upstream, "upstream", "", "panel HTTPS origin; /<path>/relay is appended (or supply an explicit relay URL)")
	flag.StringVar(&o.prefix, "path", "", "public subscription path (same as the panel)")
	flag.StringVar(&o.domain, "domain", "", "subscription DNS name; required for automatic HTTPS")
	flag.StringVar(&o.listen, "listen", ":443", "listen address; behind a CDN use -http -listen 127.0.0.1:8080")
	flag.BoolVar(&o.plain, "http", false, "serve HTTP behind a TLS-terminating reverse proxy")
	flag.StringVar(&o.email, "email", "", "ACME contact email")
	flag.StringVar(&o.data, "data", "/data/acme", "persistent ACME account and certificate directory")
	flag.DurationVar(&o.offlineTTL, "offline-ttl", time.Hour, "maximum age of saved profiles during panel outages; 0 disables fallback")
	flag.IntVar(&o.failureThreshold, "failure-threshold", 3, "consecutive failed profile fetches before fast offline mode; 0 disables")
	flag.DurationVar(&o.retryDelay, "retry-delay", 10*time.Second, "delay before a single recovery probe")
	flag.StringVar(&o.metricsListen, "metrics-listen", "", "optional loopback listener for /metrics, e.g. 127.0.0.1:9091")
	flag.StringVar(&o.directory, "acme-directory", "", "HTTPS ACME directory; empty uses Let's Encrypt")
	flag.IntVar(&o.cacheEntries, "cache-entries", 256, "maximum saved device/profile variants")
	flag.IntVar(&o.cacheBytes, "cache-bytes", 64<<20, "maximum combined saved profile/header bytes")
	flag.StringVar(&o.proxies, "trusted-proxies", "", "comma-separated trusted immediate proxy CIDRs; empty trusts none")
	flag.StringVar(&o.ipHeader, "client-ip-header", "X-Forwarded-For", "trusted proxy client header: X-Forwarded-For or CF-Connecting-IP")
	flag.BoolVar(&o.showVersion, "version", false, "print version and exit")
	flag.BoolVar(&o.roaming, "offline-roaming", false, "ignore IP for saved HWID variants; requires no IP-dependent policy")
	flag.Parse()
	return o
}

// check refuses the flags that cannot work.
func (o options) check() error {
	if o.failureThreshold < 0 || o.retryDelay <= 0 {
		return fmt.Errorf("invalid circuit breaker configuration")
	}
	if o.metricsListen != "" {
		host, _, err := net.SplitHostPort(o.metricsListen)
		if err != nil || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
			return fmt.Errorf("metrics listener must use a loopback address")
		}
	}
	if o.directory != "" {
		u, err := url.Parse(o.directory)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return fmt.Errorf("ACME directory must be an HTTPS URL")
		}
	}
	if o.offlineTTL < 0 {
		return fmt.Errorf("-offline-ttl must not be negative")
	}
	return nil
}

// relay is the relay to the panel as the flags set it up, with the key relayToken reads.
func (o options) relay() (*subrelay.Proxy, error) {
	token, err := relayToken(os.Getenv)
	if err != nil {
		return nil, err
	}
	p, err := subrelay.New(o.upstream, token, o.prefix)
	if err != nil {
		return nil, err
	}
	if err := p.SetCacheLimits(o.cacheEntries, o.cacheBytes); err != nil {
		return nil, err
	}
	if err := p.SetTrustedProxies(o.proxies, o.ipHeader); err != nil {
		return nil, err
	}
	if o.plain {
		host, _, err := net.SplitHostPort(o.listen)
		if err == nil && host != "localhost" && !net.ParseIP(host).IsLoopback() {
			slog.Warn("HTTP listener is public; restrict it to your TLS reverse proxy", "listen", o.listen)
		}
	}
	p.SetOfflineRoaming(o.roaming)
	p.SetOfflineTTL(o.offlineTTL)
	p.SetCircuitBreaker(o.failureThreshold, o.retryDelay)
	return p, nil
}

// https sets srv up for automatic HTTPS of the domain by ACME, and is the listener of the
// ACME HTTP challenge.
func (o options) https(srv *http.Server) (*http.Server, error) {
	if o.domain == "" {
		return nil, fmt.Errorf("-domain is required for automatic HTTPS")
	}
	whitelist := autocert.HostWhitelist(strings.ToLower(strings.TrimSuffix(o.domain, ".")))
	policy := func(ctx context.Context, host string) error {
		// HTTP-01 validators may include :80 in Host; TLS SNI never includes a port.
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		return whitelist(ctx, strings.ToLower(strings.TrimSuffix(host, ".")))
	}
	m := &autocert.Manager{Prompt: autocert.AcceptTOS, Cache: autocert.DirCache(o.data), HostPolicy: policy, Email: o.email}
	if o.directory != "" {
		m.Client = &acme.Client{DirectoryURL: o.directory}
	}
	srv.TLSConfig = m.TLSConfig()
	srv.TLSConfig.MinVersion = tls.VersionTLS12
	// The challenge listener serves ACME only, never the subscription or panel.
	return &http.Server{Addr: ":80", Handler: m.HTTPHandler(http.NotFoundHandler()), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8 << 10}, nil
}

// serve runs the servers until ctx ends or one of them fails, then shuts them all down;
// challenge and metrics may be nil.
func serve(ctx context.Context, srv, challenge, metrics *http.Server, plain bool) error {
	results := make(chan error, 3)
	if metrics != nil {
		go func() { results <- metrics.ListenAndServe() }()
	}
	go func() {
		if plain {
			results <- srv.ListenAndServe()
		} else {
			results <- srv.ListenAndServeTLS("", "")
		}
	}()
	if challenge != nil {
		go func() {
			challengeErr := challenge.ListenAndServe()
			if errors.Is(challengeErr, syscall.EADDRINUSE) {
				slog.Warn("ACME HTTP listener is busy; TLS-ALPN-01 remains available")
				return
			}
			results <- challengeErr
		}()
	}
	var err error
	select {
	case <-ctx.Done():
	case err = <-results:
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdown)
	if metrics != nil {
		_ = metrics.Shutdown(shutdown)
	}
	if challenge != nil {
		_ = challenge.Shutdown(shutdown)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
