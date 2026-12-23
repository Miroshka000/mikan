package v3settings

import (
	"errors"
	"slices"
	"testing"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

const hostFields = daysField + "," + crmField + `,
	"smtp": {"type": "string", "format": "host", "x-mikan-egress": true, "x-mikan-egress-ports": [465], "title": {"en": "SMTP"}},
	"menu": {"type": "array", "items": {"type": "string", "format": "url"}, "x-mikan-links": true, "title": {"en": "Menu"}},
	"plain": {"type": "string", "format": "url", "title": {"en": "Plain"}}`

// waiting are the hosts err says wait for the admin's approval, as field:host in their order.
func waiting(t *testing.T, err error) []string {
	t.Helper()
	var hosts *HostsError
	if !errors.As(err, &hosts) {
		t.Fatalf("got %v, want hosts to approve", err)
	}
	out := make([]string, len(hosts.Hosts))
	for i, h := range hosts.Hosts {
		out[i] = h.Field + ":" + h.Host
	}
	return out
}

// A host the installation had not opens once the admin approved it by its name (§3.3): until then
// nothing is saved, and the addon has not heard of it. The approval is a raise of the grant, under a
// rev of its own and by the admin, and the settings are of that rev. A host that is there already
// takes none, and one taken away and entered again takes a new one.
func TestNewHostsTakeTheAdminsApproval(t *testing.T) {
	w := newWorld(t, hostFields)
	const values = `{"crm": "CRM.acme.dev", "smtp": "mail.acme.dev", "menu": ["https://acme.dev/a", "https://acme.dev/b", "https://shop.acme.dev"], "plain": "http://other.dev"}`
	if got := waiting(t, func() error { _, err := w.save(values, true); return err }()); !slices.Equal(got, []string{"crm:crm.acme.dev", "menu:acme.dev", "menu:shop.acme.dev", "smtp:mail.acme.dev"}) {
		t.Fatalf("to approve %q", got)
	}
	if _, err := w.save(values, false, "crm.acme.dev", "acme.dev", "shop.acme.dev", "acme.dev:443", "MAIL.acme.dev"); !slices.Equal(waiting(t, err), []string{"smtp:mail.acme.dev"}) {
		t.Fatalf("with some approved: %v", err)
	}
	if len(w.addon.offered) != 0 || w.grantRev() != 7 || w.read().Saved.Rev != 0 {
		t.Fatalf("before the approval: offered %q, grant rev %d", w.addon.offered, w.grantRev())
	}
	all := []string{"crm.acme.dev", "acme.dev", "shop.acme.dev", "mail.acme.dev"}
	if saved := w.mustSave(values, all...); saved.GrantRev != 8 || w.grantRev() != 8 || w.count(`SELECT approved_by FROM addon_grants_v3`) != owner {
		t.Fatalf("approved: %+v, grant rev %d", saved, w.grantRev())
	}

	// Of the hosts there are, in another order and beside another value, none is new.
	if saved := w.mustSave(`{"days": 3, "crm": "crm.acme.dev.", "menu": ["https://shop.acme.dev/x"]}`); saved.GrantRev != 8 || w.grantRev() != 8 {
		t.Errorf("a save that opens nothing: %+v, grant rev %d", saved, w.grantRev())
	}
	if _, err := w.save(`{"smtp": "mail.acme.dev"}`, false); !slices.Equal(waiting(t, err), []string{"smtp:mail.acme.dev"}) {
		t.Errorf("a host entered again: %v", err)
	}
}

// A host that is open in one way opens anew in another: on a port it was not open on, or to the links
// of the bot's messages (§4.8).
func TestAHostOpensInEachWayAnew(t *testing.T) {
	w := newWorld(t, hostFields)
	w.mustSave(`{"crm": "acme.dev"}`, "acme.dev")
	for values, want := range map[string]string{
		`{"crm": "acme.dev", "smtp": "acme.dev"}`:           "smtp:acme.dev",
		`{"crm": "acme.dev", "menu": ["https://acme.dev"]}`: "menu:acme.dev",
	} {
		if _, err := w.save(values, false); !slices.Equal(waiting(t, err), []string{want}) {
			t.Errorf("%s: %v, want %s to approve", values, err, want)
		}
	}
}

// The admin confirms a host at the level of the whole grant it is a way out for (K4, §4.8): never
// below sens, and critical beside critical scopes, for which the caller asks his password. The form
// says the level before he enters one.
func TestHostsAreConfirmedAtTheGrantsLevel(t *testing.T) {
	w := newWorld(t, hostFields)
	for permissions, want := range map[string]spec.Danger{reading: spec.DangerSens, moderating: spec.DangerCrit} {
		w.permissions(v3auth.SlotCurrent, permissions)
		c, err := w.propose(`{"crm": "crm.acme.dev"}`, "crm.acme.dev")
		if err != nil || c.Danger != want || w.read().HostDanger != want {
			t.Errorf("%s: %+v, %v, the form says %s, want %s", permissions, c, err, w.read().HostDanger, want)
		}
		if c, err := w.propose(`{"days": 3, "plain": "https://crm.acme.dev"}`); err != nil || c.Danger != 0 {
			t.Errorf("%s, no host: %+v, %v", permissions, c, err)
		}
	}
	// A grant with a scope the panel does not know opens nothing more; the form is there all the same.
	w.permissions(v3auth.SlotCurrent, `{"users:frobnicate": {"objects": [], "fields": []}}`)
	var refused *spec.InstallError
	if _, err := w.propose(`{"crm": "crm.acme.dev"}`, "crm.acme.dev"); !errors.As(err, &refused) || refused.Code != spec.CodeTierDenied {
		t.Errorf("a grant the panel cannot assess: %v", err)
	}
	if view := w.read(); view.HostDanger != spec.DangerCrit {
		t.Errorf("the form says %s", view.HostDanger)
	}
	w.mustSave(`{"days": 3}`)
}

// An approved update takes over without asking again, so a host its form opens and the one in force
// does not is approved as it is saved, at the level of the grant it opens for (§4.8, §11.5).
func TestHostsOfAnApprovedUpdate(t *testing.T) {
	w := newWorld(t, `"site": {"type": "string", "format": "url", "title": {"en": "Site"}}`)
	w.mustSave(`{"site": "https://acme.dev"}`)
	w.slot(v3auth.SlotNext, "1.5.0", w.manifest("1.5.0", formOf(`"site": {"type": "string", "format": "url", "x-mikan-egress": true, "title": {"en": "Site"}}`)), 8)
	w.permissions(v3auth.SlotNext, moderating)
	if got := w.read().HostDanger; got != spec.DangerCrit {
		t.Errorf("the form says %s", got)
	}
	// What was there as the update was approved the admin saw in its window.
	if saved := w.mustSave(`{"site": "https://acme.dev/en"}`); saved.GrantRev != 7 {
		t.Errorf("a host of the window: %+v", saved)
	}
	if _, err := w.save(`{"site": "https://crm.dev"}`, false); !slices.Equal(waiting(t, err), []string{"site:crm.dev"}) {
		t.Errorf("a new one: %v", err)
	}
	c, err := w.propose(`{"site": "https://crm.dev"}`, "crm.dev")
	if err != nil || c.Danger != spec.DangerCrit {
		t.Fatalf("approved: %+v, %v", c, err)
	}
	if saved := w.mustSave(`{"site": "https://crm.dev"}`, "crm.dev"); saved.GrantRev != 9 {
		t.Errorf("saved %+v, want the rev past both slots'", saved)
	}
	// One that is revoked takes over no more, so nothing goes by its form.
	w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'revoked', suspended_at = 1 WHERE slot = 'next'`)
	if saved := w.mustSave(`{"site": "https://other.dev"}`); saved.GrantRev != 9 {
		t.Errorf("beside a revoked update: %+v", saved)
	}
}

// Of a grant approved in the owner's developer mode the mode is the approval's as well (§2.8): once it
// is over, or by an admin whose mode is off, no host opens, and what opens none is saved.
func TestHostsOfADevModeGrant(t *testing.T) {
	w := newWorld(t, hostFields)
	w.exec(`UPDATE addon_grants_v3 SET dev_until = $1, approved_by = $2`, start.Unix()+60, owner)
	if _, err := w.save(`{"crm": "crm.acme.dev"}`, false, "crm.acme.dev"); !errors.Is(err, v3auth.ErrDevModeOff) {
		t.Errorf("the admin's mode is off: %v", err)
	}
	w.exec(`UPDATE addon_grants_v3 SET dev_until = $1`, start.Unix())
	var suspended *v3auth.SuspendedError
	if _, err := w.save(`{"crm": "crm.acme.dev"}`, false, "crm.acme.dev"); !errors.As(err, &suspended) || suspended.Reason != v3auth.SuspendDevMode {
		t.Errorf("the grant's mode is over: %v", err)
	}
	if w.read().Saved.Rev != 0 {
		t.Error("the values are saved without their host")
	}
	w.mustSave(`{"days": 3}`)
}
