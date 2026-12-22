package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mikan/internal/egress"
)

// The command as a container runs it: the settings of the environment, the policy the panel has
// put into its directory, a client, and the health check.
func TestServe(t *testing.T) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listen := free.Addr().String()
	free.Close()
	policyDir := t.TempDir()
	t.Setenv("MIKAN_EGRESS_LISTEN", listen)
	t.Setenv("MIKAN_ADDONS_SUBNET", "172.30.0.0/24")
	t.Setenv("MIKAN_EGRESS_POLICY_DIR", policyDir)
	t.Setenv("MIKAN_EGRESS_SPOOL_DIR", t.TempDir())
	if err := run([]string{"health"}, io.Discard); err == nil {
		t.Error("healthy before it runs")
	}

	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- serve(ctx) }()
	waitForHealth(t, "no policy")
	policy, err := egress.NewPolicy(egress.Doc{Format: egress.PolicyFormat, Seq: 1}, netip.MustParsePrefix("172.30.0.0/24"))
	if err == nil {
		err = policy.Write(filepath.Join(policyDir, egress.PolicyFile))
	}
	if err != nil {
		t.Fatal(err)
	}
	waitForHealth(t, "")

	conn, err := net.Dial("tcp", listen)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.WriteString(conn, "CONNECT api.acme.dev:443 HTTP/1.1\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	if err != nil || resp.Header.Get(egress.RefusedHeader) != string(egress.CodeSource) {
		t.Errorf("a client that is no addon: %+v %v", resp, err)
	}
	stop()
	if err := <-ended; err != nil {
		t.Errorf("it ended with %v", err)
	}
}

// waitForHealth waits until the health check fails with words, or passes for none.
func waitForHealth(t *testing.T, words string) {
	t.Helper()
	var err error
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		err = run([]string{"health"}, io.Discard)
		if words == "" && err == nil || words != "" && err != nil && strings.Contains(err.Error(), words) {
			return
		}
	}
	t.Fatalf("the health check: %v, want %q", err, words)
}

// Settings that are not whole, or an argument nobody knows, stop the command before it listens.
func TestRunRefuses(t *testing.T) {
	good := map[string]string{
		"MIKAN_EGRESS_LISTEN": "172.30.0.1:3128", "MIKAN_ADDONS_SUBNET": "172.30.0.0/24", "MIKAN_LOG_LEVEL": "",
		"MIKAN_EGRESS_POLICY_DIR": t.TempDir(), "MIKAN_EGRESS_SPOOL_DIR": t.TempDir(),
	}
	for key, value := range map[string]string{
		"MIKAN_EGRESS_LISTEN": "0.0.0.0:3128", "MIKAN_ADDONS_SUBNET": "", "MIKAN_LOG_LEVEL": "loud",
		"MIKAN_EGRESS_SPOOL_DIR": filepath.Join(t.TempDir(), "gone"),
	} {
		for k, v := range good {
			t.Setenv(k, v)
		}
		t.Setenv(key, value)
		if err := serve(context.Background()); err == nil {
			t.Errorf("%s=%q: it served", key, value)
		}
	}
	if err := run([]string{"serve", "it"}, os.Stdout); err == nil || !strings.Contains(err.Error(), "serve it") {
		t.Errorf("an unknown command: %v", err)
	}
	var out strings.Builder
	if err := run([]string{"--version"}, &out); err != nil || out.String() != version+"\n" {
		t.Errorf("%q %v", &out, err)
	}
}
