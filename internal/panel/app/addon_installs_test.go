package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/api"
)

// ownBotPath is own-bot in the admin's API.
const ownBotPath = "/" + adminPath + "/api/v1/addon-installs/own-bot"

// signIn is the admin at work with own-bot, the workers of addons v3 running.
func (a *hostedAddon) signIn() {
	a.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() {
		defer close(over)
		runAll(ctx, a.p.addonV3Workers...)
	}()
	a.t.Cleanup(func() {
		cancel()
		<-over
	})
	if resp, _ := a.login(password, ""); resp.StatusCode != http.StatusOK {
		a.t.Fatal("login")
	}
}

// acted is what an action of the admin on own-bot came to.
type acted struct {
	status int
	result api.AddonActionResult
	body   string
	err    error
}

// act is the action by the admin's session. It fails no test itself: it may run beside one.
func (a *hostedAddon) act(action string) (got acted) {
	req, err := http.NewRequest(http.MethodPost, a.ts.URL+ownBotPath+"/"+action, http.NoBody)
	if err != nil {
		return acted{err: err}
	}
	req.Header.Set("X-CSRF-Token", a.csrf)
	resp, err := a.client.Do(req)
	if err != nil {
		return acted{err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	got = acted{status: resp.StatusCode, body: string(body), err: err}
	if err == nil && got.status == http.StatusOK {
		got.err = json.Unmarshal(body, &got.result)
	}
	return got
}

// The admin's API reaches the host (§4.9, §11.4): a stop waits until the host tells that it holds the
// addon stopped, and a start asks it to run the addon again and to take that mark off. The card says how
// the last build the host was asked for went.
func TestAdminStopsAndStartsAnAddon(t *testing.T) {
	a := newHostedAddon(t, true)
	a.signIn()
	answer := make(chan acted, 1)
	go func() { answer <- a.act("stop") }()
	request := hears(a, v3host.StopDir+"/own-bot", func(r v3host.StopRequest) bool { return r.ID != "" })
	a.says(v3host.StopsFile, fmt.Sprintf(`{"format": 1, "stops": {"own-bot": {"id": %q, "by": "panel", "at": %d, "nft": false, "container": false, "req": %q, "req_at": %d}}}`,
		request.ID, request.At, request.ID, request.At))
	if got := <-answer; got.err != nil || got.status != http.StatusOK || got.result.State != "stopped" || len(got.result.Warnings) != 0 {
		t.Fatalf("stop: %+v", got)
	}
	a.wantHandshake(1, http.StatusUnauthorized, "bootstrap_invalid")
	if got := a.act("start"); got.err != nil || got.status != http.StatusOK || got.result.State != "installing" {
		t.Fatalf("start: %+v", got)
	}
	hears(a, v3host.WantFile, func(w v3host.Want) bool {
		in := w.Installs["own-bot"]
		return in.Run && in.Lift == request.ID
	})
	resp, body := a.do(http.MethodGet, ownBotPath, nil, nil)
	var card api.AddonInstallView
	if err := json.Unmarshal(body, &card); resp.StatusCode != http.StatusOK || err != nil || card.State != "installing" || card.Grant == nil {
		t.Fatalf("the card: %d %s", resp.StatusCode, body)
	}
}

// The host learns at once that the admin took bot:holder away: the build is to run without the bot's
// token (host.yaml, want_v3), not to keep it until the panel looks at the grants by itself.
func TestHostHearsOfAHolderNoMore(t *testing.T) {
	a := newHostedAddon(t, true)
	if _, err := a.st.DB.ExecContext(context.Background(), `UPDATE addon_grants_v3 SET permissions = '{"bot:holder": {}, "users:read": {"objects": ["all"]}}'`); err != nil {
		t.Fatal(err)
	}
	a.signIn()
	hears(a, v3host.WantFile, func(w v3host.Want) bool { return w.Installs["own-bot"].Holder })
	resp, body := a.do(http.MethodPatch, ownBotPath+"/grant", map[string]any{"rev": 1, "take": []string{"bot:holder"}}, map[string]string{"X-CSRF-Token": a.csrf})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("take: %d %s", resp.StatusCode, body)
	}
	hears(a, v3host.WantFile, func(w v3host.Want) bool {
		in, there := w.Installs["own-bot"]
		return there && in.Run && !in.Holder
	})
}

// A host without addons v3 takes no start, and the addon stays stopped (§14.4); on a panel where they
// are off nothing starts at all, while what is installed can be read and stopped.
func TestAdminStartsNoAddonWithoutItsHost(t *testing.T) {
	a := newHostedAddon(t, true)
	a.says("state.json", `{"adapters": {}, "host_features": [], "installs": {}}`)
	a.signIn()
	a.p.addonReader.Refresh()
	exec := func(q string) {
		t.Helper()
		if _, err := a.st.DB.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE addon_installs SET state = 'stopped', state_reason = 'admin'`)
	if got := a.act("start"); got.status != http.StatusConflict || !strings.Contains(got.body, "host_outdated") || !strings.Contains(got.body, "addons-v3") {
		t.Errorf("start: %+v", got)
	}
	var state string
	if err := a.st.DB.QueryRowContext(context.Background(), `SELECT state FROM addon_installs`).Scan(&state); err != nil || state != "stopped" {
		t.Errorf("the addon is %s, %v", state, err)
	}

	off := newHostedAddon(t, false)
	off.signIn()
	if got := off.act("stop"); got.status != http.StatusOK || got.result.State != "stopped" || len(got.result.Warnings) != 0 {
		t.Errorf("stop where addons v3 are off: %+v", got)
	}
	if got := off.act("start"); got.status != http.StatusConflict || !strings.Contains(got.body, "addons_v3_off") {
		t.Errorf("start where addons v3 are off: %+v", got)
	}
}
