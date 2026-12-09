package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/config"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/targets"
	"mikan/internal/scan"
)

// The installer's SNI step: `targets scan --json` lists sites next to the server and the
// current targets, `targets apply --all` points every REALITY inbound at the chosen one.
func TestTargetsScanAndApply(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := domain.Seed(ctx, st, time.Now()); err != nil {
		t.Fatal(err)
	}
	set := settings.New(st.Q)
	// Nothing listens around 127.0.0.1 here: the scan finds no sites and the panel's own
	// domain is not ready. No node runs either, so the panel scans by itself. The real scan
	// refuses a loopback address and would open 250 connections to a public one, so a fake
	// stands in.
	was := scanNeighbors
	scanNeighbors = func(_ context.Context, ip string, limit int, o scan.Options) ([]scan.Result, int, error) {
		if ip != "127.0.0.1" || limit != targets.ScanLimit || o.Any {
			t.Errorf("scan of %s, limit %d, options %+v", ip, limit, o)
		}
		return nil, 253, nil
	}
	defer func() { scanNeighbors = was }()
	for k, v := range map[string]any{settings.KeyPublicHost: "127.0.0.1", settings.KeyPanelPort: 1, settings.KeyDomain: "vpn.example.com"} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (string, string, error) {
		var out, errOut bytes.Buffer
		err := targetsCmd(ctx, st, set, config.Config{}, args, &out, &errOut)
		return out.String(), errOut.String(), err
	}

	out, _, err := run("scan", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res TargetScan
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if res.Node != 1 || res.IP != "127.0.0.1" || res.FromNode || res.Scanned != 253 || res.Results == nil || len(res.Results) != 0 {
		t.Fatalf("scan: %+v", res)
	}
	if s := res.SelfSteal; s == nil || s.OK || s.Dest != "127.0.0.1:1" || s.SNI != "vpn.example.com" || s.Error != "refused" {
		t.Fatalf("self-steal: %+v", s)
	}
	if len(res.Current) != 2 || res.Current[0].Inbound != "vless-xhttp" || res.Current[0].Dest != presets.DefaultDest {
		t.Fatalf("the seeded REALITY inbounds: %+v", res.Current)
	}
	if out, _, err := run("scan"); err != nil || !strings.Contains(out, "vpn.example.com on 127.0.0.1:1: not ready: connection refused") {
		t.Fatalf("table: %v\n%s", err, out)
	}

	// The installer polls the panel's own domain until its certificate is there.
	if out, _, err := run("check", "--dest", "127.0.0.1:1", "--sni", "vpn.example.com", "--json"); err != nil || !strings.Contains(out, `"error":"refused"`) {
		t.Fatalf("check --json: %v %s", err, out)
	}
	if _, _, err := run("check", "--dest", "127.0.0.1:1", "--sni", "vpn.example.com"); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("check: %v", err)
	}

	// The site is checked before anything changes.
	if _, _, err := run("apply", "--all", "--dest", "127.0.0.1:9", "--sni", "www.example.org"); err == nil || !strings.Contains(err.Error(), "does not suit REALITY: an internal address") {
		t.Fatalf("a dead site: %v", err)
	}
	out, errOut, err := run("apply", "--all", "--dest", "203.0.113.20:443", "--sni", "www.example.org", "--force")
	if err != nil || out != "" || !strings.Contains(errOut, "vless-xhttp: www.microsoft.com:443 → 203.0.113.20:443 (www.example.org)") || !strings.Contains(errOut, "vless-vision:") {
		t.Fatalf("apply: %v\nstdout %q\nstderr %s", err, out, errOut)
	}
	now, err := realityTargets(ctx, st, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range now {
		if x.Dest != "203.0.113.20:443" || x.SNI != "www.example.org" {
			t.Fatalf("not applied: %+v", now)
		}
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"apply", "--all", "--dest", "203.0.113.30:443", "--force"}, "--sni"},
		{[]string{"apply", "--inbound", "hysteria2", "--dest", "www.example.org:443", "--force"}, "no REALITY"},
		{[]string{"apply", "--inbound", "nope", "--dest", "www.example.org:443", "--force"}, `"nope"`},
		{[]string{"apply", "--all", "--inbound", "vless-xhttp", "--dest", "www.example.org:443"}, "usage"},
		{[]string{"apply", "--all", "--dest", "www.example.org:443", "--node", "9"}, "no node 9"},
	} {
		if _, _, err := run(c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: %v, want %q", c.args, err, c.want)
		}
	}
}

// The shell looks up a REALITY target given by name as the admin panel does, --force or
// not: the node dials it for every probe of the port, past the rules that fence its users
// in, so a name that leads inside is refused, and so is one that does not resolve.
func TestTargetsApplyLooksTheNameUp(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := domain.Seed(ctx, st, time.Now()); err != nil {
		t.Fatal(err)
	}
	was := resolveTarget
	resolveTarget = func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "inside.example.org":
			return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
		case "shop.example.org":
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		}
		return nil, errors.New("no such host")
	}
	defer func() { resolveTarget = was }()
	run := func(dest string, more ...string) (string, error) {
		var out, errOut bytes.Buffer
		args := append([]string{"apply", "--inbound", "vless-xhttp", "--dest", dest, "--force"}, more...)
		err := targetsCmd(ctx, st, settings.New(st.Q), config.Config{}, args, &out, &errOut)
		return errOut.String(), err
	}

	if _, err := run("inside.example.org:443"); err == nil || !strings.Contains(err.Error(), "inside.example.org leads to this server or a private network") {
		t.Fatalf("a name that leads inside: %v", err)
	}
	if _, err := run("nowhere.example.org:443"); err == nil || !strings.Contains(err.Error(), "nowhere.example.org does not resolve") {
		t.Fatalf("a name that does not resolve: %v", err)
	}
	// An address written out is judged by its text, with no name to tell: the target is named.
	for _, dest := range []string{"10.0.0.5:443", "127.1:443"} {
		if _, err := run(dest, "--sni", "a.example.org"); err == nil || !strings.Contains(err.Error(), "vless-xhttp: "+dest+" leads to this server or a private network") {
			t.Fatalf("%s: %v", dest, err)
		}
	}
	if now, err := realityTargets(ctx, st, 1); err != nil || now[0].Dest != presets.DefaultDest {
		t.Fatalf("a refused site was applied: %+v %v", now, err)
	}
	if errOut, err := run("shop.example.org:443"); err != nil || !strings.Contains(errOut, "→ shop.example.org:443") {
		t.Fatalf("a public site: %v %s", err, errOut)
	}
}

// A site on a node's loopback the node did not judge is no verdict on the site: the shell
// says the node did not answer or is too old, and the installer reads the code apart.
func TestTargetCheckTheNodeDidNotJudge(t *testing.T) {
	for _, c := range []struct {
		err        error
		code, text string
	}{
		{fmt.Errorf("%w: dial tcp: i/o timeout", targets.ErrNodeNoAnswer), "node_no_answer", "the node did not answer"},
		{fmt.Errorf("%w: status 404", targets.ErrNodeTooOld), "node_too_old", "update the node"},
		{targets.ErrPrivateDest, "private", "an internal address"},
	} {
		r := checkResult("127.0.0.1:32767", "b.example.com", scan.Result{}, c.err)
		if r.OK || r.Error != c.code || r.Dest != "127.0.0.1:32767" || !strings.Contains(targetProblem(r), c.text) {
			t.Errorf("%v: %+v, %q", c.err, r, targetProblem(r))
		}
	}
}

// On a panel installed alone the commands whose --node is the panel's own node by default
// say so, and how to go on, instead of "no node 1": with the node unnamed, and named 1 for an
// own node the database has all the same (a backup's), which nothing runs.
func TestDefaultNodeWithoutLocalNode(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := domain.Seed(ctx, st, time.Now()); err != nil {
		t.Fatal(err)
	}
	set, cfg := settings.New(st.Q), config.Config{LocalNodeOff: true}
	before, err := st.Q.ListInbounds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	commands := [][]string{
		{"targets", "scan"},
		{"targets", "check", "--dest", "www.example.org:443"},
		{"targets", "apply", "--dest", "www.example.org:443", "--all", "--force"},
		{"targets", "scan", "--node", "1"},
		{"inbound", "add", "anytls"},
		{"inbound", "set", "vless-xhttp", "--port", "2443"},
	}
	for _, args := range commands {
		var out, errOut bytes.Buffer
		if args[0] == "targets" {
			err = targetsCmd(ctx, st, set, cfg, args[1:], &out, &errOut)
		} else {
			err = inboundCmd(ctx, st, cfg, args[1:], &out, &errOut)
		}
		if !errors.Is(err, errNoLocalNode) || out.Len() != 0 {
			t.Errorf("%v: %v, stdout %q", args, err, out.String())
		}
	}
	if !strings.Contains(errNoLocalNode.Error(), config.AddLocalNodeCommand) {
		t.Errorf("the refusal does not say how to add a node on this server: %v", errNoLocalNode)
	}
	after, err := st.Q.ListInbounds(ctx)
	if err != nil || !reflect.DeepEqual(after, before) {
		t.Errorf("the inbounds changed: %d before, %d after (%v)", len(before), len(after), err)
	}
}
