package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/keystore"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

const (
	templateHolder = "holder"
	templatePage   = "page"
	templateEvents = "events"

	// ghcr is the registry a workflow of GitHub pushes to without a secret of its own.
	ghcr = "ghcr.io"
	// dockerHub is the registry of an image whose name has none.
	dockerHub = "docker.io"
	// localImages is where mikan addon build puts the image of a local addon.
	localImages = "mikan-local/"
	// noDigest stands in a manifest for a hash pack has not written yet, in a new project and while
	// an image is built; sign refuses it.
	noDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
)

// language is what a project is written in: its main file, and the command that fetches the SDK.
type language struct{ main, lock string }

var languages = map[string]language{
	"go": {"main.go", "go mod tidy"},
	"ts": {"main.ts", "npm install"},
	"py": {"main.py", "pip install -r requirements.txt"},
}

// sdkPattern is a released version of the SDKs; mikan-addon built from a commit has none.
var sdkPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?$`)

// blueprint is what the templates of a project are filled in with. Ref, Image and Key have passed
// the manifest's schema, and SDK sdkPattern, so none of them needs an escape in any of the files.
type blueprint struct {
	Lang, Template string
	Ref, NS, Name  string
	Image, Key     string
	SDK            string
	Local          bool
}

func (b *blueprint) Page() bool   { return b.Template == templatePage }
func (b *blueprint) Main() string { return languages[b.Lang].main }
func (b *blueprint) Lock() string { return languages[b.Lang].lock }
func (b *blueprint) GHCR() bool   { return b.Registry() == ghcr }

// Registry is the host of the image.
func (b *blueprint) Registry() string {
	if host, _, _ := strings.Cut(b.Image, "/"); strings.ContainsAny(host, ".:") {
		return host
	}
	return dockerHub
}

// PythonSDK is the version of the SDK as PyPI writes it: 1.0.0-rc.1 is 1.0.0rc1 there.
func (b *blueprint) PythonSDK() string { return strings.Replace(b.SDK, "-rc.", "rc", 1) }

func runInit(_ context.Context, a *App, args []string) error {
	flags := a.newFlags("init")
	b := &blueprint{}
	flags.StringVar(&b.Lang, "lang", "", "the language: go, ts or py")
	flags.StringVar(&b.Template, "template", "", "what the addon begins as: holder (it runs the bot), page (a page of the admin panel) or events (it follows what happens)")
	flags.BoolVar(&b.Local, "local", false, "an addon for your own server, without a publisher and a signature; its argument is a <name> alone")
	flags.StringVar(&b.Image, "image", "", "the image pack pushes, without a tag (default ghcr.io/<ns>/<name>)")
	flags.StringVar(&b.SDK, "sdk", a.Version, "the version of the SDK")
	dir := flags.String("dir", "", "the folder of the project, a new or an empty one (default <name>)")
	keyFile := flags.String("key-file", "", "a PEM file with the publisher's key, instead of the key store")
	rest, err := parse(flags, args, "<ns>/<name>")
	if err != nil {
		return err
	}
	if err := b.name(rest[0]); err != nil {
		return err
	}
	if err := b.check(); err != nil {
		return err
	}
	if *dir == "" {
		*dir = b.Name
	}
	if err := checkEmpty(*dir); err != nil {
		return err
	}
	if !b.Local {
		if b.Key, err = a.publicKeyOf(b.NS, *keyFile); err != nil {
			return err
		}
	}
	files, err := b.files()
	if err != nil {
		return err
	}
	if err := writeNew(*dir, files); err != nil {
		return err
	}
	a.say("%s is in %s, %d files. README.md there says what comes next, first of all: %s", b.Ref, *dir, len(files), b.Lock())
	return nil
}

// name takes the argument of init and gives the image its default.
func (b *blueprint) name(arg string) error {
	if b.Local {
		if strings.Contains(arg, "/") {
			return &usageError{"with --local the argument is the <name> alone: the addon is " + localNS + "/<name>"}
		}
		if b.Image != "" {
			return &usageError{"--image does not go with --local: mikan addon build names the image itself"}
		}
		b.Ref, b.NS, b.Name, b.Image = localNS+"/"+arg, localNS, arg, localImages+arg
		return nil
	}
	ns, name, ok := strings.Cut(arg, "/")
	if !ok {
		return &usageError{fmt.Sprintf("%q is no <ns>/<name>; an addon for your own server is made with --local", arg)}
	}
	if err := checkNS(ns); err != nil {
		return err
	}
	b.Ref, b.NS, b.Name = arg, ns, name
	if b.Image == "" {
		b.Image = ghcr + "/" + arg
	}
	return nil
}

// check holds what the author gave to its form before any of it gets into a file.
func (b *blueprint) check() error {
	if _, ok := languages[b.Lang]; !ok {
		return &usageError{fmt.Sprintf("--lang is go, ts or py, not %q", b.Lang)}
	}
	if !slices.Contains([]string{templateHolder, templatePage, templateEvents}, b.Template) {
		return &usageError{fmt.Sprintf("--template is holder, page or events, not %q", b.Template)}
	}
	if !sdkPattern.MatchString(b.SDK) {
		return &usageError{fmt.Sprintf("%q is no released version of the SDK: name one with --sdk, such as 1.0.0", b.SDK)}
	}
	return b.checkNames()
}

// checkNames has the manifest's own schema judge ref and image.
func (b *blueprint) checkNames() error {
	text := map[string]string{"en": b.Name}
	raw, err := json.Marshal(map[string]any{
		"manifest": 3, "ref": localNS + "/" + b.Name, "version": "0.1.0", "name": text, "description": text,
		"engines": map[string]string{"addon-api": ">=3.0"},
		"runtime": map[string]string{"type": manifest.RuntimeContainer, "image": b.Image, "digest": noDigest},
	})
	if err != nil {
		return err
	}
	_, err = manifest.Parse(raw)
	var refused *manifest.Error
	if errors.As(err, &refused) {
		return &usageError{fmt.Sprintf("%s with the image %s: %v", b.Ref, b.Image, refused)}
	}
	return err
}

// publicKeyOf is publisher.key of the manifest for ns.
func (a *App) publicKeyOf(ns, file string) (string, error) {
	key, _, err := a.publisherKey(ns, file)
	if err != nil {
		return "", err
	}
	return publicText(keystore.PublicOf(key))
}

// checkEmpty refuses a folder with anything in it but a repository without files, as git init and
// git clone make one.
func checkEmpty(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != ".git" {
			return fmt.Errorf("%s is not empty, it has %s: init writes into a new or an empty folder", dir, entry.Name())
		}
	}
	return nil
}

// writeNew writes files, by their paths with slashes, and never over one that is there.
func writeNew(dir string, files map[string][]byte) error {
	for name, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // G301: a project is no secret, and docker may build it as another user
			return err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644) //nolint:gosec // G302: the same
		if err != nil {
			return err
		}
		_, err = f.Write(text)
		if err := errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}
