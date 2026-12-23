package v3auth_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// What lifts a suspension (§4.9): the admin resumes his own two; revoked and outdated
// pass with an update to a safe version, key_revoked with removal, dev_mode with a new approval.
// The trust scanner's three hold for builds, the others for the installation.
func TestSuspendReasonRules(t *testing.T) {
	for _, c := range []struct {
		reason    v3auth.SuspendReason
		resumable bool
		ofBuilds  bool
		state     v3auth.InstallState
	}{
		{v3auth.SuspendAdmin, true, false, v3auth.InstallSuspended},
		{v3auth.SuspendEmergencyStop, true, false, v3auth.InstallSuspended},
		{v3auth.SuspendDevMode, false, false, v3auth.InstallSuspended},
		{v3auth.SuspendRevoked, false, true, v3auth.InstallRevoked},
		{v3auth.SuspendKeyRevoked, false, true, v3auth.InstallRevoked},
		{v3auth.SuspendOutdated, false, true, v3auth.InstallOutdated},
	} {
		if !c.reason.Known() || c.reason.Resumable() != c.resumable || c.reason.OfBuilds() != c.ofBuilds || c.reason.InstallState() != c.state {
			t.Errorf("%s: known %t, resumable %t, of builds %t, state %s", c.reason, c.reason.Known(), c.reason.Resumable(),
				c.reason.OfBuilds(), c.reason.InstallState())
		}
		if next := (&v3auth.GrantRecord{State: v3auth.GrantSuspended, Reason: c.reason}); next.Waits() != c.resumable {
			t.Errorf("an update suspended for %s: waits %t", c.reason, next.Waits())
		}
	}
	for _, r := range []v3auth.SuspendReason{"", "bored", "ADMIN"} {
		if r.Known() || r.OfBuilds() {
			t.Errorf("%q is known", r)
		}
	}
	if none := (*v3auth.GrantRecord)(nil); none.Waits() || !(&v3auth.GrantRecord{State: v3auth.GrantActive}).Waits() {
		t.Error("no update waits, or an active one does not")
	}
}

// A verdict of the trust scanner names a reason of builds and the builds it holds for (§2.7):
// one of the installation's reasons, an unknown one or no build at all is the caller's mistake,
// never a suspension of every build.
func TestVerdictCheck(t *testing.T) {
	manifests, keys := []string{strings.Repeat("a", 64)}, []string{"SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ"}
	for _, v := range []v3auth.Verdict{
		{Reason: v3auth.SuspendRevoked, Manifests: manifests},
		{Reason: v3auth.SuspendOutdated, Manifests: manifests},
		{Reason: v3auth.SuspendKeyRevoked, Keys: keys},
		{Reason: v3auth.SuspendKeyRevoked, Manifests: manifests, Keys: keys},
	} {
		if err := v.Check(); err != nil {
			t.Errorf("%+v: %v", v, err)
		}
	}
	for _, v := range []v3auth.Verdict{
		{Reason: v3auth.SuspendRevoked},
		{Reason: v3auth.SuspendOutdated, Manifests: []string{}, Keys: []string{}},
		{Reason: v3auth.SuspendAdmin, Manifests: manifests},
		{Reason: v3auth.SuspendEmergencyStop, Manifests: manifests},
		{Reason: v3auth.SuspendDevMode, Keys: keys},
		{Reason: "bored", Manifests: manifests},
	} {
		if err := v.Check(); !errors.Is(err, v3auth.ErrVerdict) {
			t.Errorf("%+v: %v", v, err)
		}
	}
}

// A new approval lifts a suspension as §4.9 says: an update in next all but a revoked key, the
// build approved again in current neither a revoked key nor a revoked or outdated version.
func TestApprovalLifts(t *testing.T) {
	for _, c := range []struct {
		reason        v3auth.SuspendReason
		current, next bool
	}{
		{v3auth.SuspendAdmin, true, true},
		{v3auth.SuspendEmergencyStop, true, true},
		{v3auth.SuspendDevMode, true, true},
		{v3auth.SuspendRevoked, false, true},
		{v3auth.SuspendOutdated, false, true},
		{v3auth.SuspendKeyRevoked, false, false},
	} {
		if c.reason.ApprovalLifts(v3auth.SlotCurrent) != c.current || c.reason.ApprovalLifts(v3auth.SlotNext) != c.next {
			t.Errorf("%s: current %t, next %t", c.reason, c.reason.ApprovalLifts(v3auth.SlotCurrent), c.reason.ApprovalLifts(v3auth.SlotNext))
		}
	}
}

// An official addon is getmikan's whatever the key (§2.4), so an update lifts a revoked key of its
// own, as removal does of any other. Its build in force stays revoked, approved again or not, and
// what lifts the other reasons is the same for all.
func TestApprovalLiftsARevokedKeyOfAnOfficialAddon(t *testing.T) {
	official := v3auth.Install{Ref: "getmikan/telegram", SourceKind: v3auth.SourceCatalog}
	if !official.ApprovalLifts(v3auth.SuspendKeyRevoked, v3auth.SlotNext) || official.ApprovalLifts(v3auth.SuspendKeyRevoked, v3auth.SlotCurrent) {
		t.Error("of an official addon a revoked key is lifted by an update, and by an update alone")
	}
	others := map[string]v3auth.Install{
		"of the registry":                {Ref: "acme/telegram", SourceKind: v3auth.SourceRegistry},
		"of a source":                    {Ref: "acme/telegram", SourceKind: v3auth.SourceThirdParty},
		"the admin's own":                {Ref: "acme/telegram", SourceKind: v3auth.SourceLocal},
		"getmikan's by its name alone":   {Ref: "getmikan/telegram", SourceKind: v3auth.SourceThirdParty},
		"of the catalog and no getmikan": {Ref: "acme/telegram", SourceKind: v3auth.SourceCatalog},
	}
	for name, inst := range others {
		if inst.ApprovalLifts(v3auth.SuspendKeyRevoked, v3auth.SlotNext) {
			t.Errorf("%s: an update lifts a revoked key", name)
		}
	}
	others["official"] = official
	for name, inst := range others {
		for _, reason := range []v3auth.SuspendReason{v3auth.SuspendAdmin, v3auth.SuspendEmergencyStop, v3auth.SuspendDevMode, v3auth.SuspendRevoked,
			v3auth.SuspendOutdated} {
			for _, slot := range []v3auth.GrantSlot{v3auth.SlotCurrent, v3auth.SlotNext} {
				if got, want := inst.ApprovalLifts(reason, slot), reason.ApprovalLifts(slot); got != want {
					t.Errorf("%s, %s in %s: %t, want %t", name, reason, slot, got, want)
				}
			}
		}
	}
}

// A grant keeps the reason harder to lift: a suspension the admin could lift never takes the
// place of a revocation, which he could then resume.
func TestSuspendReasonReplacesWhatIsNoHarderToLift(t *testing.T) {
	for reason, want := range map[v3auth.SuspendReason][]v3auth.SuspendReason{
		v3auth.SuspendAdmin:         {v3auth.SuspendAdmin, v3auth.SuspendEmergencyStop},
		v3auth.SuspendEmergencyStop: {v3auth.SuspendAdmin, v3auth.SuspendEmergencyStop},
		v3auth.SuspendDevMode:       {v3auth.SuspendAdmin, v3auth.SuspendDevMode, v3auth.SuspendEmergencyStop},
		v3auth.SuspendOutdated: {v3auth.SuspendAdmin, v3auth.SuspendDevMode, v3auth.SuspendEmergencyStop, v3auth.SuspendOutdated,
			v3auth.SuspendRevoked},
		v3auth.SuspendRevoked: {v3auth.SuspendAdmin, v3auth.SuspendDevMode, v3auth.SuspendEmergencyStop, v3auth.SuspendOutdated,
			v3auth.SuspendRevoked},
		v3auth.SuspendKeyRevoked: {v3auth.SuspendAdmin, v3auth.SuspendDevMode, v3auth.SuspendEmergencyStop, v3auth.SuspendKeyRevoked,
			v3auth.SuspendOutdated, v3auth.SuspendRevoked},
	} {
		if got := reason.Replaces(); !slices.Equal(got, want) {
			t.Errorf("%s replaces %q, want %q", reason, got, want)
		}
	}
	if got := v3auth.SuspendReason("bored").Replaces(); len(got) != 0 {
		t.Errorf("an unknown reason replaces %q", got)
	}
}

// Every reason of grant_suspended in errors.yaml has its place in the order of what lifts it.
func TestSuspendReasonsOfTheContractAreRanked(t *testing.T) {
	values := spec.Errors[string(addonauth.CodeGrantSuspended)].Values
	if len(values) == 0 {
		t.Fatal("grant_suspended has no values in errors.yaml")
	}
	for _, v := range values {
		r := v3auth.SuspendReason(v.Name)
		if !slices.Contains(r.Replaces(), r) {
			t.Errorf("%s has no rank of what lifts it", r)
		}
	}
}

func TestHaltedStates(t *testing.T) {
	for _, s := range []v3auth.InstallState{v3auth.InstallPendingConsent, v3auth.InstallInstalling, v3auth.InstallRunning,
		v3auth.InstallDegraded, v3auth.InstallSuspended, v3auth.InstallRevoked, v3auth.InstallOutdated, ""} {
		if s.Halted() {
			t.Errorf("%q is halted", s)
		}
	}
	for _, s := range []v3auth.InstallState{v3auth.InstallStopped, v3auth.InstallCrashloop, v3auth.InstallRemoved} {
		if !s.Halted() {
			t.Errorf("%s is not halted", s)
		}
	}
}

func TestApprovalCheck(t *testing.T) {
	good := v3auth.Approval{IID: "subs", Slot: v3auth.SlotCurrent, Grant: v3auth.GrantRecord{
		Segments: map[string]v3auth.Segment{"users:read": {Tariffs: []int64{3}}}}}
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		change func(*v3auth.Approval)
		want   error
	}{
		"an empty segment":         {func(a *v3auth.Approval) { a.Grant.Segments["users:grant"] = v3auth.Segment{} }, v3auth.ErrEmptySegment},
		"a segment of empty lists": {func(a *v3auth.Approval) { a.Grant.Segments["users:grant"] = v3auth.Segment{Tariffs: []int64{}} }, v3auth.ErrEmptySegment},
		"a third slot":             {func(a *v3auth.Approval) { a.Slot = "previous" }, v3auth.ErrSlot},
		"no slot":                  {func(a *v3auth.Approval) { a.Slot = "" }, v3auth.ErrSlot},
		"the panel's own install":  {func(a *v3auth.Approval) { a.Kind = v3auth.ApprovedAutoInstall }, nil},
		"no known kind":            {func(a *v3auth.Approval) { a.Kind = "gift" }, v3auth.ErrApprovalKind},
		"a developer mode no admin is in": {func(a *v3auth.Approval) {
			a.Kind, a.Grant.DevUntil = v3auth.ApprovedMigrated, time.Unix(1, 0)
		}, v3auth.ErrApprovalKind},
		"a segment of annotations alone": {func(a *v3auth.Approval) {
			a.Grant.Segments["users:grant"] = v3auth.Segment{Annotations: map[string]string{"x.acme.vip": "1"}}
		}, nil},
		"notices of no holder": {func(a *v3auth.Approval) { a.Grant.Permissions = addonauth.Grant{"bot:notices": {}} }, v3auth.ErrNeedsScope},
		"chats of no holder":   {func(a *v3auth.Approval) { a.Grant.Permissions = addonauth.Grant{"bot:chats": {}} }, v3auth.ErrNeedsScope},
		"the holder's notices and chats": {func(a *v3auth.Approval) {
			a.Grant.Permissions = addonauth.Grant{"bot:holder": {}, "bot:notices": {}, "bot:chats": {}}
		}, nil},
	} {
		a := good
		a.Grant.Segments = map[string]v3auth.Segment{"users:read": {Tariffs: []int64{3}}}
		c.change(&a)
		if err := a.Check(); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// grantOf is a grant of users:read in a segment and users:grant to contacts, the build's.
func grantOf() v3auth.GrantRecord {
	return v3auth.GrantRecord{
		Slot: v3auth.SlotCurrent, Rev: 3, State: v3auth.GrantActive, Digest: "sha256:old", ConsentSHA256: "c1",
		Permissions: addonauth.Grant{
			"users:read":   {Objects: []addonauth.Selector{addonauth.SelectorSegment}, Fields: []addonauth.FieldClass{addonauth.ClassPII}},
			"users:grant":  {Objects: []addonauth.Selector{addonauth.SelectorContacts}, Limits: map[string]int64{"days_per_day": 300}},
			"users:create": {Limits: map[string]int64{"users_per_day": 10}},
		},
		Allowlists:         map[string]map[string][]int64{"users:create": {"tariffs": {2, 5}}},
		Segments:           map[string]v3auth.Segment{"users:read": {Tariffs: []int64{3, 5}}},
		ContactsWindowDays: 90,
		DeniedOptional:     []string{"billing.payments:read"},
		Events:             []string{"payment.paid", "user.created"},
	}
}

// changeOf is the change that keeps every scope of g as it is.
func changeOf(g v3auth.GrantRecord) v3auth.Change {
	return v3auth.Change{Permissions: clonePermissions(g.Permissions), Allowlists: g.Allowlists, Ranges: g.Ranges,
		Segments: g.Segments, ContactsWindowDays: g.ContactsWindowDays, Events: g.Events, By: 1}
}

func clonePermissions(g addonauth.Grant) addonauth.Grant {
	out := addonauth.Grant{}
	for scope, p := range g {
		out[scope] = p
	}
	return out
}

func TestNarrowedTakesAScopeAwayFromBothSlots(t *testing.T) {
	cur := grantOf()
	next := grantOf()
	next.Slot, next.Digest = v3auth.SlotNext, "sha256:new"
	c := changeOf(cur)
	delete(c.Permissions, "users:read")
	c.Segments = map[string]v3auth.Segment{}
	c.Events = []string{"user.created"}
	got, gotNext, err := v3auth.Narrowed(cur, &next, c)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range []v3auth.GrantRecord{got, *gotNext} {
		if _, held := g.Permissions["users:read"]; held || len(g.Segments) != 0 {
			t.Errorf("%s keeps users:read: %+v", g.Slot, g)
		}
		if !slices.Equal(g.DeniedOptional, []string{"billing.payments:read", "users:read"}) || !slices.Equal(g.Events, []string{"user.created"}) {
			t.Errorf("%s: denied %q, events %q", g.Slot, g.DeniedOptional, g.Events)
		}
	}
	if gotNext.Digest != "sha256:new" || gotNext.Slot != v3auth.SlotNext || got.Digest != "sha256:old" {
		t.Errorf("the builds moved: %s %s", got.Digest, gotNext.Digest)
	}
	if cur.Permissions["users:read"].Objects == nil || len(next.Segments) != 1 {
		t.Error("Narrowed changed the grants it was given")
	}
}

// §4.3, §7.5: what the holder of the bot alone may do goes with bot:holder, out of both slots, and
// out of the update's when it alone asks it.
func TestNarrowedTakesAwayWhatNeedsTheScope(t *testing.T) {
	cur, next := grantOf(), grantOf()
	next.Slot = v3auth.SlotNext
	for _, g := range []v3auth.GrantRecord{cur, next} {
		g.Permissions["bot:holder"] = addonauth.Permission{Limits: map[string]int64{"messages_per_day": 100}}
	}
	cur.Permissions["bot:chats"] = addonauth.Permission{}
	next.Permissions["bot:notices"] = addonauth.Permission{}
	c := changeOf(cur)
	kept, keptNext, err := v3auth.Narrowed(cur, &next, c)
	if err != nil || len(kept.Permissions) != len(cur.Permissions) || len(keptNext.Permissions) != len(next.Permissions) {
		t.Fatalf("with the holder kept: %v, %v, %v", kept.Permissions, keptNext.Permissions, err)
	}
	delete(c.Permissions, "bot:holder")
	got, gotNext, err := v3auth.Narrowed(cur, &next, c)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		got    v3auth.GrantRecord
		denied []string
	}{
		{got, []string{"billing.payments:read", "bot:chats", "bot:holder"}},
		{*gotNext, []string{"billing.payments:read", "bot:holder", "bot:notices"}},
	} {
		if len(tc.got.Permissions) != len(grantOf().Permissions) || !slices.Equal(tc.got.DeniedOptional, tc.denied) {
			t.Errorf("%s holds %v, denied %q, want %q denied", tc.got.Slot, tc.got.Permissions, tc.got.DeniedOptional, tc.denied)
		}
	}
	if len(c.Permissions) != len(cur.Permissions)-1 || len(next.Permissions) != len(grantOf().Permissions)+2 || len(next.DeniedOptional) != 1 {
		t.Error("Narrowed changed what it was given")
	}
}

// A scope narrowed in current narrows in next when the update holds it as current did; a
// scope the update holds otherwise is the update's, and the admin narrows it once it runs.
func TestNarrowedCarriesANarrowingTheUpdateHoldsAlike(t *testing.T) {
	cur := grantOf()
	next := grantOf()
	next.Slot = v3auth.SlotNext
	next.Permissions["users:grant"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorContacts},
		Limits: map[string]int64{"days_per_day": 600}}
	c := changeOf(cur)
	c.Segments = map[string]v3auth.Segment{"users:read": {Tariffs: []int64{3}}}
	c.ContactsWindowDays = 30
	got, gotNext, err := v3auth.Narrowed(cur, &next, c)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Segments["users:read"].Tariffs, []int64{3}) || !slices.Equal(gotNext.Segments["users:read"].Tariffs, []int64{3}) {
		t.Errorf("segments %v and %v", got.Segments, gotNext.Segments)
	}
	if got.ContactsWindowDays != 30 || gotNext.ContactsWindowDays != 30 || gotNext.Permissions["users:grant"].Limits["days_per_day"] != 600 {
		t.Errorf("window %d and %d, next's users:grant %+v", got.ContactsWindowDays, gotNext.ContactsWindowDays, gotNext.Permissions["users:grant"])
	}
	c = changeOf(cur)
	c.Permissions["users:grant"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorContacts},
		Limits: map[string]int64{"days_per_day": 100}}
	if _, _, err := v3auth.Narrowed(cur, &next, c); !errors.Is(err, v3auth.ErrSlotsDiffer) {
		t.Fatalf("narrowing what the update holds otherwise: %v", err)
	}
	// Without an update the same change is current's alone.
	got, gotNext, err = v3auth.Narrowed(cur, nil, c)
	if err != nil || gotNext != nil || got.Permissions["users:grant"].Limits["days_per_day"] != 100 {
		t.Fatalf("without next: %+v, %+v, %v", got, gotNext, err)
	}
}

// A shorter window narrows the update's to it at most: a window the update had shorter stays.
func TestNarrowedWindowOfTheUpdate(t *testing.T) {
	cur, next := grantOf(), grantOf()
	next.ContactsWindowDays = 20
	c := changeOf(cur)
	c.ContactsWindowDays = 60
	_, gotNext, err := v3auth.Narrowed(cur, &next, c)
	if err != nil || gotNext.ContactsWindowDays != 20 {
		t.Fatalf("window of next %d, %v", gotNext.ContactsWindowDays, err)
	}
}

func TestNarrowedRefusesWhatWidens(t *testing.T) {
	cur := grantOf()
	for name, c := range map[string]struct {
		change func(*v3auth.Change)
		want   error
	}{
		"a scope the grant does not hold": {func(c *v3auth.Change) { c.Permissions["users:write"] = addonauth.Permission{} }, v3auth.ErrWidens},
		"a longer window of contacts":     {func(c *v3auth.Change) { c.ContactsWindowDays = 91 }, v3auth.ErrWidens},
		"an event type the grant lacks":   {func(c *v3auth.Change) { c.Events = []string{"user.created", "user.deleted"} }, v3auth.ErrWidens},
		"developer mode it was approved outside of": {func(c *v3auth.Change) {
			c.DevUntil = time.Unix(1_900_000_000, 0)
		}, v3auth.ErrWidens},
		"an empty segment": {func(c *v3auth.Change) {
			c.Segments = map[string]v3auth.Segment{"users:read": {}}
		}, v3auth.ErrEmptySegment},
		"a segment of empty lists": {func(c *v3auth.Change) {
			c.Segments = map[string]v3auth.Segment{"users:read": {Tariffs: []int64{}, Tags: []string{}}}
		}, v3auth.ErrEmptySegment},
	} {
		c0 := changeOf(cur)
		c.change(&c0)
		if _, _, err := v3auth.Narrowed(cur, nil, c0); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// A narrowing may end developer mode sooner, never later.
func TestNarrowedDevUntil(t *testing.T) {
	cur := grantOf()
	cur.DevUntil = time.Unix(1_900_000_000, 0)
	c := changeOf(cur)
	c.DevUntil = cur.DevUntil.Add(time.Second)
	if _, _, err := v3auth.Narrowed(cur, nil, c); !errors.Is(err, v3auth.ErrWidens) {
		t.Fatalf("a later dev_until: %v", err)
	}
	c.DevUntil = cur.DevUntil.Add(-time.Hour)
	got, _, err := v3auth.Narrowed(cur, nil, c)
	if err != nil || !got.DevUntil.Equal(c.DevUntil) {
		t.Fatalf("an earlier dev_until: %v, %v", got.DevUntil, err)
	}
}

// What a change keeps: the window when 0, the events when nil, the consent when "".
func TestChangeKeepsWhatItLeavesUnset(t *testing.T) {
	cur := grantOf()
	c := changeOf(cur)
	c.ContactsWindowDays, c.Events = 0, nil
	got, _, err := v3auth.Narrowed(cur, nil, c)
	if err != nil || got.ContactsWindowDays != 90 || !slices.Equal(got.Events, cur.Events) || got.ConsentSHA256 != "c1" {
		t.Fatalf("got %+v, %v", got, err)
	}
	c.ConsentSHA256 = "c2"
	if got, _, _ := v3auth.Narrowed(cur, nil, c); got.ConsentSHA256 != "c2" {
		t.Fatalf("consent %q", got.ConsentSHA256)
	}
}

// A raise gives back an optional scope the admin had not given, with the window it was
// approved in; the update keeps the consent it was approved with (Raised takes no next).
func TestRaised(t *testing.T) {
	cur := grantOf()
	c := changeOf(cur)
	c.Permissions["billing.payments:read"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorAll}}
	c.ConsentSHA256 = "c2"
	until := time.Unix(1_900_000_000, 0)
	c.DevUntil = until
	got, err := v3auth.Raised(cur, c)
	if err != nil {
		t.Fatal(err)
	}
	if _, held := got.Permissions["billing.payments:read"]; !held || len(got.DeniedOptional) != 0 || got.ConsentSHA256 != "c2" || !got.DevUntil.Equal(until) {
		t.Fatalf("raised %+v", got)
	}
	c.Segments = map[string]v3auth.Segment{"users:read": {}}
	if _, err := v3auth.Raised(cur, c); !errors.Is(err, v3auth.ErrEmptySegment) {
		t.Fatalf("an empty segment: %v", err)
	}
	c = changeOf(cur)
	c.Permissions["bot:notices"] = addonauth.Permission{}
	if _, err := v3auth.Raised(cur, c); !errors.Is(err, v3auth.ErrNeedsScope) {
		t.Fatalf("the notices of a bot it does not hold: %v", err)
	}
}

// The handshake and the bot token go by the slot the build that runs takes: next when it is that
// build's, an update of the very image that runs once the host started the image in an epoch
// past the one it was approved in (the process before renews its token by current); the
// requests with a mat_ go by current until then.
func TestHandshakeGrant(t *testing.T) {
	cur, next := grantOf(), grantOf()
	next.Slot, next.ApprovedEpoch = v3auth.SlotNext, 7
	inst := v3auth.Install{Epoch: 7, RunningDigest: "sha256:old", Grant: &cur, Next: &next}
	if inst.HandshakeGrant() != &cur {
		t.Error("the same image in the epoch it was approved in: the handshake takes next")
	}
	inst.Epoch = 8
	if inst.HandshakeGrant() != &next {
		t.Error("the same image started anew: the handshake does not take next")
	}
	next.Digest = "sha256:new"
	if inst.HandshakeGrant() != &cur {
		t.Error("the build of current: the handshake takes next")
	}
	inst.RunningDigest = "sha256:new"
	if inst.HandshakeGrant() != &next {
		t.Error("the build of next: the handshake does not take it")
	}
	inst.Next = nil
	if inst.HandshakeGrant() != &cur {
		t.Error("without next: no grant")
	}
}

// The build of next runs once the host runs it by its manifest (§11.5): an update of the manifest
// alone keeps the image, so what tells the two builds apart is the manifest the host says it runs.
// The host goes back to the build before in an epoch later than all the update's, and that build
// takes nothing from next. A host that names no manifest leaves the epoch to tell them: past the
// one the update was approved in.
func TestRunsNext(t *testing.T) {
	const image, other = "sha256:image", "sha256:other"
	for _, c := range []struct {
		name            string
		nextDigest      string
		runs            string // the digest the host runs
		manifest        string // the manifest it says it runs that by
		epoch, approved int64
		want            bool
	}{
		{"the manifest alone changed, the host runs the update", image, image, "new", 8, 7, true},
		{"the same in the epoch it was approved in, approved again once it ran", image, image, "new", 8, 8, true},
		{"the manifest alone changed, the process before", image, image, "old", 7, 7, false},
		{"the host went back to the build before", image, image, "old", 10, 7, false},
		{"another image, the host runs the update", other, other, "new", 8, 7, true},
		{"another image, the host runs the build before", other, image, "old", 7, 7, false},
		{"another image, the host went back", other, image, "old", 10, 7, false},
		{"another image by a manifest the admin approved over", other, other, "between", 8, 7, false},
		{"no manifest named: the image in the epoch of the approval", image, image, "", 7, 7, false},
		{"no manifest named: the image in a later epoch", image, image, "", 8, 7, true},
		{"no manifest named: another image", other, other, "", 7, 7, true},
		{"nothing runs", image, "", "", 0, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			inst := v3auth.Install{Epoch: c.epoch, RunningDigest: c.runs, RunningManifestSHA256: c.manifest,
				Grant: &v3auth.GrantRecord{Slot: v3auth.SlotCurrent, Digest: image, ManifestSHA256: "old"},
				Next:  &v3auth.GrantRecord{Slot: v3auth.SlotNext, Digest: c.nextDigest, ManifestSHA256: "new", ApprovedEpoch: c.approved}}
			if got := inst.RunsNext(); got != c.want {
				t.Fatalf("RunsNext %t, want %t", got, c.want)
			}
		})
	}
	if (v3auth.Install{RunningDigest: image, RunningManifestSHA256: "new"}).RunsNext() {
		t.Error("an installation without next runs it")
	}
}

// The admin lifts his own suspensions alone (§4.9): of any other the refusal says what holds the grant,
// and of one whose developer mode is over that, whatever it was suspended for.
func TestCheckResume(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, reason := range []v3auth.SuspendReason{v3auth.SuspendAdmin, v3auth.SuspendEmergencyStop, v3auth.SuspendRevoked, v3auth.SuspendOutdated, v3auth.SuspendKeyRevoked, v3auth.SuspendDevMode} {
		err := v3auth.GrantRecord{State: v3auth.GrantSuspended, Reason: reason}.CheckResume(v3auth.InstallSuspended, now)
		var refused *v3auth.SuspendedError
		if own := reason == v3auth.SuspendAdmin || reason == v3auth.SuspendEmergencyStop; own != (err == nil) || !own && (!errors.As(err, &refused) || refused.Reason != reason) {
			t.Errorf("%s: %v", reason, err)
		}
	}
	var refused *v3auth.SuspendedError
	over := v3auth.GrantRecord{State: v3auth.GrantSuspended, Reason: v3auth.SuspendAdmin, DevUntil: now}
	if err := over.CheckResume(v3auth.InstallSuspended, now); !errors.As(err, &refused) || refused.Reason != v3auth.SuspendDevMode {
		t.Errorf("a developer mode that is over: %v", err)
	}
	var state *v3auth.StateError
	if err := (v3auth.GrantRecord{State: v3auth.GrantActive}).CheckResume(v3auth.InstallRunning, now); !errors.As(err, &state) || state.State != v3auth.InstallRunning {
		t.Errorf("a grant that is not suspended: %v", err)
	}
}
