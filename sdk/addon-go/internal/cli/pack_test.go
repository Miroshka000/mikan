package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/keystore"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

const (
	builtDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	headCommit  = "9f2c4e1d7a3b5c6d7e8f9a0b1c2d3e4f5a6b7c8d"
	// pagesManifest is testManifest with pages, whose hash pack has to fill in.
	pagesManifest = `"contributes": {"ui": {"bundle": "sha256:4b1d2c3e5f60718293a4b5c6d7e8f9000112233445566778899aabbccddeeff0", "pages": [{"id": "stats", "title": {"en": "Stats"}}]}},
  "runtime": `
)

// buildTools is git of a repository on GitHub and docker, which writes metadata and then ends as
// build says.
func buildTools(calls *[]string, metadata string, build func() error) toolFunc {
	return func(_ context.Context, _ string, _ io.Writer, name string, args ...string) (string, error) {
		line := name + " " + strings.Join(args, " ")
		*calls = append(*calls, line)
		switch {
		case strings.HasPrefix(line, "git rev-parse"):
			return headCommit + "\n", nil
		case strings.HasPrefix(line, "git remote"):
			return "https://bob:secret-token@github.com/Acme/hello.git\n", nil
		case strings.HasPrefix(line, "git status"):
			return " M main.go\n", nil
		case name != "docker":
			return "", fmt.Errorf("unexpected %s", line)
		}
		for _, arg := range args {
			if path, ok := strings.CutPrefix(arg, "--metadata-file="); ok {
				if err := os.WriteFile(path, []byte(metadata), 0o600); err != nil {
					return "", err
				}
			}
		}
		return "", build()
	}
}

func newPacker(t *testing.T) *author {
	a := newAuthor(t)
	a.write(manifestFile, strings.Replace(testManifest, `"runtime": `, pagesManifest, 1))
	if err := os.MkdirAll(filepath.Join(a.dir, "ui", "dist"), 0o700); err != nil {
		t.Fatal(err)
	}
	a.write("ui/source.tsx", "not a page")
	a.write("ui/dist/index.html", "<!doctype html>")
	return a
}

// pack fills in the hash, the digest and the source, leaves the rest as the author wrote it, and
// what comes out can be signed.
func TestPack(t *testing.T) {
	a := newPacker(t)
	before := a.read(manifestFile)
	var calls []string
	a.tool = buildTools(&calls, `{"containerimage.digest": "`+builtDigest+`"}`, func() error {
		if p, err := openProject(a.dir); err != nil || p.checkBundle() != nil {
			t.Error("the image gets a manifest that does not name the pages next to it")
		}
		return nil
	})
	a.mustRun("pack", "--dir", a.dir)
	p, err := openProject(a.dir)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(before, `"digest": "sha256:`+testDigest, `"digest": "`+builtDigest, 1)
	want = strings.Replace(want, `"bundle": "sha256:`+testDigest, `"bundle": "`+p.manifest.Contributes.UI.Bundle, 1)
	want = strings.Replace(want, "}\n}\n", "},\n  \"source\": {\"repo\":\"github.com/Acme/hello\",\"commit\":\""+headCommit+"\"}\n}\n", 1)
	if got := a.read(manifestFile); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	build := calls[len(calls)-1]
	for _, part := range []string{"docker buildx build", "--platform=linux/amd64,linux/arm64", "--push", "--provenance=mode=max", "--tag=ghcr.io/acme/hello:1.0.0"} {
		if !strings.Contains(build, part) {
			t.Errorf("%s: no %s", build, part)
		}
	}
	printed := a.printed.String()
	if !strings.Contains(printed, "changes git has no commit of") || strings.Contains(printed, "is for linux") || strings.Contains(printed, "secret-token") {
		t.Errorf("printed: %s", printed)
	}
	a.mustRun("sign", "--dir", a.dir)

	a.mustRun("pack", "--dir", a.dir, "--platform", "linux/arm64")
	if !strings.Contains(a.printed.String(), "the image is for linux/arm64 alone") {
		t.Error("no warning of an image for one platform")
	}
}

// A build that fails leaves the project as it was, and one that ends well does not take back what
// the author has saved in the meantime.
func TestPackLeavesTheProject(t *testing.T) {
	good := `{"containerimage.digest": "` + builtDigest + `"}`
	unbuilt := ""
	for name, c := range map[string]struct {
		metadata, want string
		edit           bool
		err            error
	}{
		"docker fails": {good, "no builder", false, errors.New("no builder")},
		"no digest":    {`{}`, "no digest", false, nil},
		"an edit":      {good, "has been changed", true, nil},
	} {
		t.Run(name, func(t *testing.T) {
			a := newPacker(t)
			a.write(bundleFile, "the former bundle")
			want := a.read(manifestFile)
			a.tool = buildTools(new([]string), c.metadata, func() error {
				unbuilt = a.read(manifestFile)
				if c.edit {
					want = strings.Replace(a.read(manifestFile), "1.0.0", "1.0.1", 1)
					a.write(manifestFile, want)
				}
				return c.err
			})
			a.refused(c.want, "pack", "--dir", a.dir)
			if a.read(manifestFile) != want {
				t.Errorf("the manifest is\n%s", a.read(manifestFile))
			}
			if !c.edit && a.read(bundleFile) != "the former bundle" {
				t.Error("the bundle has not come back")
			}
			// A run that was killed, or whose end met an edit, leaves no digest of the build before.
			a.tool = nil
			a.write(manifestFile, unbuilt)
			_ = os.Remove(filepath.Join(a.dir, bundleFile))
			a.refused("runtime.digest of "+manifestFile+" is all zeros", "sign", "--dir", a.dir)
		})
	}
}

// Nothing is built from a project with a private key in it or with pages no bundle may have.
func TestPackRefusesBeforeTheBuild(t *testing.T) {
	for want, spoil := range map[string]func(a *author){
		"publisher.PEM is a private key": func(a *author) { a.writeKey("ui/publisher.PEM", rfcKey(t)) },
		"key.pem is a private key": func(a *author) {
			text, err := keystore.MarshalPEM(rfcKey(t))
			if err != nil {
				t.Fatal(err)
			}
			b := []byte{0xFF, 0xFE} // as > of Windows PowerShell 5.1 writes it
			for _, c := range text {
				b = append(b, c, 0)
			}
			a.write("key.pem", string(b))
		},
		"app.tsx":                func(a *author) { a.write("ui/dist/app.tsx", "") },
		"CRLF":                   func(a *author) { a.write(manifestFile, strings.ReplaceAll(a.read(manifestFile), "\n", "\r\n")) },
		"neither ui/dist nor ui": func(a *author) { _ = os.RemoveAll(filepath.Join(a.dir, "ui")) },
	} {
		a := newPacker(t)
		spoil(a)
		before := a.read(manifestFile)
		a.tool = func(_ context.Context, _ string, _ io.Writer, name string, _ ...string) (string, error) {
			t.Errorf("%s: %s has run", want, name)
			return "", errors.New("no")
		}
		a.refused(want, "pack", "--dir", a.dir)
		if a.read(manifestFile) != before {
			t.Errorf("%s: the manifest has changed", want)
		}
	}
}

// docker builds a project named by a link whole, so the look for a key goes through the link too.
func TestPackRefusesAKeyBehindALink(t *testing.T) {
	a := newPacker(t)
	a.writeKey("publisher.pem", rfcKey(t))
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(a.dir, link); err != nil {
		t.Skip(err) // Windows without the right to make links
	}
	a.tool = buildTools(new([]string), "", func() error {
		t.Error("the build has started")
		return nil
	})
	a.refused("publisher.pem is a private key", "pack", "--dir", link)
}

// An addon of one's own server gets its bundle alone: its image is built there.
func TestPackLocal(t *testing.T) {
	a := newPacker(t)
	text := strings.Replace(a.read(manifestFile), "acme/hello\"", "local/hello\"", 1)
	start, end := strings.Index(text, `  "publisher"`), strings.Index(text, `  "engines"`)
	a.write(manifestFile, text[:start]+text[end:])
	a.mustRun("pack", "--dir", a.dir) // a.tool is nil: a program would panic
	if p, err := openProject(a.dir); err != nil || p.checkBundle() != nil {
		t.Errorf("the pages are not packed: %v", err)
	}
}

// The oldest API is the newest since of what the addon does not go without. The contract here is
// one of 3.1 and 3.2, with the names of the real one.
func TestOldestAPI(t *testing.T) {
	c := catalog{
		scopes: map[string]contract.Scope{"users:read": {Since: "3.0"}, "accounts:identity": {Since: "3.1"}},
		points: map[string]string{"events": "3.0", "accounts.identity": "3.1", "jobs": "3.2"},
		events: map[string]string{"user.created": "3.0", "user.moved": "3.10"},
	}
	job, optionalJob := manifest.Job{ID: "a"}, manifest.Job{ID: "b", Optional: true}
	for name, w := range map[string]struct {
		m    manifest.Manifest
		want string
	}{
		"nothing":          {manifest.Manifest{}, "3.0"},
		"a scope":          {manifest.Manifest{Permissions: []manifest.Permission{{Scope: "users:read"}, {Scope: "accounts:identity"}}}, "3.1"},
		"a point":          {manifest.Manifest{Contributes: manifest.Contributes{Identity: &manifest.Identity{}, Paths: []string{"identity"}}}, "3.1"},
		"an optional one":  {manifest.Manifest{Contributes: manifest.Contributes{Identity: &manifest.Identity{Optional: true}, Paths: []string{"identity"}}}, "3.0"},
		"a list":           {manifest.Manifest{Contributes: manifest.Contributes{Jobs: []manifest.Job{optionalJob, job}, Paths: []string{"jobs"}}}, "3.2"},
		"an optional list": {manifest.Manifest{Contributes: manifest.Contributes{Jobs: []manifest.Job{optionalJob}, Paths: []string{"jobs"}}}, "3.0"},
		"an event": {manifest.Manifest{Permissions: []manifest.Permission{{Scope: "accounts:identity"}}, Contributes: manifest.Contributes{
			Events: &manifest.Events{Subscribe: []string{"user.created", "user.moved", "x.acme.a.b"}}, Paths: []string{"events.subscribe"}}}, "3.10"},
	} {
		if got, _, err := c.oldestAPI(&w.m); err != nil || got != w.want {
			t.Errorf("%s: %s, %v, want %s", name, got, err, w.want)
		}
	}
	if _, _, err := c.oldestAPI(&manifest.Manifest{Permissions: []manifest.Permission{{Scope: "users:raed"}}}); err == nil {
		t.Error("a scope there is not is taken")
	}
}

// Every path of contributes has a point of the contract, and the host's needs go by the paths.
func TestContractCatalog(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "addons-v3", "manifests", "valid", "full.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	paths := m.Contributes.Paths
	m.Contributes = manifest.Contributes{Paths: paths, Hooks: []manifest.Hook{{}}, Jobs: []manifest.Job{{}}, Routes: []manifest.Route{{}}}
	if version, _, err := contractCatalog().oldestAPI(m); err != nil || version != "3.1" {
		t.Errorf("%s, %v; want 3.1, which accounts.identity needs", version, err)
	}
	if needs := contractCatalog().hostNeeds(m); !slices.Contains(needs, "egress") || !slices.Contains(needs, "node-addons") {
		t.Errorf("the host needs %v", needs)
	}
}

func TestRepoOf(t *testing.T) {
	for remote, want := range map[string]string{
		"https://github.com/acme/hello.git":           "github.com/acme/hello",
		"https://token@GitHub.com/acme/hello/":        "github.com/acme/hello",
		"git@github.com:acme/hello.git":               "github.com/acme/hello",
		"ssh://git@git.acme.dev:2222/group/sub/hello": "git.acme.dev/group/sub/hello",
		`C:\work\hello`:                               "",
		"../hello":                                    "",
		"file:///srv/hello.git":                       "",
	} {
		if got, ok := repoOf(remote); got != want || ok != (want != "") {
			t.Errorf("%s: %q, %v", remote, got, ok)
		}
	}
}

// The programs the CLI starts do not get the publisher's key, and what they say of a failure is in
// the error.
func TestRunTool(t *testing.T) {
	if os.Getenv("MIKAN_TEST_CHILD") != "" {
		_, _ = fmt.Fprintf(os.Stderr, "key=%q", os.Getenv(keystore.EnvKey))
		os.Exit(3)
	}
	t.Setenv("MIKAN_TEST_CHILD", "1")
	t.Setenv(keystore.EnvKey, "the private key")
	_, err := runTool(context.Background(), t.TempDir(), nil, os.Args[0], "-test.run=^TestRunTool$")
	var failed *toolError
	if !errors.As(err, &failed) || failed.stderr != `key=""` {
		t.Errorf("%v", err)
	}
}
