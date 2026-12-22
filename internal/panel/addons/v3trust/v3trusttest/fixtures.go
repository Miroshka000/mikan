package v3trusttest

import (
	"crypto/ed25519"
	"time"

	"mikan/internal/panel/addons/v3auth"
)

// Now is the time the fixtures are of: a week of freshness and more ahead of them.
var Now = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

// The refs of the fixtures the tests speak of.
const (
	Telegram  = "getmikan/telegram"
	YooKassa  = "getmikan/yookassa"
	Referrals = "acme/referrals"
	Notes     = "beta/notes"
	Tools     = "solo/tools"
)

// SourceID is the source of the fixtures as addon_sources would have it.
const SourceID = 7

// keys are the test keys of names, in their order.
func keys(names ...string) []ed25519.PrivateKey {
	out := make([]ed25519.PrivateKey, len(names))
	for i, name := range names {
		out[i] = Key(name)
	}
	return out
}

// Catalog is an official catalog at now, its freshness signed the day before: the bot, whose
// publisher changed the key once since the one the build pins, and a payment provider.
func Catalog(now time.Time) Release {
	return Release{
		Kind: v3auth.SourceCatalog, Key: Key("catalog"), Publisher: Key("getmikan"), Seq: 412, Expires: now.AddDate(0, 0, 150),
		Timestamp: Timestamp{Key: Key("catalog freshness"), Seq: now.AddDate(0, 0, -1).Unix(), Expires: now.AddDate(0, 0, 6)},
		Addons: []Addon{
			{Ref: Telegram, IID: "telegram", Keys: keys("getmikan", "getmikan 2"), MinSafe: "3.0.1",
				Versions: []Version{{Version: "3.0.0", Signer: Key("getmikan")}, {Version: "3.0.1", Signer: Key("getmikan")}, {Version: "3.0.2"}},
				Revoked:  []Revoked{{What: "3.0.0", Reason: "token leaked into the log"}}},
			{Ref: YooKassa, IID: "yookassa", Keys: keys("getmikan", "getmikan 2"), Versions: []Version{{Version: "3.0.0", Payment: true}}},
		},
		RevokedKeys: []Revoked{{What: Fingerprint(Key("stolen")), Reason: "key leaked"}},
		RevokedRefs: []Revoked{{What: "getmikan/rollypay", Reason: "the provider closed"}},
	}
}

// Registry is the registry of community addons at now: a publisher of two rotations with a
// version signed by each key, and one that never changed the key.
func Registry(now time.Time) Release {
	return Release{
		Kind: v3auth.SourceRegistry, Key: Key("registry"), Seq: 1077, Expires: now.AddDate(0, 0, 6),
		Addons: []Addon{
			{Ref: Referrals, Keys: keys("acme", "acme 2", "acme 3"), Versions: []Version{
				{Version: "1.2.0", Signer: Key("acme")}, {Version: "1.3.0", Signer: Key("acme 2")}, {Version: "1.4.0"}}},
			{Ref: Notes, Keys: keys("beta"), MinSafe: "2.0.0-rc.1", Versions: []Version{{Version: "1.9.0"}, {Version: "2.0.0-rc.2"}, {Version: "2.0.0"}},
				Revoked: []Revoked{{What: "2.0.0-rc.2", Reason: "lost data"}}},
		},
		RevokedRefs: []Revoked{{What: "evil/stealer", Reason: "sends subscription links away"}},
	}
}

// Source is a source the admin added, at now: an addon of its own and one of a namespace the
// registry has, by the same author.
func Source(now time.Time) Release {
	return Release{
		Kind: v3auth.SourceThirdParty, SourceID: SourceID, Key: Key("source"), Seq: 18, Expires: now.AddDate(0, 0, 25),
		Addons: []Addon{
			{Ref: Tools, Keys: keys("solo"), Versions: []Version{{Version: "0.1.0"}, {Version: "0.2.0"}}},
			{Ref: Referrals, Keys: keys("acme", "acme 2", "acme 3"), Versions: []Version{{Version: "1.4.1"}}},
		},
	}
}

// fixturesComment opens origins.json of testdata/addons-v3/chains.
const fixturesComment = "What the catalog, the registry of community addons and a source the admin added publish (spec §2.4), each in its folder as its release has it, signed with test keys. The panel (internal/panel/addons/v3trust) and the host check the same bytes: origins has the key that signs each root and, of the catalog, the key of getmikan pinned in the build; now is the time the documents are of. The seed of a test key is the sha256 of the text «mikan addons v3 test key: » and its name. Written by go test ./internal/panel/addons/v3trust -run TestFixturesAreCurrent -update. The bytes are signed: no reader or editor may change a line ending in them."

// fixtureKeys are the names of the test keys the fixtures are signed with.
var fixtureKeys = []string{"catalog", "catalog freshness", "getmikan", "getmikan 2", "registry", "acme", "acme 2", "acme 3", "beta", "source", "solo"}

// FixtureFiles are the files of testdata/addons-v3/chains by their slash path there.
func FixtureFiles() map[string][]byte {
	origins, files := Doc{}, map[string][]byte{}
	for name, r := range map[string]Release{"catalog": Catalog(Now), "registry": Registry(Now), "source": Source(Now)} {
		origin := Doc{"key": KeyText(r.Key)}
		if r.Publisher != nil {
			origin["publisher"] = KeyText(r.Publisher)
		}
		origins[name] = origin
		for file, body := range r.Files() {
			files[name+"/"+file] = body
		}
	}
	testKeys := Doc{}
	for _, name := range fixtureKeys {
		testKeys[name] = Doc{"key": KeyText(Key(name)), "fp": Fingerprint(Key(name))}
	}
	files["origins.json"] = Write(Doc{"_comment": fixturesComment, "now": Time(Now), "origins": origins, "keys": testKeys})
	return files
}
