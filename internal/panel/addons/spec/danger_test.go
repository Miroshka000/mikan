package spec

import (
	"maps"
	"slices"
	"strings"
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
			grant: Grant{Permissions: []Permission{{Scope: "catalog:read"}}, Secrets: []Secret{{Name: "k", Delivery: DeliveryValue}}},
			want:  DangerCrit, combos: []string{"K3"}},
		{name: "K3 holds a secret by value with hosts crit alone",
			grant: Grant{Permissions: []Permission{{Scope: "catalog:read"}}, Secrets: []Secret{{Name: "k", Hosts: []string{"api.acme.dev"}, Delivery: DeliveryValue}}},
			want:  DangerCrit, combos: []string{"K3"}},
		{name: "K6: a secret by ref with hosts makes any request to them on the admin's behalf",
			grant: Grant{Permissions: []Permission{{Scope: "catalog:read"}}, Egress: []EgressRule{{Host: "api.acme.dev"}},
				Secrets: []Secret{{Name: "k", Hosts: []string{"api.acme.dev"}}}},
			want: DangerSens, combos: []string{"K6"}},
		{name: "K6: a secret by ref to the host of a settings field",
			grant: Grant{Permissions: []Permission{{Scope: "catalog:read"}},
				Secrets: []Secret{{Name: "k", HostSettings: []string{"crm_host"}, Delivery: DeliveryRef}}},
			want: DangerSens, combos: []string{"K6"}},
		{name: "K6 leaves a secret by ref without hosts alone: it is only verified against",
			grant: Grant{Permissions: []Permission{{Scope: "catalog:read"}}, Secrets: []Secret{{Name: "k", Delivery: DeliveryRef}}}, want: DangerLow},
		{name: "K4: a settings host lifts low to sens",
			grant: Grant{Permissions: []Permission{{Scope: "catalog:read"}}, SettingsExtensions: []string{"x-mikan-links"}},
			want:  DangerSens, combos: []string{"K4"}},
		{name: "K4: an egress host from the settings",
			grant: Grant{Permissions: []Permission{{Scope: "catalog:read"}}, SettingsExtensions: []string{ExtensionEgress}},
			want:  DangerSens, combos: []string{"K4"}},
		{name: "K5: bot:holder with users:read{pii} of any selector",
			grant: Grant{Permissions: []Permission{{Scope: "bot:holder"}, {Scope: "users:read", Fields: []FieldClass{FieldPii}}}},
			want:  DangerCrit, combos: []string{"K5"}},
		{name: "K5 needs pii",
			grant: Grant{Permissions: []Permission{{Scope: "bot:holder"}, {Scope: "users:read"}}}, want: DangerCrit},
		{name: "K7: a public chat where pii is read",
			grant: Grant{Permissions: []Permission{{Scope: "bot:chats"}, {Scope: "users:read", Fields: []FieldClass{FieldPii}}}, PublicChats: true},
			want:  DangerCrit, combos: []string{"K7"}},
		{name: "K7 needs pii",
			grant: Grant{Permissions: []Permission{{Scope: "bot:chats"}, {Scope: "users:read"}}, PublicChats: true}, want: DangerSens},
		{name: "K7 needs a public chat",
			grant: Grant{Permissions: []Permission{{Scope: "bot:chats"}, {Scope: "users:read", Fields: []FieldClass{FieldPii}}}}, want: DangerSens},
		{name: "K7 needs bot:chats",
			grant: Grant{Permissions: []Permission{{Scope: "users:read", Fields: []FieldClass{FieldPii}}}, PublicChats: true}, want: DangerSens},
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
				{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{Annotations: map[string]string{"x.acme.vip": "1"}}}}},
			objects: SelectorAll},
		{name: "tags with users:write",
			grant: Grant{Permissions: []Permission{{Scope: "users:write", Objects: SelectorOwn},
				{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{Tariffs: []int64{3}, Tags: []string{"vip"}}}}},
			objects: SelectorAll},
		{name: "another namespace's annotation",
			grant: Grant{Namespace: "acme", Permissions: []Permission{{Scope: "users:annotate"},
				{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{Annotations: map[string]string{"x.other.vip": "1"}}}}},
			objects: SelectorSegment},
		{name: "tags without users:write",
			grant:   Grant{Permissions: []Permission{{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{Tags: []string{"vip"}}}}},
			objects: SelectorSegment},
		{name: "a state with users:moderate",
			grant: Grant{Permissions: []Permission{{Scope: "users:moderate", Objects: SelectorAll},
				{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{States: []string{"active"}}}}},
			objects: SelectorAll},
		// delete-group lets the group's own members fall back to their tariff's group, so
		// org:write moves subscriptions into a segment by group.
		{name: "a group with org:write",
			grant: Grant{Permissions: []Permission{{Scope: "org:write"},
				{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{Groups: []int64{5}}, Fields: []FieldClass{FieldPii}}}},
			objects: SelectorAll},
		{name: "a tariff with org:write",
			grant: Grant{Permissions: []Permission{{Scope: "org:write"},
				{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{Tariffs: []int64{3}}}}},
			objects: SelectorSegment},
		// Days bring an expired subscription back, and the next tariff is a change of tariff.
		{name: "a tariff with users:grant",
			grant: Grant{Permissions: []Permission{{Scope: "users:grant"},
				{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{Tariffs: []int64{3}}}}},
			objects: SelectorAll},
		{name: "a state with users:grant",
			grant: Grant{Permissions: []Permission{{Scope: "users:grant", Objects: SelectorEvent},
				{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{States: []string{"expired"}}}}},
			objects: SelectorAll},
		// The next tariff brings its group to a subscription without one of its own.
		{name: "a group with users:grant",
			grant: Grant{Permissions: []Permission{{Scope: "users:grant", Objects: SelectorContacts},
				{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{Groups: []int64{5}}, Fields: []FieldClass{FieldPii}}}},
			objects: SelectorAll},
		{name: "tags with users:grant",
			grant: Grant{Permissions: []Permission{{Scope: "users:grant"},
				{Scope: "users:read", Objects: SelectorSegment, Segment: Segment{Tags: []string{"vip"}}}}},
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
		{Scope: "devices:read", Objects: SelectorSegment, Segment: Segment{Annotations: map[string]string{"x.acme.k": "1"}}, Fields: []FieldClass{FieldPii}}}}, TierCommunity, false)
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
		"egress":           {Permissions: []Permission{trial}, Egress: []EgressRule{{Host: "api.example.com"}}},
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
	official := Grant{Permissions: []Permission{trial}, Egress: []EgressRule{{Host: "api.example.com"}}}
	if got, err := Assess(official, TierOfficial, false); err != nil || got.Danger != DangerCrit {
		t.Errorf("official with egress: %v %v", got.Danger, err)
	}
}

// scopes.yaml: in developer mode local holds an anti-fraud hook as ov does, without the
// output-channel limit and without the milder level; outside it the limit stays.
func TestAssessAntiFraudHookInDeveloperMode(t *testing.T) {
	withEgress := Grant{Permissions: []Permission{{Scope: "hooks:before.trial"}}, Egress: []EgressRule{{Host: "api.example.com"}}}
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

// The contributions' own levels of points.yaml count in the grant's level (§4.2, §8.0):
// payment.provider and bot.holder are crit, notify.channel is crit for the unofficial tiers,
// and a point whose level is its scopes' adds none of its own.
func TestAssessContributionDanger(t *testing.T) {
	cases := []struct {
		name        string
		contributes []string
		tier        Tier
		want        Danger
	}{
		{"payment of official", []string{"payment"}, TierOfficial, DangerCrit},
		{"bot.holder", []string{"bot.holder"}, TierCommunity, DangerCrit},
		{"notify.channels of community", []string{"notify.channels"}, TierCommunity, DangerCrit},
		{"notify.channels of verified", []string{"notify.channels"}, TierVerified, DangerCrit},
		{"notify.channels of local", []string{"notify.channels"}, TierLocal, DangerCrit},
		{"notify.channels of official is its scopes' level", []string{"notify.channels"}, TierOfficial, DangerLow},
		{"notify.channels of core", []string{"notify.channels"}, TierCore, DangerLow},
		{"a hook of community by its part", []string{"hooks"}, TierCommunity, DangerSens},
		{"a hook of official", []string{"hooks"}, TierOfficial, DangerCrit},
		{"a hook of local", []string{"hooks"}, TierLocal, DangerSens},
		{"points of their scopes' level", []string{"ui.pages", "ui.bundle", "events.subscribe"}, TierCommunity, DangerLow},
		{"bot.links", []string{"bot.links"}, TierCommunity, DangerLow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := Grant{Permissions: []Permission{{Scope: "catalog:read"}}, Contributes: tc.contributes}
			got, err := Assess(g, tc.tier, false)
			if err != nil {
				t.Fatal(err)
			}
			if got.Danger != tc.want {
				t.Errorf("got %s, want %s", got.Danger, tc.want)
			}
		})
	}
}

// Each contribution is assessed with its point and part, so the window shows its level.
func TestAssessListsContributions(t *testing.T) {
	got, err := Assess(referralsGrant(), TierCommunity, false)
	if err != nil {
		t.Fatal(err)
	}
	want := []AssessedContribution{
		{Path: "events.subscribe", Point: "events", Part: "groups"},
		{Path: "bot.links", Point: "bot.links", Danger: DangerLow},
		{Path: "ui.bundle", Point: "ui.pages", Part: "bundle"},
		{Path: "ui.pages", Point: "ui.pages"},
	}
	if !slices.Equal(got.Contributions, want) {
		t.Errorf("got  %+v\nwant %+v", got.Contributions, want)
	}
	if got.Danger != DangerCrit {
		t.Errorf("the referrals grant is %s, want crit by users:grant", got.Danger)
	}
}

// What waits for a phase does not work, so it adds no level until its consent (§3.4).
func TestAssessSkipsInactive(t *testing.T) {
	g := Grant{Permissions: []Permission{{Scope: "catalog:read"}},
		Inactive: []Inactive{{Point: "payment", Reason: InactivePhase}, {Scope: "bot:broadcast", Reason: InactivePhase}}}
	got, err := Assess(g, TierCommunity, false)
	if err != nil || got.Danger != DangerLow {
		t.Errorf("got %s %v", got.Danger, err)
	}
}

// §7.6 and points.yaml: community and local hold hooks.before by its part that requires a grant
// without output channels, so the contribution refuses a channel even with no hook's scope;
// official, and local in developer mode, hold the point itself.
func TestAssessHookContributionWithoutOutputChannels(t *testing.T) {
	g := Grant{Contributes: []string{"hooks"}, Egress: []EgressRule{{Host: "api.acme.dev"}}}
	for _, tier := range []Tier{TierCommunity, TierLocal} {
		if _, err := Assess(g, tier, false); err == nil || !strings.Contains(err.Error(), "egress api.acme.dev") {
			t.Errorf("%s: %v", tier, err)
		}
	}
	for _, tc := range []struct {
		tier    Tier
		devMode bool
	}{{TierOfficial, false}, {TierLocal, true}} {
		if got, err := Assess(g, tc.tier, tc.devMode); err != nil || got.Danger != DangerCrit {
			t.Errorf("%s, developer mode %t: %v %v", tc.tier, tc.devMode, got.Danger, err)
		}
	}
}

// scopes.yaml and points.yaml: in developer mode local holds a dev_mode point as ov does,
// without the milder level of its tier's part.
func TestAssessContributionInDeveloperMode(t *testing.T) {
	g := Grant{Contributes: []string{"hooks"}}
	got, err := Assess(g, TierLocal, true)
	if err != nil || got.Danger != DangerCrit {
		t.Errorf("got %s %v, want crit", got.Danger, err)
	}
}

func TestAssessRefusesAnUnknownContribution(t *testing.T) {
	g := Grant{Contributes: []string{"bot.everything"}}
	if _, err := Assess(g, TierCommunity, false); err == nil {
		t.Error("no error")
	}
}

// A permission's level counts the rules over it (K1 over a wide read with pii, K5 over the
// holder and users:read with pii): it is the threshold of the password when the admin raises
// that scope (Р10) and the level the window shows on its line. Rules over the grant as a whole
// (K3, K4) leave the lines alone.
func TestAssessPermissionLevelsCountTheRulesOverThem(t *testing.T) {
	cases := []struct {
		name  string
		grant Grant
		want  map[string]Danger
	}{
		{name: "K1 over the wide read with pii",
			grant: Grant{Permissions: []Permission{
				{Scope: "users:read", Objects: SelectorAll, Fields: []FieldClass{FieldPii}},
				{Scope: "users:write", Objects: SelectorAll}}},
			want: map[string]Danger{"users:read": DangerCrit, "users:write": DangerSens}},
		{name: "K5 over both its scopes",
			grant: Grant{Permissions: []Permission{{Scope: "bot:holder"}, {Scope: "users:read", Fields: []FieldClass{FieldPii}}, {Scope: "catalog:read"}}},
			want:  map[string]Danger{"bot:holder": DangerCrit, "users:read": DangerCrit, "catalog:read": DangerLow}},
		{name: "K3 and K4 lift the grant, not a line",
			grant: Grant{Permissions: []Permission{{Scope: "catalog:read"}},
				Secrets: []Secret{{Name: "k", Delivery: DeliveryValue}}, SettingsExtensions: []string{ExtensionLinks}},
			want: map[string]Danger{"catalog:read": DangerLow}},
		{name: "K6 lifts the grant, not a line",
			grant: Grant{Permissions: []Permission{{Scope: "catalog:read"}}, Secrets: []Secret{{Name: "k", Hosts: []string{"api.acme.dev"}}}},
			want:  map[string]Danger{"catalog:read": DangerLow}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, err := Assess(tc.grant, TierCommunity, false)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]Danger{}
			for _, ap := range a.Permissions {
				got[ap.Scope] = ap.Danger
			}
			if !maps.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
