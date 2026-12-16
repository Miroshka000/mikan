package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

const egressTimeout = 15 * time.Second

// newEgressClient sends outgoing requests through the egress proxy from
// HTTPS_PROXY (the addons-v3/proxy docs). The proxy is set explicitly rather than relying on the
// default transport: a copy of this code with a custom Transport would
// otherwise silently drop it. Without the proxy nothing leaks: the container
// has no DNS, so a direct call just fails.
func newEgressClient() *http.Client {
	return &http.Client{
		Timeout:   egressTimeout,
		Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 5 * time.Second},
		// The proxy checks the host of CONNECT, not of a redirect target; a
		// redirect to an undeclared host would fail there anyway, and failing
		// here gives a clearer error.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// probe reports whether the page answers with 2xx. Only the status line is
// needed, so the body is drained and dropped.
func probe(ctx context.Context, client *http.Client, pageURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return fmt.Errorf("bad address: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return stripURL(err) // the admin already sees the address next to the field
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyBytes)); err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
