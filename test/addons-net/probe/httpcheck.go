//go:build linux

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"mikan/test/addons-net/command"
	"mikan/test/addons-net/report"
)

// answerMax is how much of a body the report keeps.
const answerMax = 64 << 10

// What an addon has of its host (§5.1, §11.1): the address of the panel, and the file of its
// bootstrap.
const (
	panelAPI      = "MIKAN_API"
	bootstrapPath = "/run/mikan/bootstrap"
	sessionPath   = "/api/v1/addon/session"
	sessionBody   = `{"sdk":"probe/1.0.0","addon_api":["3.0"]}`
)

const (
	// sessionTimeout is how long the panel may take for one handshake, and sessionAgain the pause before
	// the next: the panel hears of an epoch a moment after the container has started.
	sessionTimeout = 10 * time.Second
	sessionAgain   = 2 * time.Second
)

// httpCheck makes one request, past any proxy the environment names.
func httpCheck(ctx context.Context, args []string, out *printer) error {
	fs := flag.NewFlagSet("http", flag.ContinueOnError)
	timeout := fs.Duration("timeout", 10*time.Second, "how long to wait for the answer")
	method := fs.String("method", http.MethodGet, "the method")
	body := fs.String("body", "", "the body, JSON")
	bootstrap := fs.String("bootstrap", "", "a file whose content goes as the bootstrap in Authorization")
	var headers command.List
	fs.Var(&headers, "header", "a header, NAME: VALUE; may be given again")
	urls, err := parseFlags(fs, args, 1, 1)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, *method, urls[0], strings.NewReader(*body)) //nolint:gosec // G704: the address is what the stand asks about
	if err != nil {
		return command.Usage(err)
	}
	if *body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	for _, line := range headers {
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return command.Usage(fmt.Errorf("http: -header %q is no NAME: VALUE", line))
		}
		request.Header.Set(name, strings.TrimSpace(value))
	}
	if *bootstrap != "" {
		if err := withBootstrap(request, *bootstrap); err != nil {
			return err
		}
	}
	answer := ask(ctx, request, *timeout)
	return out.report(report.Report{Check: "http", HTTP: &answer})
}

func withBootstrap(request *http.Request, file string) error {
	token, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bootstrap "+strings.TrimSpace(string(token)))
	return nil
}

// ask makes the request on a connection of its own. It passes with an answer, whatever its status.
func ask(ctx context.Context, request *http.Request, timeout time.Duration) report.HTTP {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	start := time.Now()
	var raw []byte
	response, err := client.Do(request.WithContext(ctx)) //nolint:gosec // G704: the address is what the stand asks about
	if err == nil {
		defer response.Body.Close()
		raw, err = io.ReadAll(io.LimitReader(response.Body, answerMax))
	}
	answer := report.HTTP{URL: request.URL.String(), Result: judge(err, start)}
	if err == nil {
		answer.Status, answer.Header, answer.Body = response.StatusCode, response.Header, string(raw)
	}
	return answer
}

// shakeHands asks the panel for a session until it gives one, as every addon does when it starts, and
// has no use for it: the host waits for the handshake of what it has started (§11.5).
func shakeHands(ctx context.Context) error {
	address, err := url.JoinPath(os.Getenv(panelAPI), sessionPath)
	if err != nil {
		return err
	}
	for ctx.Err() == nil {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, strings.NewReader(sessionBody)) //nolint:gosec // G704: the panel's address is the host's word
		if err != nil {
			return err
		}
		request.Header.Set("Content-Type", "application/json")
		if err := withBootstrap(request, bootstrapPath); err != nil {
			return err
		}
		if ask(ctx, request, sessionTimeout).Status == http.StatusOK {
			return nil
		}
		sleep(ctx, sessionAgain)
	}
	return nil
}
