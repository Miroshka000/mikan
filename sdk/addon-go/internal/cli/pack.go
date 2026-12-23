package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/jsonedit"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/keystore"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"github.com/Miroshka000/mikan/sdk/addon-go/uibundle"
)

const (
	// defaultPlatforms are those a server of mikan runs on.
	defaultPlatforms = "linux/amd64,linux/arm64"
	// belowNextMajor is the only upper bound a range of the addon API may have (§14.2).
	belowNextMajor = " <4"
	// metadataMax bounds the file buildx writes about a build, its provenance included.
	metadataMax = 64 << 20
	// keyScanMax is how much of a *.pem is looked through for a private key.
	keyScanMax = 1 << 20
)

// errEdited is a manifest pack has neither read nor written.
var errEdited = errors.New(manifestFile + " has been changed while pack was at work, so pack leaves it as it is: run pack again")

var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// packing is a run of pack. The manifest gets the hash of the pages before the build, as the image
// has both files, and the digest after it.
type packing struct {
	*App
	p *project
	// image says that pack builds one. An addon of one's own server gets its image there, by mikan
	// addon build.
	image bool
	// archive is the new bundle, nil for an addon without pages; before is the file it replaces,
	// nil for none.
	archive, before []byte
}

func runPack(ctx context.Context, a *App, args []string) error {
	flags := a.newFlags("pack")
	dir := flags.String("dir", ".", "the folder of the project, with its Dockerfile")
	ui := flags.String("ui", "", "the folder with the built pages, index.html in its root (default ui/dist of the project, or else ui)")
	platform := flags.String("platform", defaultPlatforms, "the platforms of the image")
	if _, err := parse(flags, args); err != nil {
		return err
	}
	p, err := openProject(*dir)
	if err != nil {
		return err
	}
	k := &packing{App: a, p: p, image: p.manifest.Runtime.Type == manifest.RuntimeContainer && !p.local()}
	raw, err := k.prepare(ctx, *ui)
	if err != nil {
		return err
	}
	if err := k.write(raw); err != nil {
		return err
	}
	if needs := contractCatalog().hostNeeds(p.manifest); len(needs) > 0 {
		k.say("The host needs: %s.", strings.Join(needs, ", "))
	}
	if !k.image {
		k.say("%s %s is packed, without an image.", p.manifest.Ref, p.manifest.Version)
		return nil
	}
	return k.buildImage(ctx, raw, *platform)
}

// prepare gives the manifest as the image gets it and writes nothing.
func (k *packing) prepare(ctx context.Context, ui string) ([]byte, error) {
	if k.image {
		if err := checkLineEnds(manifestFile, k.p.raw); err != nil {
			return nil, err
		}
		if err := refuseKeys(k.p.dir); err != nil {
			return nil, err
		}
	}
	raw, err := k.withPages(ui)
	if err != nil {
		return nil, err
	}
	if raw, err = k.withAPI(raw); err != nil {
		return nil, err
	}
	if k.image {
		if raw, err = k.withSource(ctx, raw); err != nil {
			return nil, err
		}
		// Until the build is over the manifest names no image, so that sign refuses it: the digest
		// it has is of the build before.
		if raw, err = replaceText(raw, "/runtime/digest", noDigest); err != nil {
			return nil, err
		}
	}
	if _, err := manifest.Parse(raw); err != nil {
		return nil, fmt.Errorf("%s as pack would write it: %w", manifestFile, err)
	}
	return raw, nil
}

// warn prints what the author should know and the command goes on with.
func (a *App) warn(format string, args ...any) {
	_, _ = fmt.Fprintf(a.Stderr, "warning: "+format+"\n", args...)
}

// refuseKeys refuses a project with a private key in it: the build would send it to the builder,
// and COPY put it into the image. The packages of node_modules carry keys of their tests, which
// are no secret. It walks by os.DirFS, which goes into a dir that is a link, as docker does:
// filepath.WalkDir would see the link alone.
func refuseKeys(dir string) error {
	return fs.WalkDir(os.DirFS(dir), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" || entry.Name() == "node_modules" {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || !strings.EqualFold(path.Ext(name), ".pem") {
			return nil
		}
		file := filepath.Join(dir, filepath.FromSlash(name))
		text, err := readFile(file, keyScanMax)
		if err != nil {
			return err
		}
		if keystore.HasPrivateKey(text) {
			return fmt.Errorf("%s is a private key inside of the build's context, from which it may get into the image: keep it outside of the project", file)
		}
		return nil
	})
}

// withPages packs the addon's pages and gives the manifest with their hash.
func (k *packing) withPages(ui string) ([]byte, error) {
	if k.p.manifest.Contributes.UI == nil {
		if ui != "" {
			return nil, fmt.Errorf("--ui: %s has no contributes.ui, so the panel would show none of the pages", manifestFile)
		}
		return k.p.raw, nil
	}
	if ui == "" {
		var err error
		if ui, err = k.p.pagesDir(); err != nil {
			return nil, err
		}
	}
	archive, bundle, err := uibundle.Write(os.DirFS(ui))
	if err != nil {
		return nil, fmt.Errorf("the pages of %s: %w", ui, err)
	}
	k.archive = archive
	k.say("%s: %d files of %s, %s", bundleFile, len(bundle.Files), ui, bundle.SHA256)
	return replaceText(k.p.raw, "/contributes/ui/bundle", bundle.SHA256)
}

// pagesDir is the folder of the pages where --ui names none: what a bundler has built, or the
// pages of a project without one.
func (p *project) pagesDir() (string, error) {
	for _, dir := range []string{p.path(filepath.Join("ui", "dist")), p.path("ui")} {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir, nil
		}
	}
	return "", fmt.Errorf("%s has contributes.ui, and the project has neither ui/dist nor ui: name the folder of the pages with --ui", manifestFile)
}

// withAPI raises engines.addon-api to what the manifest declares. It never lowers it: the author
// may call operations of a later version, which the manifest does not show.
func (k *packing) withAPI(raw []byte) ([]byte, error) {
	needed, part, err := contractCatalog().oldestAPI(k.p.manifest)
	if err != nil {
		return nil, err
	}
	has, err := k.p.manifest.Engines()
	if err != nil {
		return nil, err
	}
	neededMinor, err := minorOf(needed)
	if err != nil {
		return nil, err
	}
	hasMinor, err := minorOf(has)
	if err != nil || hasMinor >= neededMinor {
		return raw, err
	}
	k.say("engines.addon-api is raised from %s to %s, which %s needs", has, needed, part)
	return replaceText(raw, "/engines/addon-api", ">="+needed+belowNextMajor)
}

// write puts the bundle and the manifest that names it into the project.
func (k *packing) write(raw []byte) error {
	if k.archive != nil {
		before, err := readFile(k.p.path(bundleFile), uibundle.BodyMax)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		k.before = before
		if err := writeFile(k.p.path(bundleFile), k.archive); err != nil {
			return err
		}
	}
	if err := k.swap(k.p.raw, raw); err != nil {
		return errors.Join(err, k.restoreBundle())
	}
	return nil
}

// swap puts a manifest in the place of the one pack has read or written, and of no other: a build
// takes minutes, in which the author may have saved the file.
func (k *packing) swap(from, to []byte) error {
	now, err := readFile(k.p.path(manifestFile), manifest.MaxBytes)
	if err != nil {
		return err
	}
	if !bytes.Equal(now, from) {
		return errEdited
	}
	return writeFile(k.p.path(manifestFile), to)
}

func (k *packing) restoreBundle() error {
	switch {
	case k.archive == nil:
		return nil
	case k.before == nil:
		return os.Remove(k.p.path(bundleFile))
	}
	return writeFile(k.p.path(bundleFile), k.before)
}

// buildImage builds and pushes the image and writes its digest into raw, the manifest as the
// project has it now. A build that fails leaves the project as it was before pack.
func (k *packing) buildImage(ctx context.Context, raw []byte, platform string) error {
	if !strings.Contains(platform, ",") {
		k.warn("the image is for %s alone: a server of another platform cannot run the addon", platform)
	}
	k.warnUncommitted(ctx)
	digest, err := k.build(ctx, platform)
	if err == nil {
		var done []byte
		if done, err = replaceText(raw, "/runtime/digest", digest); err == nil {
			err = k.swap(raw, done)
		}
	}
	if errors.Is(err, errEdited) {
		return err
	}
	if err != nil {
		if back := k.swap(raw, k.p.raw); back != nil {
			return errors.Join(err, back)
		}
		return errors.Join(err, k.restoreBundle())
	}
	k.say("%s %s is packed: %s@%s", k.p.manifest.Ref, k.p.manifest.Version, k.p.manifest.Runtime.Image, digest)
	k.say("Sign %s next (mikan-addon sign).", manifestFile)
	return nil
}

// build is docker's part: it gives the digest of the image in its registry.
func (k *packing) build(ctx context.Context, platform string) (string, error) {
	tmp, err := os.MkdirTemp("", "mikan-addon-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	metadata := filepath.Join(tmp, "metadata.json")
	// A tag of an image has no "+", which a version may have.
	tag := k.p.manifest.Runtime.Image + ":" + strings.ReplaceAll(k.p.manifest.Version, "+", "_")
	if _, err := k.Tool(ctx, k.p.dir, k.Stderr, "docker", "buildx", "build", "--platform="+platform, "--push",
		"--provenance=mode=max", "--metadata-file="+metadata, "--tag="+tag, "."); err != nil {
		return "", err
	}
	text, err := readFile(metadata, metadataMax)
	if err != nil {
		return "", err
	}
	var built struct {
		Digest string `json:"containerimage.digest"`
	}
	if err := json.Unmarshal(text, &built); err != nil {
		return "", fmt.Errorf("the metadata of the build: %w", err)
	}
	if !digestPattern.MatchString(built.Digest) {
		return "", fmt.Errorf("docker has given no digest of the image (containerimage.digest is %q)", built.Digest)
	}
	return built.Digest, nil
}

// replaceText is raw with the string text at pointer.
func replaceText(raw []byte, pointer, text string) ([]byte, error) {
	value, err := jsonText(text)
	if err != nil {
		return nil, err
	}
	return jsonedit.Replace(raw, pointer, value)
}

// jsonText is v as JSON for a file people read: ">=3.1 <4" stays so, without escapes for HTML.
func jsonText(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}
