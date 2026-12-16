package spec

import (
	"slices"
	"testing"
)

func TestAssessDanger(t *testing.T) {
	cases := []struct {
		name   string
		grant  Grant
		tier   Tier
		want   Danger
		combos []string
	}{
		{name: "users:read of the subject is low",
			grant: Grant{Permissions: []Permission{{Scope: "users:read"}}}, want: DangerLow},
		{name: "users:read of contacts is raised by the selector",
			grant: Grant{Permissions: []Permission{{Scope: "users:read", Objects: SelectorContacts}}}, want: DangerSens},
		{name: "users:read with pii of the subject is raised by the field",
			grant: Grant{Permissions: []Permission{{Scope: "users:read", Fields: []FieldClass{FieldPii}}}}, want: DangerSens},
		{name: "K1: §4.2 example, users:read{all, pii} and users:write{all} without egress",
			grant: Grant{Permissions: []Permission{
				{Scope: "users:read", Objects: SelectorAll, Fields: []FieldClass{FieldPii}},
				{Scope: "users:write", Objects: SelectorAll}}},
			want: DangerCrit, combos: []string{"K1"}},
		{name: "K1 covers events",
			grant: Grant{Permissions: []Permission{{Scope: "events.payments:read", Objects: SelectorAll, Fields: []FieldClass{FieldPii}}}},
			want:  DangerCrit, combos: []string{"K1"}},
		{name: "K1 leaves pii of the subject alone",
			grant: Grant{Permissions: []Permission{{Scope: "devices:read", Fields: []FieldClass{FieldPii}}}}, want: DangerSens},
		{name: "K3: a secret delivered by value",
			grant: Grant{Permissions: []Permission{{Scope: "catalog:read"}}, SecretDeliveries: []string{"value"}},
			want:  DangerCrit, combos: []string{"K3"}},
		{name: "K3 leaves a secret by ref alone",
			grant: Grant{Permissions: []Permission{{Scope: "catalog:read"}}, SecretDeliveries: []string{"ref"}}, want: DangerLow},
		{name: "K4: a settings host lifts low to sens",
			grant: Grant{Permissions: []Permission{{Scope: "catalog:read"}}, SettingsExtensions: []string{"x-mikan-links"}},
			want:  DangerSens, combos: []string{"K4"}},
		{name: "K5: bot:holder with users:read{pii} of any selector",
			grant: Grant{Permissions: []Permission{{Scope: "bot:holder"}, {Scope: "users:read", Fields: []FieldClass{FieldPii}}}},
			want:  DangerCrit, combos: []string{"K5"}},
		{name: "K5 needs pii",
			grant: Grant{Permissions: []Permission{{Scope: "bot:holder"}, {Scope: "users:read"}}}, want: DangerCrit},
		{name: "accounts:link is sens for official",
			grant: Grant{Permissions: []Permission{{Scope: "accounts:link"}}}, tier: TierOfficial, want: DangerSens},
		{name: "accounts:link is crit for community",
			grant: Grant{Permissions: []Permission{{Scope: "accounts:link"}}}, tier: TierCommunity, want: DangerCrit},
		{name: "an anti-fraud hook is sens for local",
			grant: Grant{Permissions: []Permission{{Scope: "hooks:before.trial"}}}, tier: TierLocal, want: DangerSens},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tier := tc.tier
			if tier == "" {
				tier = TierCommunity
			}
			got, err := Assess(tc.grant, tier, false)
			if err != nil {
				t.Fatal(err)
			}
			if got.Danger != tc.want || !slices.Equal(got.Combos, tc.combos) {
				t.Errorf("got %s %v, want %s %v", got.Danger, got.Combos, tc.want, tc.combos)
			}
		})
	}
}

// K2: a segment on a field the addon writes itself counts as all.
func TestAssessSelfWrittenSegment(t *testing.T) {
	cases := []struct {
		name    string
		grant   Grant
		objects Selector
	}{
		{name: "own annotation with users:annotate",
			grant: Grant{Namespace: "acme", Permissions: []Permission{{Scope: "users:annotate"},
				{Scope: "users:read", Objects: SelectorSegment, SegmentFields: []string{"x.acme.vip"}}}},
			objects: SelectorAll},
		{name: "tags with users:write",
			grant: Grant{Permissions: []Permission{{Scope: "users:write", Objects: SelectorOwn},
				{Scope: "users:read", Objects: SelectorSegment, SegmentFields: []string{"tariff", "tags"}}}},
			objects: SelectorAll},
		{name: "another namespace's annotation",
			grant: Grant{Namespace: "acme", Permissions: []Permission{{Scope: "users:annotate"},
				{Scope: "users:read", Objects: SelectorSegment, SegmentFields: []string{"x.other.vip"}}}},
			objects: SelectorSegment},
		{name: "tags without users:write",
			grant:   Grant{Permissions: []Permission{{Scope: "users:read", Objects: SelectorSegment, SegmentFields: []string{"tags"}}}},
			objects: SelectorSegment},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Assess(tc.grant, TierCommunity, false)
			if err != nil {
				t.Fatal(err)
			}
			read := got.Permissions[len(got.Permissions)-1]
			if read.Objects != tc.objects {
				t.Errorf("users:read counts as %q, want %q", read.Objects, tc.objects)
			}
			if fired := slices.Contains(got.Combos, "K2"); fired != (tc.objects == SelectorAll) {
				t.Errorf("K2 fired: %t, combos %v", fired, got.Combos)
			}
		})
	}
}

// K2 turns a segment into all, and all with pii is K1.
func TestAssessSelfWrittenSegmentWithPii(t *testing.T) {
	got, err := Assess(Grant{Namespace: "acme", Permissions: []Permission{{Scope: "users:annotate"},
		{Scope: "devices:read", Objects: SelectorSegment, SegmentFields: []string{"x.acme.k"}, Fields: []FieldClass{FieldPii}}}}, TierCommunity, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Danger != DangerCrit || !slices.Equal(got.Combos, []string{"K2", "K1"}) {
		t.Errorf("got %s %v", got.Danger, got.Combos)
	}
}

func TestAssessRefusesWhatTheCatalogueDoesNot(t *testing.T) {
	for name, p := range map[string]Permission{
		"unknown scope":       {Scope: "users:everything"},
		"selector not listed": {Scope: "users:delete", Objects: SelectorAll},
		"field not optional":  {Scope: "users:write", Fields: []FieldClass{FieldPii}},
		"credential asked":    {Scope: "users:read", Fields: []FieldClass{FieldCredential}},
		"unknown limit":       {Scope: "users:grant", Limits: map[string]int64{"rps_per_day": 1}},
	} {
		if _, err := Assess(Grant{Permissions: []Permission{p}}, TierCommunity, false); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// Two permissions of one scope would each stay below K1 and open pii of all together.
func TestAssessRefusesARepeatedScope(t *testing.T) {
	g := Grant{Permissions: []Permission{
		{Scope: "users:read", Fields: []FieldClass{FieldPii}},
		{Scope: "users:read", Objects: SelectorAll}}}
	if _, err := Assess(g, TierCommunity, false); err == nil {
		t.Error("no error")
	}
}

// §7.6: community and local hold an anti-fraud hook only without output channels.
func TestAssessAntiFraudHookWithoutOutputChannels(t *testing.T) {
	trial := Permission{Scope: "hooks:before.trial"}
	refused := map[string]Grant{
		"a settings host":  {Permissions: []Permission{trial}, SettingsExtensions: []string{"x-mikan-egress"}},
		"egress":           {Permissions: []Permission{trial}, Egress: []string{"api.example.com"}},
		"bot messages":     {Permissions: []Permission{trial, {Scope: "bot:send"}}},
		"x.* events":       {Permissions: []Permission{trial}, Contributes: []string{"hooks", "events.publish"}},
		"a written field":  {Permissions: []Permission{trial, {Scope: "users:write"}}},
		"bot commands too": {Permissions: []Permission{trial}, Contributes: []string{"bot.commands"}},
	}
	for name, g := range refused {
		if _, err := Assess(g, TierCommunity, false); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	quiet := Grant{
		Permissions: []Permission{trial, {Scope: "hooks:before.device.bind"}, {Scope: "users:read"}},
		Contributes: []string{"hooks", "events.subscribe"}, SettingsExtensions: []string{"x-mikan-class"}}
	if got, err := Assess(quiet, TierCommunity, false); err != nil || got.Danger != DangerSens {
		t.Errorf("a quiet grant: %v %v", got.Danger, err)
	}
	official := Grant{Permissions: []Permission{trial}, Egress: []string{"api.example.com"}}
	if got, err := Assess(official, TierOfficial, false); err != nil || got.Danger != DangerCrit {
		t.Errorf("official with egress: %v %v", got.Danger, err)
	}
}

// scopes.yaml: in developer mode local holds an anti-fraud hook as ov does, without the
// output-channel limit and without the milder level; outside it the limit stays.
func TestAssessAntiFraudHookInDeveloperMode(t *testing.T) {
	withEgress := Grant{Permissions: []Permission{{Scope: "hooks:before.trial"}}, Egress: []string{"api.example.com"}}
	if _, err := Assess(withEgress, TierLocal, false); err == nil {
		t.Error("local without developer mode: no error")
	}
	if _, err := Assess(withEgress, TierCommunity, true); err == nil {
		t.Error("developer mode lifted the limit for community")
	}
	got, err := Assess(withEgress, TierLocal, true)
	if err != nil || got.Danger != DangerCrit {
		t.Errorf("local in developer mode with egress: %v %v", got.Danger, err)
	}
	quiet := Grant{Permissions: []Permission{{Scope: "hooks:before.trial"}}}
	if got, err := Assess(quiet, TierLocal, true); err != nil || got.Danger != DangerCrit {
		t.Errorf("local in developer mode without channels: %v %v", got.Danger, err)
	}
}

// Every combo a scope names exists, so a rename in scopes.yaml cannot leave a dangling name.
func TestScopeCombosExist(t *testing.T) {
	for name, s := range Scopes {
		for _, id := range s.Danger.Combos {
			if !slices.ContainsFunc(Combos, func(c Combo) bool { return c.ID == id }) {
				t.Errorf("%s names unknown combo %s", name, id)
			}
		}
	}
}
