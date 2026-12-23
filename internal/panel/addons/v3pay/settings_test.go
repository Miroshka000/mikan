package v3pay

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3pay/v3paytest"
	"mikan/internal/panel/addons/v3settings"
)

// The method goes on by the very settings its provider took, and by its word alone.
func TestSwitchOn(t *testing.T) {
	refused := func(code string) func(error) bool {
		return func(err error) bool {
			var r *v3settings.RefusedError
			return errors.As(err, &r) && len(r.Problems) == 1 && r.Problems[0].Code == code
		}
	}
	is := func(want error) func(error) bool { return func(err error) bool { return errors.Is(err, want) } }
	taken := v3paytest.OK(json.RawMessage(`{"ok": true}`))
	for _, tt := range []struct {
		name   string
		answer inbox.Answer
		during string // what changes while the provider is asked
		want   func(error) bool
	}{
		{"taken", taken, "", is(nil)},
		{"refused for good", v3paytest.Fail("bad_credentials", false), "", refused("bad_credentials")},
		{"the provider is away", v3paytest.Fail("provider_unavailable", true), "", is(v3settings.ErrUnverified)},
		{"an answer of no form", v3paytest.OK(json.RawMessage(`{}`)), "", is(v3settings.ErrUnverified)},
		{"saved meanwhile", taken, `UPDATE addon_settings_v3 SET rev = rev + 1`, is(v3auth.ErrSettingsChanged)},
		{"another build meanwhile", taken, `UPDATE addon_grants_v3 SET manifest_sha256 = (SELECT sha256 FROM addon_manifests WHERE ref = 'getmikan/platega')`,
			is(v3auth.ErrSettingsChanged)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld(t)
			w.yookassa()
			v3paytest.Store(t, w.st, v3paytest.Manifest(t, "platega"))
			w.exec(`UPDATE addon_settings_v3 SET enabled = false`)
			v3paytest.Run(t, w.inbox, "yookassa", func(string, json.RawMessage) (inbox.Answer, bool) {
				if tt.during != "" {
					w.exec(tt.during)
				}
				return tt.answer, true
			})
			err := w.pay.Switch(t.Context(), "yookassa", true, 0)
			if !tt.want(err) {
				t.Errorf("switched: %v", err)
			}
			var on bool
			if scanErr := w.st.DB.QueryRowContext(context.Background(), `SELECT enabled FROM addon_settings_v3`).Scan(&on); scanErr != nil || on != (err == nil) {
				t.Errorf("on is %t after %v, %v", on, err, scanErr)
			}
		})
	}
}

// What the manifest says is enough to refuse: the adapter is not asked, and need not run.
func TestSwitchOnNeedsTheWholeMethod(t *testing.T) {
	w := newWorld(t)
	v3paytest.Install(t, w.st, "yookassa")
	var problems *v3settings.ProblemsError
	if err := w.pay.Switch(t.Context(), "yookassa", true, 0); !errors.As(err, &problems) || len(problems.Problems) != 2 ||
		problems.Problems[0].Path != "shop_id" || problems.Problems[1].Secret != "secret_key" {
		t.Errorf("nothing filled in: %v", err)
	}
	a := &adapter{rev: 1, build: &build{}, Method: Method{Currencies: []string{"USD"}}}
	if err := w.pay.checkSaved(t.Context(), a); !errors.Is(err, ErrCurrency) {
		t.Errorf("no rubles: %v", err)
	}
	if err := w.pay.Switch(t.Context(), "nobody", false, 0); !errors.Is(err, ErrNoMethod) {
		t.Errorf("no method: %v", err)
	}
}
