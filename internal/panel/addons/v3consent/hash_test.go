package v3consent

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust/v3trusttest"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

func sumOf(t *testing.T, in WindowInput) string {
	t.Helper()
	sum := build(t, in).ConsentSHA256
	if len(sum) != 64 || strings.Trim(sum, "0123456789abcdef") != "" {
		t.Fatalf("consent_sha256 %q", sum)
	}
	return sum
}

// The hash is over what the admin approves, not over the words he reads it in, nor over the order
// a request writes his choices in.
func TestConsentHashHoldsStill(t *testing.T) {
	const choices = `{"denied": [], "contacts_window_days": 30, "scopes": {
		"users:read": {"objects": "segment", "segment": {"tariffs": [1, 2], "tags": ["a", "b"]}},
		"users:create": {"lists": {"tariffs": [1, 5]}},
		"catalog:write": {"ranges": {"price_per_30d_bounds": {"RUB": {"min": 1, "max": 2}, "XTR": {"min": 3, "max": 4}}}}}}`
	const reordered = `{"scopes": {
		"catalog:write": {"ranges": {"price_per_30d_bounds": {"XTR": {"max": 4, "min": 3}, "RUB": {"max": 2, "min": 1}}}},
		"users:create": {"lists": {"tariffs": [5, 1, 5]}},
		"users:read": {"segment": {"tags": ["b", "a", "b "], "tariffs": [2, 1]}, "objects": "segment"}},
		"contacts_window_days": 30, "denied": []}`
	in := choosing(t, lookAtWide(t), choices)
	want := sumOf(t, in)
	if got := sumOf(t, choosing(t, in, reordered)); got != want {
		t.Errorf("another order of the choices: %s, want %s", got, want)
	}
	ru, err := Build(in, spec.LangRu)
	if err != nil {
		t.Fatal(err)
	}
	if ru.ConsentSHA256 != want {
		t.Errorf("in Russian: %s, want %s", ru.ConsentSHA256, want)
	}
	if got := sumOf(t, choosing(t, in, strings.Replace(choices, `"denied": [], `, "", 1))); got != want {
		t.Errorf("a choice left out and the same one made: %s, want %s", got, want)
	}
	if got := sumOf(t, choosing(t, in, strings.Replace(choices, `"users:create": {`, `"users:create": {"fields": [], `, 1))); got != want {
		t.Errorf("no field class of a scope that asks none: %s, want %s", got, want)
	}
	in.KVLimitMiB, in.Tariffs = 0, append(in.Tariffs, ConsentOption{ID: 9, Name: "New"})
	if got := sumOf(t, in); got != want {
		t.Errorf("what the window offers besides: %s, want %s", got, want)
	}
	in.Previous = []Previous{{IID: "shop", Protocol: 2, Proof: ProofRegistry, Rights: []PreviousRight{{Right: "kv", Was: spec.Text{Ru: "Хранить", En: "Keep"}}}}}
	want = sumOf(t, in)
	in.Previous[0].KVBytes, in.Previous[0].GrantKeys = 5, 1
	if ru, err = Build(in, spec.LangRu); err != nil || ru.ConsentSHA256 != want {
		t.Errorf("the data grew, in Russian: %s %v, want %s", ru.ConsentSHA256, err, want)
	}
}

// Whatever the admin approves changes the hash (Р8).
func TestConsentHashFollowsWhatIsApproved(t *testing.T) {
	choice := func(choices string) func(*testing.T, *WindowInput) {
		return func(t *testing.T, in *WindowInput) { *in = choosing(t, *in, choices) }
	}
	changes := map[string]func(*testing.T, *WindowInput){
		"another digest":   func(_ *testing.T, in *WindowInput) { in.Version.Digest = "sha256:" + strings.Repeat("cd", 32) },
		"another manifest": func(_ *testing.T, in *WindowInput) { in.Version.ManifestSHA256 = strings.Repeat("ef", 32) },
		"another version":  func(_ *testing.T, in *WindowInput) { in.Version.Version = "1.0.1" },
		"another key": func(_ *testing.T, in *WindowInput) {
			in.Version.PublisherFP = v3trusttest.Fingerprint(v3trusttest.Key("other"))
		},
		"another tier": func(_ *testing.T, in *WindowInput) {
			in.Version.Tier = "verified"
			in.Version.Manifest.Source = fixtureSource()
		},
		"another origin":           func(_ *testing.T, in *WindowInput) { in.Version.Kind = v3auth.SourceThirdParty },
		"another source":           func(_ *testing.T, in *WindowInput) { in.Version.SourceID = 7 },
		"another commit":           func(_ *testing.T, in *WindowInput) { in.Version.Source = fixtureSource() },
		"data it may get":          func(_ *testing.T, in *WindowInput) { in.Previous = []Previous{{IID: "shop"}} },
		"a selector":               choice(`{"scopes": {"users:read": {"objects": "own"}}}`),
		"a segment":                choice(`{"scopes": {"users:read": {"objects": "segment", "segment": {"tariffs": [1]}}}}`),
		"another segment":          choice(`{"scopes": {"users:read": {"objects": "segment", "segment": {"tariffs": [2]}}}}`),
		"the same in another list": choice(`{"scopes": {"users:read": {"objects": "segment", "segment": {"groups": [1]}}}}`),
		"a field class":            choice(`{"scopes": {"users:read": {"fields": []}}}`),
		"a limit":                  choice(`{"scopes": {"users:grant": {"limits": {"days_per_day": 299}}}}`),
		"a list":                   choice(`{"scopes": {"users:create": {"lists": {"tariffs": [1]}}}}`),
		"a range":                  choice(`{"scopes": {"catalog:write": {"ranges": {"price_per_30d_bounds": {"RUB": {"min": 1, "max": 2}}}}}}`),
		"another range":            choice(`{"scopes": {"catalog:write": {"ranges": {"price_per_30d_bounds": {"RUB": {"min": 1, "max": 3}}}}}}`),
		"the range of another":     choice(`{"scopes": {"catalog:write": {"ranges": {"package_price_per_gib_bounds": {"RUB": {"min": 1, "max": 2}}}}}}`),
		"a scope denied":           choice(`{"denied": ["users:moderate"]}`),
		"the contacts window":      choice(`{"contacts_window_days": 30}`),
		"a host": func(t *testing.T, in *WindowInput) {
			sha := in.Version.ManifestSHA256
			in.Version = verified(t, v3auth.SourceRegistry, wide(t).with(t, `"egress": [{"host": "api.acme.dev"}]`))
			in.Version.ManifestSHA256 = sha
		},
		"a build of this server": func(_ *testing.T, in *WindowInput) { in.Build = &ConsentBuild{From: []string{"FROM scratch"}} },
		"another build":          func(_ *testing.T, in *WindowInput) { in.Build = &ConsentBuild{From: []string{"FROM acme/base"}} },
		"a contribution": func(t *testing.T, in *WindowInput) {
			sha := in.Version.ManifestSHA256
			in.Version = verified(t, v3auth.SourceRegistry, wide(t).with(t, `"contributes": {"bot": {"links": ["acme.dev"]}}`))
			in.Version.ManifestSHA256 = sha
		},
	}
	seen := map[string]string{sumOf(t, lookAtWide(t)): "as it came"}
	for name, change := range changes {
		in := lookAtWide(t)
		change(t, &in)
		sum := sumOf(t, in)
		if other, met := seen[sum]; met {
			t.Errorf("%s: the hash of %s", name, other)
		}
		seen[sum] = name
	}
}

// The window over an installation is of its grant and its settings as they are now: another rev or
// another host is another window (Р8).
func TestConsentHashFollowsTheInstallation(t *testing.T) {
	d := asking(t, "catalog:read").with(t, `"settings": {"type": "object", "properties": {"crm": {"type": "string", "format": "host", "x-mikan-egress": true, "title": {"en": "CRM"}}}}`)
	in := update(t, v3auth.SourceRegistry, installed(t, v3auth.SourceRegistry, d, ""), d)
	was := sumOf(t, in)
	if was == sumOf(t, lookAt(t, v3auth.SourceRegistry, d)) {
		t.Error("an update has the hash of an install")
	}
	in.Installed.Grant.Rev++
	rev := sumOf(t, in)
	in.Installed.Settings = map[string]any{"crm": "crm.example.com"}
	host := sumOf(t, in)
	in.Installed.Settings = map[string]any{"crm": "evil.example.com"}
	other := sumOf(t, in)
	// What the version brings anew is part of what is approved, whatever the rev says.
	delete(in.Installed.Grant.Permissions, "catalog:read")
	if anew := sumOf(t, in); was == rev || rev == host || host == other || other == anew {
		t.Errorf("rev, a host, another one, a scope anew: %s, %s, %s, %s, %s", was, rev, host, other, anew)
	}
}

// A stop leaves the rev as it is, and an approval lifts it: a window seen before the stop of either slot
// is another one, and the one after it says that the approval brings the addon back.
func TestConsentHashFollowsASuspension(t *testing.T) {
	d := asking(t, "catalog:read")
	in := update(t, v3auth.SourceRegistry, installed(t, v3auth.SourceRegistry, d, ""), d)
	next := in.Installed.Grant
	next.Slot = v3auth.SlotNext
	in.Installed.Next = &next
	suspend := func(g *v3auth.GrantRecord, reason v3auth.SuspendReason, at int64) func() {
		return func() { g.State, g.Reason, g.SuspendedAt = v3auth.GrantSuspended, reason, time.Unix(at, 0) }
	}
	current := &in.Installed.Grant
	seen := map[string]string{sumOf(t, in): "running"}
	for _, c := range []struct {
		name  string
		stop  func()
		shown v3auth.SuspendReason
	}{
		{"the update alone", suspend(&next, v3auth.SuspendRevoked, 10), ""},
		{"the build in force too", suspend(current, v3auth.SuspendDevMode, 20), v3auth.SuspendDevMode},
		{"the update stopped by the admin", suspend(&next, v3auth.SuspendEmergencyStop, 30), v3auth.SuspendEmergencyStop},
		{"stopped again later", suspend(current, v3auth.SuspendEmergencyStop, 40), v3auth.SuspendEmergencyStop},
	} {
		c.stop()
		w := build(t, in)
		if other, met := seen[w.ConsentSHA256]; met {
			t.Errorf("%s: the hash of %s", c.name, other)
		}
		seen[w.ConsentSHA256] = c.name
		if shown := w.Suspended; (shown == nil) != (c.shown == "") || shown != nil && shown.Reason != string(c.shown) {
			t.Errorf("%s: the window says %+v, want %q", c.name, shown, c.shown)
		}
	}
}

// The end of the developer mode the store writes itself (v3store.Grants.Approve), so a mode
// extended while the admin reads is the same window.
func TestConsentHashLeavesTheEndOfTheDeveloperMode(t *testing.T) {
	d := tool(v3auth.SourceLocal)
	d["permissions"] = []doc{{"scope": "users.link:read", "why": doc{"en": "To send links"}}}
	in := lookAt(t, v3auth.SourceLocal, d)
	in.DevUntil = time.Unix(1_800_000_000, 0)
	sum := sumOf(t, in)
	in.DevUntil = in.DevUntil.Add(time.Hour)
	if got := sumOf(t, in); got != sum {
		t.Errorf("a longer mode: %s, want %s", got, sum)
	}
}

// Every field of what a consent covers counts in the hash, the ones to come too: a right the hash
// leaves out would change between the window and the approval unseen.
func TestConsentHashCoversTheWholeGrant(t *testing.T) {
	form := consentForm{Grant: spec.Grant{
		Permissions: []spec.Permission{{Scope: "users:read", Lists: map[string][]int64{"tariffs": {1}}, Limits: map[string]int64{"rps": 1},
			Ranges: map[string][]spec.PriceRange{"price": {{Currency: "RUB"}}}, Segment: spec.Segment{Annotations: map[string]string{"x.a": "1"}}}},
		Egress: []spec.EgressRule{{}}, Secrets: []spec.Secret{{}}, Inactive: []spec.Inactive{{}}, SettingsPorts: map[string][]int{"crm": {443}}},
		Opened: []manifest.OpenedHost{{}}, Diff: changes{GrantDiff: spec.GrantDiff{Added: []spec.DiffEntry{{}}}, Withheld: []spec.DiffEntry{{}}},
		Suspended: []suspension{{}},
	}
	was, err := form.sum()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	eachLeaf(reflect.ValueOf(&form).Elem(), "form", func(path string, v reflect.Value) {
		before := reflect.ValueOf(v.Interface())
		change(v)
		if now, err := form.sum(); err != nil || now == was {
			t.Errorf("%s changed and the hash did not: %v", path, err)
		}
		v.Set(before)
		n++
	})
	if now, _ := form.sum(); now != was || n < 50 {
		t.Errorf("%d fields met, the hash %s became %s", n, was, now)
	}
}

// eachLeaf calls visit for every field below v that holds no other, and for each slice and map
// whole as well.
func eachLeaf(v reflect.Value, path string, visit func(string, reflect.Value)) {
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			eachLeaf(v.Field(i), path+"."+v.Type().Field(i).Name, visit)
		}
	case reflect.Slice:
		visit(path, v)
		for i := range v.Len() {
			eachLeaf(v.Index(i), path+"[]", visit)
		}
	case reflect.Pointer:
		visit(path, v)
	default:
		visit(path, v)
	}
}

// change gives v another value.
func change(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		v.SetString(v.String() + "x")
	case reflect.Bool:
		v.SetBool(!v.Bool())
	case reflect.Int, reflect.Int64:
		v.SetInt(v.Int() + 1)
	case reflect.Float64:
		v.SetFloat(v.Float() + 1)
	case reflect.Slice:
		v.Set(reflect.Append(v, reflect.New(v.Type().Elem()).Elem()))
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(reflect.ValueOf("another").Convert(v.Type().Key()), reflect.New(v.Type().Elem()).Elem())
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
	default:
		panic("a kind of field the test does not know: " + v.Kind().String())
	}
}
