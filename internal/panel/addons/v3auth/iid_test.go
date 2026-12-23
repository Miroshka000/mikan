package v3auth_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3auth"
)

const (
	acmeFP  = "SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ"
	otherFP = "SHA256:giszrYfBSKCiClunzV68qmjTahjnqtFlVUkD9SyoJ1c"
)

// hostID is the id grammar of the host (installer/src/addon/validate.rs valid_id): what an
// iid must be to run.
var hostID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// The suffixes below are base32 of sha256("<ref>|<fingerprint>") computed apart from the
// code (Python's hashlib and base64), in lower case.
func TestIIDCandidatesAreTheNameThenItsSuffixes(t *testing.T) {
	got, ok := v3auth.IIDCandidates("acme/referrals", acmeFP, v3auth.SourceRegistry)
	if !ok {
		t.Fatal("a valid ref has no candidates")
	}
	const suffix = "pncmrgkfngu7bkvhdmuvloyd574nnvpkgnx6gms2yxk2jmnwxkga"
	want := []string{"referrals", "referrals-pncm", "referrals-pncmr", "referrals-pncmrg"}
	if !slices.Equal(got[:len(want)], want) {
		t.Fatalf("first candidates %q, want %q", got[:len(want)], want)
	}
	// The suffix grows to 30 characters, the name giving way past 31-k of its own.
	last := got[len(got)-1]
	if len(got) != 28 || last != "r-"+suffix[:30] {
		t.Fatalf("%d candidates ending with %q", len(got), last)
	}
	if got[18] != "referrals-"+suffix[:21] || got[19] != "referrals-"+suffix[:22] || got[20] != "referral-"+suffix[:23] {
		t.Fatalf("where the name gives way: %q", got[18:21])
	}
	for _, c := range got {
		if !hostID.MatchString(c) {
			t.Errorf("candidate %q is no id of the host", c)
		}
	}
	if len(slices.Compact(slices.Sorted(slices.Values(got)))) != len(got) {
		t.Errorf("repeated candidates: %q", got)
	}
}

// A name of 32 characters is an iid as it is; with a suffix it is cut to stay within 32.
func TestIIDCandidatesOfALongName(t *testing.T) {
	name := strings.Repeat("a", 32)
	got, ok := v3auth.IIDCandidates("acme/"+name, acmeFP, v3auth.SourceRegistry)
	const suffix = "5vq63zean34zeihtqphpc75dubfxsnepsfhyogsa627chohf5ida"
	if !ok || got[0] != name || got[1] != name[:27]+"-"+suffix[:4] || got[len(got)-1] != "a-"+suffix[:30] {
		t.Fatalf("candidates %q", got)
	}
	for _, c := range got {
		if len(c) > 32 {
			t.Errorf("candidate %q is longer than 32", c)
		}
	}
}

// Another key of the same ref is another pair (T9): the suffix comes from the pair, so it
// differs, and an unsigned local addon has a suffix of its own too.
func TestIIDCandidatesOfAnotherKey(t *testing.T) {
	acme, _ := v3auth.IIDCandidates("acme/referrals", acmeFP, v3auth.SourceRegistry)
	other, _ := v3auth.IIDCandidates("acme/referrals", otherFP, v3auth.SourceRegistry)
	if other[0] != "referrals" || other[1] != "referrals-llyl" || acme[1] == other[1] {
		t.Fatalf("candidates of another key %q", other[:2])
	}
	local, ok := v3auth.IIDCandidates("local/subs", "", v3auth.SourceLocal)
	if !ok || local[0] != "subs" || local[1] != "subs-fisv" {
		t.Fatalf("candidates of an unsigned local addon %q", local[:2])
	}
}

// The seven names the official addons ran under in v1 and v2 go to the catalog's getmikan/*
// alone (§2.2): neither another namespace nor getmikan/* from anywhere but the catalog, which
// §2.1 refuses before, takes them.
func TestIIDCandidatesKeepTheOfficialNames(t *testing.T) {
	for _, name := range []string{"telegram", "cardlink", "cryptobot", "platega", "rollypay", "tribute", "yookassa"} {
		for ref, source := range map[string]v3auth.SourceKind{"acme/" + name: v3auth.SourceRegistry, "local/" + name: v3auth.SourceLocal,
			"getmikan/" + name: v3auth.SourceRegistry} {
			got, ok := v3auth.IIDCandidates(ref, acmeFP, source)
			if !ok || slices.Contains(got, name) || !strings.HasPrefix(got[0], name+"-") {
				t.Errorf("%s from %s: candidates %q", ref, source, got[:2])
			}
			if !v3auth.ReservedIID(ref, source, name) || v3auth.ReservedIID(ref, source, got[0]) {
				t.Errorf("%s from %s: %s reserved %t, %s reserved %t", ref, source, name, v3auth.ReservedIID(ref, source, name), got[0],
					v3auth.ReservedIID(ref, source, got[0]))
			}
		}
		got, ok := v3auth.IIDCandidates("getmikan/"+name, acmeFP, v3auth.SourceCatalog)
		if !ok || got[0] != name || v3auth.ReservedIID("getmikan/"+name, v3auth.SourceCatalog, name) {
			t.Errorf("getmikan/%s: candidates %q", name, got[:1])
		}
	}
	got, _ := v3auth.IIDCandidates("acme/telegram", acmeFP, v3auth.SourceRegistry)
	if got[0] != "telegram-dag2" {
		t.Errorf("acme/telegram takes %q first", got[0])
	}
}

// The API has the list of builds where the card of an installation of that name would be.
func TestIIDCandidatesKeepThePathsOfTheAPI(t *testing.T) {
	if got, ok := v3auth.IIDCandidates("local/builds", "", v3auth.SourceLocal); !ok || !strings.HasPrefix(got[0], "builds-") {
		t.Errorf("local/builds: candidates %q", got)
	}
}

// A ref of no publisher or no name by §2.1 has no iid.
func TestIIDCandidatesRefuseWhatIsNoRef(t *testing.T) {
	for _, ref := range []string{"", "referrals", "acme/", "/referrals", "acme/Referrals", "acme/1referrals", "acme/r",
		"acme/" + strings.Repeat("a", 33), "acme/refer_rals", "Acme/referrals", "acme/referrals/x", "a/referrals"} {
		if got, ok := v3auth.IIDCandidates(ref, acmeFP, v3auth.SourceRegistry); ok {
			t.Errorf("%q: candidates %q", ref, got)
		}
	}
}
