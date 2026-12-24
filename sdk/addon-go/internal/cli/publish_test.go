package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/keystore"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// github is gh of a repository whose latest release, v0.9.0, has the manifest last.
type github struct {
	last  string
	taken bool
	// tagged is the commit of the tag of the version, "" while there is no such tag.
	tagged string
	// topics answers gh repo view.
	topics  string
	created []string
	edited  bool
}

func (g *github) run(_ context.Context, _ string, _ io.Writer, name string, args ...string) (string, error) {
	noRelease := &toolError{name: name, stderr: ghNoRelease, err: errors.New("exit status 1")}
	args = slices.DeleteFunc(slices.Clone(args), func(arg string) bool { return strings.HasPrefix(arg, "--repo=") })
	switch command := args[0] + " " + args[1]; {
	case name != "gh":
		return "", errors.New("unexpected " + name)
	case args[0] == "api":
		if g.tagged == "" {
			return "", &toolError{name: name, stderr: "gh: No commit found for SHA: v (HTTP 422)", err: errors.New("exit status 1")}
		}
		return g.tagged + "\n", nil
	case command == "release view" && len(args) == 4:
		if !g.taken {
			return "", noRelease
		}
		return `{"tagName": "` + args[3] + `", "assets": []}`, nil
	case command == "release view":
		if g.last == "" {
			return "", noRelease
		}
		return `{"tagName": "v0.9.0", "assets": [{"name": "mikan.addon.json"}]}`, nil
	case command == "release download":
		dir := strings.TrimPrefix(args[len(args)-1], "--dir=")
		return "", os.WriteFile(filepath.Join(dir, manifestFile), []byte(g.last), 0o600)
	case command == "release create":
		g.created = args[2:]
		return "", nil
	case command == "repo view":
		return `{"repositoryTopics": ` + g.topics + `}`, nil
	case command == "repo edit":
		g.edited = true
		return "", &toolError{name: name, stderr: "HTTP 403", err: errors.New("exit status 1")}
	}
	return "", errors.New("unexpected " + strings.Join(args, " "))
}

func newPublisher(t *testing.T) (*author, *github) {
	a, g := newAuthor(t), &github{topics: "null"}
	a.tool = g.run
	a.mustRun("sign", "--dir", a.dir)
	return a, g
}

// The release has the signed files by their names and nothing else of the project; the topic is no
// reason to fail once the release is out.
func TestPublish(t *testing.T) {
	a, g := newPublisher(t)
	a.writeKey("publisher.pem", rfcKey(t))
	if out := a.mustRun("publish", "--dir", a.dir); strings.Contains(out, "Nothing new") || !strings.Contains(out, "every new addon is looked at") {
		t.Errorf("the first release: %s", out)
	}
	if want := []string{"v1.0.0", manifestFile, manifestFile + ".sig", "--title=v1.0.0", "--generate-notes"}; !slices.Equal(g.created, want) {
		t.Errorf("gh release create %q, want %q", g.created, want)
	}
	if !g.edited || !strings.Contains(a.printed.String(), "topic mikan-addon") {
		t.Error("a repository without the topic gets neither it nor a warning")
	}

	a.write(manifestFile, strings.NewReplacer(`"1.0.0"`, `"1.1.0-rc.1"`, `"runtime": `,
		`"source": {"repo": "github.com/acme/hello", "commit": "`+headCommit+`"}, "runtime": `).Replace(testManifest))
	a.mustRun("sign", "--dir", a.dir)
	g.topics, g.edited = `[{"name": "mikan-addon"}]`, false
	a.mustRun("publish", "--dir", a.dir)
	if !slices.Contains(g.created, "--prerelease") || !slices.Contains(g.created, "--target="+headCommit) || g.edited {
		t.Errorf("gh release create %q, topic changed: %v", g.created, g.edited)
	}
}

// Asked before pack, publish tells of a version that is out, and makes nothing: no signature is needed yet.
func TestPublishCheck(t *testing.T) {
	a, g := newAuthor(t), &github{topics: "null"}
	a.tool = g.run
	if out := a.mustRun("publish", "--check", "--dir", a.dir); !strings.Contains(out, "1.0.0 has no release yet") {
		t.Errorf("a new version: %s", out)
	}
	g.taken = true
	a.refused("has a release already", "publish", "--check", "--dir", a.dir)
	if g.created != nil || g.edited {
		t.Error("a check has published")
	}
}

func TestPublishRefusals(t *testing.T) {
	for want, spoil := range map[string]func(a *author, g *github){
		"has no signature":      func(a *author, _ *github) { _ = os.Remove(filepath.Join(a.dir, manifestFile+".sig")) },
		"does not sign":         func(a *author, _ *github) { a.write(manifestFile, a.read(manifestFile)+"\n") },
		"has a release already": func(_ *author, g *github) { g.taken = true },
		"the tag v1.0.0 is on": func(a *author, g *github) {
			a.write(manifestFile, strings.Replace(testManifest, `"runtime": `, `"source": {"repo": "github.com/acme/hello", "commit": "`+headCommit+`"}, "runtime": `, 1))
			a.mustRun("sign", "--dir", a.dir)
			g.tagged = strings.Repeat("e", 40)
		},
		"leads to another key":   func(a *author, _ *github) { a.rotateBack() },
		"the signature of mikan": func(a *author, _ *github) { a.rotateSign(); _ = os.Remove(filepath.Join(a.dir, rotateFile+".sig")) },
		"does not sign mikan.publisher": func(a *author, g *github) { // by another key than the last release has
			g.last = otherVersion
			own := a.read(manifestFile + ".sig")
			a.rotateSign()
			a.write(rotateFile+".sig", own)
		},
	} {
		a, g := newPublisher(t)
		spoil(a, g)
		a.refused(want, "publish", "--dir", a.dir)
		if g.created != nil {
			t.Errorf("%s: published", want)
		}
	}
}

// otherVersion is testManifest as a release before had it, with an image of its own.
var otherVersion = strings.NewReplacer("1.0.0", "0.9.0", testDigest, strings.Repeat("1", 64)).Replace(testManifest)

// A new version goes out with the image of the last one only when its author says so.
func TestPublishNeedsANewImage(t *testing.T) {
	a, g := newPublisher(t)
	g.last = strings.Replace(testManifest, "1.0.0", "0.9.0", 1)
	a.refused("is that of the last release, 0.9.0", "publish", "--dir", a.dir)
	if g.created != nil {
		t.Error("published all the same")
	}
	a.mustRun("publish", "--dir", a.dir, "--same-image")
	g.last, g.created = otherVersion, nil
	a.mustRun("publish", "--dir", a.dir)
	if g.created == nil {
		t.Error("a version with an image of its own is not published")
	}
}

// rotateSign changes the key and signs the manifest by the new one.
func (a *author) rotateSign() {
	a.mustRun("rotate", "--dir", a.dir)
	a.mustRun("sign", "--dir", a.dir)
}

// rotateBack leaves the document of a rotation next to a manifest that has the old key again.
func (a *author) rotateBack() {
	before, sig := a.read(manifestFile), a.read(manifestFile+".sig")
	a.rotateSign()
	a.write(manifestFile, before)
	a.write(manifestFile+".sig", sig)
}

// A new key is a review of its own unless the rotation of the release leads to it from the key of
// the last one.
func TestPublishNewKey(t *testing.T) {
	const newPublisherNote = "a new publisher"
	a, g := newPublisher(t)
	g.last = otherVersion
	a.rotateSign()
	if out := a.mustRun("publish", "--dir", a.dir); strings.Contains(out, newPublisherNote) || !strings.Contains(out, "Nothing new") {
		t.Errorf("with a rotation: %s", out)
	}
	if !slices.Contains(g.created, rotateFile) || !slices.Contains(g.created, rotateFile+".sig") {
		t.Errorf("gh release create %q, without the rotation", g.created)
	}
	for _, name := range []string{rotateFile, rotateFile + ".sig"} {
		if err := os.Remove(filepath.Join(a.dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	old := addontrust.Fingerprint(keystore.PublicOf(rfcKey(t)))
	if out := a.mustRun("publish", "--dir", a.dir); !strings.Contains(out, newPublisherNote) || !strings.Contains(out, old) {
		t.Errorf("without a rotation: %s", out)
	}
}

func TestReviewed(t *testing.T) {
	prev := &manifest.Manifest{
		Permissions: []manifest.Permission{{Scope: "users:write", Objects: "own"}, {Scope: "catalog:write"}},
		Egress:      []manifest.EgressRule{{Host: "api.acme.dev", Ports: []int{443}}},
	}
	next := &manifest.Manifest{
		Permissions: []manifest.Permission{{Scope: "users:write", Objects: "all"}, {Scope: "catalog:write"}, {Scope: "users:grant"}, {Scope: "bot:holder"},
			{Scope: "users:read", Fields: []string{"pii"}}, {Scope: "service:read"}, {Scope: "users.link:read"}},
		Egress:      []manifest.EgressRule{{Host: "api.acme.dev", Ports: []int{443, 8443}}, {Host: "new.acme.dev", Ports: []int{443}}},
		Contributes: manifest.Contributes{Bot: &manifest.Bot{Links: []string{"acme.dev"}}},
	}
	want := []string{"scope users:write with objects all", "scope users:grant", "scope bot:holder", "scope users:read with fields pii",
		"scope users.link:read, which the registry does not take", "egress to api.acme.dev:8443", "egress to new.acme.dev:443", "links of the bot to acme.dev"}
	if got := reviewed(prev, next); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := reviewed(nil, prev); len(got) != 3 || !strings.HasPrefix(got[0], "the addon itself") || !slices.Equal(got[1:], []string{"scope catalog:write", "egress to api.acme.dev:443"}) {
		t.Errorf("the first release: %q", got)
	}
	if got := reviewed(next, next); len(got) != 0 {
		t.Errorf("the same manifest: %q", got)
	}
}

// A scope the last release had is reviewed again when the new version widens it, and not when it
// narrows it or spells out a default.
func TestReviewedWidened(t *testing.T) {
	grant := func(objects string, days int64) manifest.Permission {
		p := manifest.Permission{Scope: "users:grant", Objects: objects}
		if days > 0 {
			p.Limits = map[string]manifest.Limit{"days_per_day": {N: days}}
		}
		return p
	}
	size := func(text string) manifest.Permission {
		return manifest.Permission{Scope: "users:grant", Limits: map[string]manifest.Limit{"bytes_per_day": {Size: text}}}
	}
	read := func(objects string) manifest.Permission {
		return manifest.Permission{Scope: "users:read", Objects: objects}
	}
	type asks []manifest.Permission
	for name, c := range map[string]struct {
		prev, next asks
		want       string
	}{
		"all instead of subject":          {asks{grant("subject", 0)}, asks{grant("all", 0)}, "scope users:grant with objects all instead of subject"},
		"all instead of the default":      {asks{grant("", 0)}, asks{grant("all", 0)}, "scope users:grant with objects all instead of subject"},
		"other objects":                   {asks{grant("own", 0)}, asks{grant("contacts", 0)}, "scope users:grant with objects contacts instead of own"},
		"a default spelt out":             {asks{grant("", 0)}, asks{grant("subject", 30)}, ""},
		"narrower":                        {asks{grant("all", 90)}, asks{grant("own", 0)}, ""},
		"a higher limit":                  {asks{grant("", 0)}, asks{grant("", 31)}, "scope users:grant with a higher limit days_per_day"},
		"back to a higher default":        {asks{grant("", 5)}, asks{grant("", 0)}, "scope users:grant with a higher limit days_per_day"},
		"a larger size":                   {asks{size("900MiB")}, asks{size("1.5GiB")}, "scope users:grant with a higher limit bytes_per_day"},
		"a smaller size":                  {asks{size("1GiB")}, asks{size("900MiB")}, ""},
		"a new scope for all":             {nil, asks{grant("all", 0)}, "scope users:grant with objects all"},
		"a segment":                       {nil, asks{read("segment")}, ""},
		"a segment the addon may move to": {asks{read("segment")}, asks{read("segment"), {Scope: "users:annotate"}}, "scope users:read with objects segment, which counts as all"},
		"all instead of such a segment":   {asks{grant("segment", 0)}, asks{grant("all", 0)}, "scope users:grant with objects all instead of segment"},
		"a scope never taken, again":      {asks{{Scope: "users.link:read"}}, asks{{Scope: "users.link:read"}}, ""},
	} {
		got := reviewed(&manifest.Manifest{Permissions: c.prev}, &manifest.Manifest{Permissions: c.next})
		if c.want == "" && len(got) != 0 || c.want != "" && (len(got) != 1 || !strings.HasPrefix(got[0], c.want)) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
