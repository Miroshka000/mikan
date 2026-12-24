//go:build linux && addonssdk

package driver

import (
	"strings"
	"testing"
	"time"

	"mikan/test/addons-net/panelapi"
)

// An application that knows nothing of the SDK (relayapp) works behind the relay: it judges the form, reads
// what was saved, and gives a new subscription its days. It fails every event once, after it has given
// them, and the keys the relay makes keep the panel from giving them twice.
func TestRelay(t *testing.T) {
	const days = 4
	iid := approve(t, panelapi.Approval{Manifest: built(t, "relayapp", "local/relay-app")})
	if c := awaitRunning(t, iid); !strings.HasPrefix(c.Health.SDK, "relay/") {
		t.Errorf("the addon says it is %q", c.Health.SDK)
	}
	_, err := saves(t, iid, map[string]any{"days": 13}, nil)
	wantField(t, "days the application does not take", err, "days", "addon_problem")
	if verified, err := saves(t, iid, map[string]any{"days": days}, nil); err != nil || verified != "ok" {
		t.Fatalf("the settings are saved as %q, %v", verified, err)
	}

	began := time.Now()
	user, _ := newUser(t)
	done := func() bool { return strings.Contains(run(t, "docker", "logs", containerOf(iid)), " has its days") }
	if !until(noticeWait, done) {
		t.Fatalf("the application is not done with the event:\n%s", run(t, "docker", "logs", containerOf(iid)))
	}
	got := expiry(t, user)
	if early, late := began.AddDate(0, 0, termDays+days).Add(-time.Minute), time.Now().AddDate(0, 0, termDays+days).Add(time.Minute); got.Before(early) || got.After(late) {
		t.Errorf("the subscription ends %v, want %d days from %v", got, termDays+days, began)
	}
}
