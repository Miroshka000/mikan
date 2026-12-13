package cli

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"mikan/internal/nodetls"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tlscert"
)

// `mikan cert set` pipes the chain and the key in one stream: the panel's certificate has
// to cover its address, a node's goes to that node, and show tells what is there.
func TestCertCommand(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := storetest.Open(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := domain.Seed(ctx, st, time.Now()); err != nil {
		t.Fatal(err)
	}
	set := settings.New(st.Q)
	if err := settings.Set(ctx, set, settings.KeyDomain, "vpn.example.com"); err != nil {
		t.Fatal(err)
	}
	pair := func(name string) string {
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(90 * 24 * time.Hour)}
		der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
		kd, _ := x509.MarshalPKCS8PrivateKey(k)
		return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})) + string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}))
	}
	// The panel is told of its new files; process 1 here may be go test itself.
	told := 0
	was := signalPanel
	signalPanel = func() error { told++; return nil }
	defer func() { signalPanel = was }()
	run := func(stdin string, args ...string) (string, error) {
		var out bytes.Buffer
		err := certCmd(ctx, st, set, dataDir, args, strings.NewReader(stdin), &out, &out)
		return out.String(), err
	}

	if _, err := run(pair("other.org"), "set"); err == nil || !strings.Contains(err.Error(), "vpn.example.com") {
		t.Fatalf("another host: %v", err)
	}
	if _, err := run("not a certificate", "set"); err == nil || !strings.Contains(err.Error(), "fullchain.pem") {
		t.Fatalf("garbage: %v", err)
	}
	out, err := run(pair("vpn.example.com"), "set")
	if err != nil || !strings.Contains(out, "vpn.example.com") || !tlscert.HasCustom(filepath.Join(dataDir, "tls", "custom")) {
		t.Fatalf("panel: %q %v", out, err)
	}
	if out, err := run("", "show"); err != nil || !strings.Contains(out, "Own certificate of the panel: vpn.example.com") {
		t.Fatalf("show: %q %v", out, err)
	}
	// A node's certificate is for its own name, not the panel's.
	if out, err := run(pair("de.example.com"), "set", "--node", "1"); err != nil || !strings.Contains(out, "de.example.com") {
		t.Fatalf("node: %q %v", out, err)
	}
	if _, err := run(pair("de.example.com"), "set", "--node", "42"); err == nil {
		t.Fatal("unknown node accepted")
	}
	if out, err := run("", "clear"); err != nil || tlscert.HasCustom(filepath.Join(dataDir, "tls", "custom")) || !strings.Contains(out, "Removed") {
		t.Fatalf("clear: %q %v", out, err)
	}
	if out, _ := run("", "show"); !strings.Contains(out, "no own certificate") {
		t.Fatalf("show after clear: %q", out)
	}
	if told != 2 {
		t.Fatalf("the panel was told %d times, want after the set and the clear of its own", told)
	}
}

// A node's own certificate is the node's alone: set, show and clear act on its files, and
// the panel is not told. A certificate that is there but does not load is said so, and the
// node --node names is looked up before the command is.
func TestCertCommandOfANode(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := storetest.Open(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := domain.Seed(ctx, st, time.Now()); err != nil {
		t.Fatal(err)
	}
	set := settings.New(st.Q)
	if err := settings.Set(ctx, set, settings.KeyDomain, "vpn.example.com"); err != nil {
		t.Fatal(err)
	}
	told := 0
	was := signalPanel
	signalPanel = func() error { told++; return nil }
	defer func() { signalPanel = was }()
	run := func(stdin io.Reader, args ...string) (string, error) {
		var out bytes.Buffer
		err := certCmd(ctx, st, set, dataDir, args, stdin, &out, &out)
		return out.String(), err
	}
	none := strings.NewReader("")
	for _, c := range []struct {
		stdin io.Reader
		args  []string
		want  string
	}{
		{none, nil, "mikan admin cert set|clear|show [--node NODE]"},
		{none, []string{"show", "--bogus"}, "flag provided but not defined: -bogus"},
		{none, []string{"renew"}, `unknown cert command "renew": set, clear or show`},
		{none, []string{"renew", "--node", "42"}, "no node 42: see mikan admin node list"},
		{iotest.ErrReader(errors.New("stdin is gone")), []string{"set"}, "stdin is gone"},
		{strings.NewReader("not a certificate"), []string{"set", "--node", "1"}, "no certificate in PEM: pass fullchain.pem"},
	} {
		if out, err := run(c.stdin, c.args...); err == nil || !strings.Contains(err.Error(), c.want) || out != "" {
			t.Errorf("cert %v: %v, said %q", c.args, err, out)
		}
	}

	p, err := nodetls.Generate("de.example.com", x509.ExtKeyUsageServerAuth, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	nodeDir := filepath.Join(dataDir, "tls", "custom-nodes", "1")
	out, err := run(strings.NewReader(p.CertPEM+p.KeyPEM), "set", "--node", "1")
	if err != nil || !tlscert.HasCustom(nodeDir) ||
		!strings.HasPrefix(out, "Own certificate of node 1: de.example.com, by de.example.com, until ") ||
		!strings.HasSuffix(out, " (not publicly trusted: clients pin it).\nThe node gets it with its next sync, within a minute.\n") {
		t.Fatalf("set: %q %v", out, err)
	}
	if out, err := run(none, "show", "--node", "1"); err != nil || !strings.HasPrefix(out, "Own certificate of node 1: de.example.com, by de.example.com, until ") || strings.Count(out, "\n") != 1 {
		t.Fatalf("show: %q %v", out, err)
	}
	if out, err := run(none, "clear", "--node", "1"); err != nil || out != "Removed the own certificate of node 1.\n" || tlscert.HasCustom(nodeDir) {
		t.Fatalf("clear: %q %v", out, err)
	}
	rows, err := st.Q.ListAudit(ctx, db.ListAuditParams{BeforeID: 1 << 62, Lim: 3})
	if err != nil || len(rows) != 2 || rows[0].Action != "cli.certificate" || rows[0].TargetType.String != "certificate" || rows[0].TargetID.String != "node 1" ||
		rows[0].Details.String != `{"kind":"automatic"}` || rows[1].TargetID.String != "node 1" || rows[1].Details.String != `{"kind":"custom"}` {
		t.Fatalf("activity log: %+v %v", rows, err)
	}
	if out, err := run(none, "show", "--node", "1"); err != nil || out != "node 1 has no own certificate.\n" {
		t.Fatalf("show after clear: %q %v", out, err)
	}
	if told != 0 {
		t.Fatalf("the panel was told %d times of a node's certificate", told)
	}

	// Files that do not load are an own certificate that is not used, not none.
	for _, dir := range []string{nodeDir, filepath.Join(dataDir, "tls", "custom")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"custom.crt", "custom.key"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("garbage"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if out, err := run(none, "show", "--node", "1"); err != nil || out != "node 1 has an own certificate that is not used: cert_pem_invalid\n" {
		t.Fatalf("show a node's broken one: %q %v", out, err)
	}
	if out, err := run(none, "show"); err != nil || out != "the panel has an own certificate that is not used: cert_pem_invalid\n" {
		t.Fatalf("show the panel's broken one: %q %v", out, err)
	}

	// The panel's own node is reached at the panel's address, and the panel's certificate has
	// to cover it: an address that cannot be read fails both.
	if err := st.Q.SetSetting(ctx, db.SetSettingParams{Key: settings.KeyDomain, Value: "{"}); err != nil {
		t.Fatal(err)
	}
	if out, err := run(none, "show", "--node", "1"); err == nil || !strings.Contains(err.Error(), "setting domain") || out != "" {
		t.Fatalf("the own node without the panel's address: %q %v", out, err)
	}
	if out, err := run(strings.NewReader(p.CertPEM+p.KeyPEM), "set"); err == nil || !strings.Contains(err.Error(), "setting domain") || out != "" {
		t.Fatalf("the panel's certificate without its address: %q %v", out, err)
	}
	if told != 0 {
		t.Fatalf("the panel was told %d times, with no certificate of its own set", told)
	}
}
