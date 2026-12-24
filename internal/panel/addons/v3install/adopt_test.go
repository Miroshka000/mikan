package v3install

import (
	"maps"
	"reflect"
	"slices"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

// The grant of an addon nobody opened a window of is what it was given to the letter, with the hash of the
// window an admin would have approved for the same; short of what it needs it gets none.
func TestAnAdoptedGrantIsWhatWasGiven(t *testing.T) {
	why := v3trusttest.Doc{"en": "It is needed"}
	doc := v3trusttest.Manifest(v3trusttest.Telegram, "3.0.0", v3trusttest.Key("getmikan"))
	doc["contributes"] = v3trusttest.Doc{"bot": v3trusttest.Doc{"holder": true}}
	doc["permissions"] = []v3trusttest.Doc{
		{"scope": "bot:holder", "why": why},
		{"scope": "users:read", "objects": "all", "fields": []string{"pii"}, "optional": true, "why": why},
		{"scope": "users:write", "objects": "all", "optional": true, "why": why},
	}
	release := v3trusttest.Release{Kind: "catalog", Key: v3trusttest.Key("catalog"), Publisher: v3trusttest.Key("getmikan"), Seq: 1, Expires: v3trusttest.Now.AddDate(0, 0, 9),
		Timestamp: v3trusttest.Catalog(v3trusttest.Now).Timestamp, Addons: []v3trusttest.Addon{v3trusttest.Catalog(v3trusttest.Now).Addons[0]},
		Edit: func(kind, _ string, d v3trusttest.Doc) {
			if kind == "manifest" {
				d["contributes"], d["permissions"] = doc["contributes"], doc["permissions"]
			}
		}}
	x := release.Index(t, v3trusttest.Now)
	listed := x.Docs[v3trusttest.Telegram].NewestFirst()[0]
	v, err := v3trust.Link(x.Docs[v3trusttest.Telegram], listed.Version, release.Files()[v3trust.ManifestFile(listed.ManifestSHA256)])
	if err != nil {
		t.Fatal(err)
	}
	in := v3consent.WindowInput{Version: v, HostFeatures: slices.Collect(maps.Keys(spec.HostFeatures))}
	holds := spec.Permission{Scope: "bot:holder", Objects: spec.SelectorBotContacts, Limits: map[string]int64{"messages_per_day": 10}}
	reads := spec.Permission{Scope: "users:read", Objects: spec.SelectorSubject}
	for name, c := range map[string]struct {
		given []spec.Permission
		short bool // of what it needs
		waits bool
		want  addonauth.Grant
	}{
		"narrower than it asks": {given: []spec.Permission{holds, reads}, want: addonauth.Grant{
			"bot:holder": {Objects: []addonauth.Selector{"bot_contacts"}, Limits: map[string]int64{"messages_per_day": 10}},
			"users:read": {Objects: []addonauth.Selector{"subject"}}}},
		"what it needs alone": {given: []spec.Permission{holds}, want: addonauth.Grant{
			"bot:holder": {Objects: []addonauth.Selector{"bot_contacts"}, Limits: map[string]int64{"messages_per_day": 10}}}},
		"without what it needs":       {given: []spec.Permission{reads}, waits: true},
		"nothing":                     {waits: true},
		"what it needs given in part": {given: []spec.Permission{holds, reads}, short: true, waits: true},
	} {
		t.Run(name, func(t *testing.T) {
			got, waits, err := adopted(in, Adoption{Given: c.given, Waits: c.short})
			if err != nil {
				t.Fatal(err)
			}
			if waits != c.waits || !reflect.DeepEqual(got.Permissions, c.want) || waits == (got.ConsentSHA256 != "") {
				t.Errorf("waits %v, granted %+v by %q, want %v and %+v", waits, got.Permissions, got.ConsentSHA256, c.waits, c.want)
			}
		})
	}
	if _, _, err := adopted(in, Adoption{Given: []spec.Permission{holds, {Scope: "users:read", Objects: spec.SelectorAll, Fields: []spec.FieldClass{spec.FieldCredential}}}}); err == nil {
		t.Error("given more than it asks")
	}
}
