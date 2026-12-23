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
	a.mustRun("publish", "--dir", a.dir)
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

func TestPublishRefusals(t *testing.T) {
	for want, spoil := range map[string]func(a *author, g *github){
		"has no signature":       func(a *author, _ *github) { _ = os.Remove(filepath.Join(a.dir, manifestFile+".sig")) },
		"does not sign":          func(a *author, _ *github) { a.write(manifestFile, a.read(manifestFile)+"\n") },
		"has a release already":  func(_ *author, g *github) { g.taken = true },
		"leads to another key":   func(a *author, _ *github) { a.rotateBack() },
		"the signature of mikan": func(a *author, _ *github) { a.rotateSign(); _ = os.Remove(filepath.Join(a.dir, rotateFile+".sig")) },
		"does not sign mikan.publisher": func(a *author, g *github) { // by another key than the last release has
			g.last = testManifest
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
	g.last = testManifest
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
	if got := reviewed(nil, prev); !slices.Equal(got, []string{"scope catalog:write", "egress to api.acme.dev:443"}) {
		t.Errorf("the first release: %q", got)
	}
	if got := reviewed(next, next); len(got) != 0 {
		t.Errorf("the same manifest: %q", got)
	}
}
