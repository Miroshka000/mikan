//go:build linux && addonsnet

package driver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3host"
	"mikan/test/addons-net/report"
)

// The checks of the panel itself: who gets a session on the listener of the addons and what ends one
// (§4.9, §5). They need the pass with a panel (run.sh --panel).

const (
	// omega is a process of the admin's, on 127.0.0.1.
	omega = "omega"
	// hangPort is a port of here.internet where somebody takes connections and says nothing.
	hangPort = 8443

	// externalStopMax is how long the credentials of a process may last after the button, and
	// consoleStopMax how long the panel may take to hear of a stop on the server's console.
	externalStopMax = time.Second
	consoleStopMax  = 2 * time.Second
	// gatewayMax is how long the panel may take to serve a gateway that was not there: it tries every
	// five seconds.
	gatewayMax = 7 * time.Second
	// hostWait is how long the panel may take to go to a host it is asked for.
	hostWait = 10 * time.Second
)

// realPanel passes over a check where the driver plays the panel.
func realPanel(t *testing.T) *adminPanel {
	t.Helper()
	p, ok := ours.(*adminPanel)
	if !ok {
		t.Skip("the pass without a panel: run.sh --panel makes the other one")
	}
	return p
}

// caller is where an addon asks the panel from, and by what.
type caller struct {
	from      place
	listener  string
	bootstrap string // the file, as that place has it
}

func inside(iid string) caller {
	return caller{addonAt(iid), here.listener(), credentialsPath + "/" + bootstrapFile}
}

// onServer is a program on the server that has the credentials of iid.
func onServer(iid string) caller {
	return caller{place{filepath.Join(here.programs, "probe")}, addrPort("127.0.0.1", here.bridge.ListenPort), filepath.Join(credentialsDir, iid, bootstrapFile)}
}

func (c caller) ask(t *testing.T, path string, args ...string) report.HTTP {
	t.Helper()
	answer := look(t, c.from, append(append([]string{"http"}, args...), "http://"+c.listener+path)...).HTTP
	if answer.Outcome != report.Passed {
		t.Fatalf("%s does not answer %v: %s: %s", c.listener, c.from, answer.Outcome, answer.Error)
	}
	return *answer
}

// bearing asks for something every addon may have.
func (c caller) bearing(t *testing.T, token string, args ...string) report.HTTP {
	t.Helper()
	return c.patient(t, "/api/v1/addon/settings", append([]string{"-header", "Authorization: " + v3auth.AccessScheme + token}, args...)...)
}

// patient asks again after a while when there were too many: a test that waits for something to change
// asks as often as the installation may.
func (c caller) patient(t *testing.T, path string, args ...string) report.HTTP {
	t.Helper()
	for {
		answer := c.ask(t, path, args...)
		wait, err := strconv.Atoi(answer.Header.Get("Retry-After"))
		if answer.Status != http.StatusTooManyRequests || err != nil {
			return answer
		}
		time.Sleep(time.Duration(wait) * time.Second)
	}
}

// handshake asks for a session.
func (c caller) handshake(t *testing.T, args ...string) report.HTTP {
	t.Helper()
	args = append([]string{"-method", http.MethodPost, "-body", `{"sdk":"netstand/1.0.0","addon_api":["3.0"]}`}, args...)
	if !slices.Contains(args, "-header") {
		args = append(args, "-bootstrap", c.bootstrap)
	}
	return c.patient(t, "/api/v1/addon/session", args...)
}

// token is that of a new session of iid's, in the epoch the host tells of.
func (c caller) token(t *testing.T, iid string) string {
	t.Helper()
	answer := c.handshake(t)
	var s session
	if err := json.Unmarshal([]byte(answer.Body), &s); err != nil || answer.Status != http.StatusOK {
		t.Fatalf("the handshake of %s: %d %s", iid, answer.Status, answer.Body)
	}
	in, err := here.install(iid)
	if err != nil {
		t.Fatal(err)
	}
	if s.Addon.IID != iid || s.Addon.Epoch != in.Epoch || len(s.Token) != len(v3auth.AccessPrefix)+v3auth.TokenChars {
		t.Fatalf("the session of %s in epoch %d is %+v", iid, in.Epoch, s.Addon)
	}
	return s.Token
}

func wantRefusal(t *testing.T, what string, answer report.HTTP, status int, code, value string) {
	t.Helper()
	if gotCode, gotValue := readRefusal(answer.Body); answer.Status != status || gotCode != code || gotValue != value {
		t.Errorf("%s: %d %s, want %d %s %s", what, answer.Status, answer.Body, status, code, value)
	}
}

func wantServed(t *testing.T, what string, answer report.HTTP) {
	t.Helper()
	if answer.Status != http.StatusOK {
		t.Errorf("%s: %d %s", what, answer.Status, answer.Body)
	}
}

// withProcess installs omega for as long as the test lasts, with its credentials for root.
func withProcess(t *testing.T, p *adminPanel) caller {
	t.Helper()
	egress := []map[string]any{{"host": inZone("allowed"), "ports": []int{hangPort}}}
	if _, err := p.api.InstallLocal(t.Context(), string(localManifest(omega, egress, map[string]any{"type": "external"})), ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// The test's own context is over by now.
		if err := errors.Join(p.api.Act(context.Background(), omega, "remove", nil), p.applied()); err != nil {
			t.Error(err)
		}
		if _, err := here.install(omega); err == nil {
			t.Errorf("the host still has %s", omega)
		}
		p.forget(omega)
	})
	if err := p.applied(); err != nil {
		t.Fatal(err)
	}
	run(t, "mikan", "addon", "credentials", omega, "--owner", "root")
	return onServer(omega)
}

// The credentials of an addon are good from its own address, whatever else the request says.
func TestPanelKnowsAnAddonByItsAddress(t *testing.T) {
	p := realPanel(t)
	ready(t)
	process := withProcess(t, p)
	token, processToken := inside(alpha).token(t, alpha), process.token(t, omega)
	wantServed(t, "alpha with its token", inside(alpha).bearing(t, token))
	wantServed(t, "the process with its token", process.bearing(t, processToken))

	bootstrap, err := os.ReadFile(onServer(alpha).bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	forwarded := []string{"-header", "X-Forwarded-For: " + addrOf(t, alpha)}
	for name, c := range map[string]caller{"beta": inside(beta), "a program on the server": onServer(omega)} {
		wantRefusal(t, name+" with alpha's token", c.bearing(t, token), http.StatusUnauthorized, "unauthorized", "")
		wantRefusal(t, name+" with alpha's token and address", c.bearing(t, token, forwarded...), http.StatusUnauthorized, "unauthorized", "")
		stolen := append([]string{"-header", "Authorization: " + v3auth.BootstrapScheme + string(bootstrap)}, forwarded...)
		wantRefusal(t, name+" with alpha's bootstrap", c.handshake(t, stolen...), http.StatusUnauthorized, "bootstrap_invalid", "")
	}
	wantRefusal(t, "alpha with the token of the process", inside(alpha).bearing(t, processToken), http.StatusUnauthorized, "unauthorized", "")
}

// A key of the panel's API opens nothing on the addons' listener, and the panel itself with it.
func TestPanelRefusesTheAdminsKey(t *testing.T) {
	p := realPanel(t)
	ready(t)
	key, err := p.newKey()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]caller{"an addon": inside(alpha), "a program on the server": onServer(omega)} {
		wantRefusal(t, name, c.bearing(t, key), http.StatusForbidden, "admin_credential_refused", "")
	}
	if status, err := p.api.WithKey(t.Context(), "/api/v1/settings", key); err != nil || status != http.StatusOK {
		t.Errorf("the panel answers the key %d, %v: the check says nothing", status, err)
	}
}

// New tokens void those before: the session and the bootstrap are of an epoch that is over (§12.2).
func TestPanelAfterARotation(t *testing.T) {
	p := realPanel(t)
	ready(t)
	process := withProcess(t, p)
	for iid, c := range map[string]caller{omega: process, beta: inside(beta)} {
		t.Run(iid, func(t *testing.T) {
			before, err := os.ReadFile(onServer(iid).bootstrap)
			if err != nil {
				t.Fatal(err)
			}
			token := c.token(t, iid)
			run(t, "mikan", "addon", "rotate", iid)
			// The panel looks at the host's files once a second.
			var answer report.HTTP
			if _, ok := until(here.slack*consoleStopMax, func() bool {
				answer = c.bearing(t, token)
				return answer.Status != http.StatusOK
			}); !ok {
				t.Fatal("the token of the epoch before is still good")
			}
			wantRefusal(t, "the token of the epoch before", answer, http.StatusConflict, "epoch_stale", "")
			wantRefusal(t, "the bootstrap of the epoch before", c.handshake(t, "-header", "Authorization: "+v3auth.BootstrapScheme+string(before)),
				http.StatusConflict, "epoch_stale", "")
			wantServed(t, "the new session", c.bearing(t, c.token(t, iid)))
		})
	}
}

// A restart of the panel ends no session, and a new one is to be had after it.
func TestPanelRestart(t *testing.T) {
	p := realPanel(t)
	ready(t)
	process := withProcess(t, p)
	token := inside(alpha).token(t, alpha)
	if err := p.restart(); err != nil {
		t.Fatal(err)
	}
	wantServed(t, "the token from before the restart", inside(alpha).bearing(t, token))
	wantServed(t, "a session after it", inside(alpha).bearing(t, inside(alpha).token(t, alpha)))
	wantServed(t, "a session of the process", process.bearing(t, process.token(t, omega)))
}

// After a boot the panel may be up before the host has made the bridge.
func TestPanelBeforeItsGateway(t *testing.T) {
	p := realPanel(t)
	ready(t)
	process := withProcess(t, p)
	gateway := netip.PrefixFrom(netip.MustParseAddr(here.bridge.Gateway), here.subnet.Bits()).String()
	run(t, "ip", "addr", "del", gateway, "dev", "mikan-addons-v3")
	back := func() { run(t, "ip", "addr", "replace", gateway, "dev", "mikan-addons-v3") }
	t.Cleanup(back)
	if err := p.restart(); err != nil {
		t.Fatal(err)
	}
	wantServed(t, "a process without the bridge", process.bearing(t, process.token(t, omega)))
	back()
	took, ok := until(here.slack*gatewayMax, func() bool { return serves(t, alpha) })
	if !ok {
		t.Fatal("the panel does not serve the gateway")
	}
	t.Logf("the gateway is served after %s", took)
	wantServed(t, "an addon", inside(alpha).bearing(t, inside(alpha).token(t, alpha)))
}

// serves says whether the panel's listener takes a connection of iid's now.
func serves(t *testing.T, iid string) bool {
	t.Helper()
	return look(t, addonAt(iid), "tcp", "-timeout", "500ms", here.listener()).Reach[0].Outcome == report.Passed
}

// The connections of the server's own programs are counted by the panel alone: the firewall lets
// them be.
func TestPanelCountsTheConnectionsOfTheServer(t *testing.T) {
	p := realPanel(t)
	ready(t)
	process := withProcess(t, p)
	open := make([]net.Conn, egress.GatewayConnsPerAddress)
	for i := range open {
		conn, err := net.Dial("tcp", process.listener)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		open[i] = conn
	}
	answers := func() bool {
		conn, err := net.Dial("tcp", process.listener)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = conn.Write([]byte("GET / HTTP/1.1\r\nHost: " + process.listener + "\r\nConnection: close\r\n\r\n")) // it may be closed already
		_, err = bufio.NewReader(conn).ReadString('\n')
		return err == nil
	}
	if answers() {
		t.Errorf("connection %d is served", len(open)+1)
	}
	open[0].Close()
	if _, ok := until(time.Second, answers); !ok {
		t.Error("the place of a connection that ended is not given on")
	}
}

// The button, while an update holds the lock of the server: the panel's part of a stop waits for
// nobody.
func TestPanelStopButton(t *testing.T) {
	p := realPanel(t)
	ready(t)
	process := withProcess(t, p)
	token := process.token(t, omega)
	addr := addrOf(t, gamma)
	release := holdLock(t)

	began := time.Now()
	for _, iid := range []string{omega, gamma} {
		if err := p.stop(iid); err != nil {
			t.Fatal(err)
		}
	}
	var answer report.HTTP
	took, ok := until(here.slack*externalStopMax, func() bool {
		answer = process.bearing(t, token)
		return answer.Status == http.StatusUnauthorized
	})
	if !ok {
		t.Errorf("the token of the process is good for more than %s: %d %s", took, answer.Status, answer.Body)
	}
	t.Logf("the token of the process is void after %s", took)
	wantRefusal(t, "a handshake of the process", process.handshake(t), http.StatusForbidden, "grant_suspended", string(v3auth.SuspendEmergencyStop))
	if _, ok := until(here.slack*dropMax-time.Since(began), func() bool { return isDropped(addr) }); !ok {
		t.Error("the container is not cut off")
	}
	for _, iid := range []string{omega, gamma} {
		wantSuspended(t, p, iid)
	}
	release()
	if err := p.close(); err != nil {
		t.Errorf("the panel answers the stops with %v", err)
	}
	if mark := markOf(t, gamma); mark.By != v3host.StoppedByPanel || mark.Req == "" {
		t.Errorf("the mark is %+v", mark)
	}
}

func wantSuspended(t *testing.T, p *adminPanel, iid string) {
	t.Helper()
	card, err := p.api.Card(t.Context(), iid)
	if err != nil {
		t.Fatal(err)
	}
	if card.State != "suspended" || card.Grant == nil || card.Grant.State != string(v3auth.GrantSuspended) || card.Grant.Reason != string(v3auth.SuspendEmergencyStop) {
		t.Errorf("%s is %s with the grant %+v", iid, card.State, card.Grant)
	}
}

// The unit by which the panel wakes its host goes on after more wake-ups than systemd lets a unit start in
// ten seconds by itself. A directory is no request, so a run takes it away and is over in no time.
func TestPanelWakesItsHostInARow(t *testing.T) {
	p := realPanel(t)
	needs(t, systemd)
	ready(t)
	oftenerThanAllowed(t, "mikan-update-request", filepath.Join(here.root, "data/panel/update/request"), func(request string) error {
		if err := os.Mkdir(request, 0o700); !errors.Is(err, fs.ErrExist) {
			return err
		}
		return nil // the panel has woken it just now
	})
	withProcess(t, p) // the panel's own word gets through after that
}

// A stop on the server's console: the panel hears of it from the host, suspends the grant, and ends
// the request it is making for the addon.
func TestPanelHearsOfAStopOnTheConsole(t *testing.T) {
	p := realPanel(t)
	ready(t)
	process := withProcess(t, p)
	token := process.token(t, omega)
	taken := silentHost(t, netip.AddrPortFrom(here.internet, hangPort).String())
	fetch := begin(t, process.from, "http", "-timeout", "60s", "-method", http.MethodPost, "-header", "Authorization: "+v3auth.AccessScheme+token,
		"-body", `{"method":"GET","url":"https://`+inZone("allowed")+":"+strconv.Itoa(hangPort)+`/","timeout_ms":30000}`,
		"http://"+process.listener+"/api/v1/addon/net/fetch")
	defer fetch.stop()
	defer func() {
		if last, there := fetch.next(t); t.Failed() && there {
			t.Logf("the request was answered with %+v", last.HTTP)
		}
	}()
	taken()

	for _, iid := range []string{omega, gamma} {
		run(t, "mikan", "addon", "stop", iid)
		took, ok := until(here.slack*consoleStopMax, func() bool {
			card, err := p.api.Card(t.Context(), iid)
			return err == nil && card.Grant != nil && card.Grant.State == string(v3auth.GrantSuspended)
		})
		if !ok {
			t.Errorf("the grant of %s is not suspended after %s", iid, took)
		}
		wantSuspended(t, p, iid)
	}
	answer, there := fetch.next(t)
	if !there {
		t.Fatal("the request has no answer")
	}
	wantRefusal(t, "the request the panel was making", *answer.HTTP, http.StatusForbidden, "grant_suspended", "")
	if took := time.Duration(answer.HTTP.TookMS) * time.Millisecond; took > 25*time.Second {
		t.Errorf("the request has ended by itself, after %s", took)
	}
}

// silentHost is a host of the internet that takes connections at addr and says nothing on them. taken
// waits for the first.
func silentHost(t *testing.T, addr string) (taken func()) {
	t.Helper()
	host := begin(t, onInternet(), "listen", "-silent", "-tcp", addr)
	t.Cleanup(host.stop)
	next := func(event string) {
		t.Helper()
		line, err := host.out.ReadBytes('\n')
		var a report.Arrival
		if err == nil {
			err = json.Unmarshal(line, &a)
		}
		if err != nil || a.Event != event {
			t.Fatalf("the silent host says %q, want %s: %v", line, event, err)
		}
	}
	next(report.EventListen)
	return func() {
		t.Helper()
		// Nobody comes: the end of the host is the end of its lines.
		defer time.AfterFunc(here.slack*hostWait, func() { _ = host.cmd.Process.Kill() }).Stop()
		next(report.EventOpen)
	}
}
