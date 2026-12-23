//go:build unix

package relay

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/sdktest"
)

// The test binary is the application too, when envApp names its address.
const (
	envApp  = "MIKAN_RELAY_TEST_APP"
	envFile = "MIKAN_RELAY_TEST_FILE" // written by a stop in good order

	crashCode = 3
)

func TestMain(m *testing.M) {
	if address := os.Getenv(envApp); address != "" {
		os.Exit(serveApplication(address))
	}
	os.Exit(m.Run())
}

func serveApplication(address string) int {
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	http.HandleFunc(itemPath+"check", func(http.ResponseWriter, *http.Request) { os.Exit(crashCode) })
	go func() { _ = http.ListenAndServe(address, nil) }()
	<-term
	if err := os.WriteFile(os.Getenv(envFile), []byte("stopped"), 0o600); err != nil {
		return 1
	}
	return 0
}

// inContainer are the options of a relay with the test binary for its application.
func inContainer(t *testing.T) (o *Options, file string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	_ = l.Close()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file = filepath.Join(dir, "stopped")
	t.Setenv(envApp, address)
	t.Setenv(envFile, file)
	o = optionsIn(t, dir, io.Discard)
	o.App, o.Command = "http://"+address, []string{program}
	return o, file
}

func TestApplicationCrashes(t *testing.T) {
	o, _ := inContainer(t)
	c := sdktest.Case{Session: map[string]any{"inbox": map[string]any{"lanes": []any{"control"}, "max_wait_ms": 25000}}, Steps: []sdktest.Step{
		{Expect: sdktest.Expect{Method: "POST", Path: "/api/v1/addon/inbox/poll"}, Reply: sdktest.Reply{Body: map[string]any{"items": []any{
			map[string]any{"id": "it_1", "lease": "l_1", "lane": "control", "kind": "check", "deadline_ms": 10000, "body": map[string]any{}}}}}},
		{Expect: sdktest.Expect{Method: "POST", Path: "/api/v1/addon/inbox/l_1", Body: map[string]any{"ok": false, "error": map[string]any{"code": "failed", "retry": true}}}, Reply: sdktest.Reply{Status: 204}},
	}}
	panel, err := sdktest.NewPanel(c, o.Bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	var ended *exitError
	if err := o.run(t.Context(), panel); !errors.As(err, &ended) || ended.code != crashCode {
		t.Errorf("it ended with %v", err)
	}
	for _, failure := range panel.Failures() {
		t.Error(failure)
	}
}

func TestApplicationIsStopped(t *testing.T) {
	o, file := inContainer(t)
	quiet := sdktest.Case{Steps: []sdktest.Step{{Expect: sdktest.Expect{Method: "POST", Path: "/api/v1/addon/status"}, Reply: sdktest.Reply{Status: 204}}}}
	panel, err := sdktest.NewPanel(quiet, o.Bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go func() {
		_ = panel.Done(ctx) // the relay works, so the application listens
		stop()
	}()
	if err := o.run(ctx, panel); err != nil {
		t.Errorf("it ended with %v", err)
	}
	if said, err := os.ReadFile(file); string(said) != "stopped" {
		t.Errorf("the application was not asked to stop: %v", err)
	}
}

func TestDeafApplicationIsKilled(t *testing.T) {
	c, err := startChild([]string{"sh", "-c", "trap '' TERM; echo deaf; while :; do sleep 0.1; done"})
	if err != nil {
		t.Fatal(err)
	}
	overtime := make(chan struct{})
	time.AfterFunc(300*time.Millisecond, func() { close(overtime) })
	c.end(overtime)
	if c.code < signalled {
		t.Errorf("it exited with %d", c.code)
	}
	if _, err := startChild([]string{"no-such-program"}); err == nil {
		t.Error("a program that is not there has started")
	}
}
