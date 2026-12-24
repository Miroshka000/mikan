package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

const (
	// registryTopic is the topic of a repository by which the registry finds addons.
	registryTopic = "mikan-addon"
	// ghNoRelease is what gh says of a release that is not there; its exit code is that of any
	// other failure.
	ghNoRelease = "release not found"
)

// publication is a run of publish.
type publication struct {
	*App
	p   *project
	key ed25519.PublicKey
	// repo is the repository of source, empty for the one gh finds by the folder.
	repo string
	// rotation is the document of the project that leads to key, nil for none.
	rotation    *rotateDoc
	rotationRaw []byte
}

func runPublish(ctx context.Context, a *App, args []string) error {
	flags := a.newFlags("publish")
	dir := flags.String("dir", ".", "the folder of the project")
	sameImage := flags.Bool("same-image", false, "the version changes the manifest alone: it goes out with the image of the last release")
	check := flags.Bool("check", false, "make nothing: tell whether the version has a release already, before pack gives its tag to another image")
	if _, err := parse(flags, args); err != nil {
		return err
	}
	if *check {
		return checkVersion(ctx, a, *dir)
	}
	b, err := openPublication(a, *dir)
	if err != nil {
		return err
	}
	tag := b.tag()
	if err := b.checkFree(ctx); err != nil {
		return err
	}
	if err := b.checkTag(ctx, tag); err != nil {
		return err
	}
	last, err := b.lastManifest(ctx)
	if err != nil {
		return err
	}
	if !*sameImage {
		if err := b.checkBuilt(last); err != nil {
			return err
		}
	}
	review, err := b.review(last)
	if err != nil {
		return err
	}
	b.sayReview(review)
	// gh reads the files itself, and the author may have saved another manifest while it was asked.
	if now, err := openPublication(a, *dir); err != nil {
		return err
	} else if !bytes.Equal(now.p.raw, b.p.raw) || !bytes.Equal(now.rotationRaw, b.rotationRaw) {
		return fmt.Errorf("%s has changed meanwhile: run publish again", manifestFile)
	}
	if err := b.create(ctx, tag); err != nil {
		return err
	}
	b.say("%s %s is published as %s.", b.p.manifest.Ref, b.p.manifest.Version, tag)
	b.addTopic(ctx)
	return nil
}

// checkVersion is publish --check: the project need not be packed or signed yet.
func checkVersion(ctx context.Context, a *App, dir string) error {
	p, err := openProject(dir)
	if err != nil {
		return err
	}
	b := &publication{App: a, p: p}
	if p.manifest.Source != nil {
		b.repo = p.manifest.Source.Repo
	}
	if err := b.checkFree(ctx); err != nil {
		return err
	}
	a.say("%s has no release yet.", p.manifest.Version)
	return nil
}

func (b *publication) tag() string { return "v" + b.p.manifest.Version }

// checkFree refuses a version that is out already.
func (b *publication) checkFree(ctx context.Context) error {
	taken, err := b.release(ctx, b.tag())
	if err != nil {
		return err
	}
	if taken != nil {
		return fmt.Errorf("the version %s has a release already: a version is published once, so give the change a new one", b.p.manifest.Version)
	}
	return nil
}

// openPublication opens a project whose files a release may have: signed, unchanged since, and
// with a rotation that leads to their key, if there is one.
func openPublication(a *App, dir string) (*publication, error) {
	p, err := openProject(dir)
	if err != nil {
		return nil, err
	}
	_, key, err := p.publisher()
	if err != nil {
		return nil, err
	}
	if err := p.checkComplete(); err != nil {
		return nil, err
	}
	err = p.checkSignature(addontrust.ContextManifest, key, manifestFile, p.raw)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s has no signature: run mikan-addon sign", manifestFile)
	}
	if err != nil {
		return nil, err
	}
	b := &publication{App: a, p: p, key: key}
	if p.manifest.Source != nil {
		b.repo = p.manifest.Source.Repo
	}
	if err := b.openRotation(); err != nil {
		return nil, err
	}
	return b, nil
}

// openRotation reads the document of the last change of the key. Every release has it: the
// registry reads the last one alone and may have missed the one before.
func (b *publication) openRotation() error {
	raw, err := readFile(b.p.path(rotateFile), rotateMax)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	doc, err := readRotateDoc(raw, b.p.manifest.Publisher.NS)
	if err != nil {
		return fmt.Errorf("%s: %w", rotateFile, err)
	}
	if err := checkLineEnds(rotateFile, raw); err != nil {
		return err
	}
	if to, err := addontrust.ParsePublisherKey(doc.NewKey); err != nil || !to.Equal(b.key) {
		return fmt.Errorf("%s leads to another key than publisher.key of %s: finish the change with mikan-addon rotate", rotateFile, manifestFile)
	}
	// The old key, which has signed it, is known by its fingerprint alone until review.
	sig, err := readFile(b.p.path(rotateFile+signatureSuffix), signatureMax)
	if err == nil {
		_, err = addontrust.ParseSigFile(sig)
	}
	if err != nil {
		return fmt.Errorf("the signature of %s: %w", rotateFile, err)
	}
	b.rotation, b.rotationRaw = doc, raw
	return nil
}

// gh runs a command of gh on the addon's repository.
func (b *publication) gh(ctx context.Context, args ...string) (string, error) {
	if b.repo != "" {
		args = append(args, "--repo="+b.repo)
	}
	return b.Tool(ctx, b.p.dir, nil, "gh", args...)
}

// ghNamed is what of an asset or a topic publish reads.
type ghNamed struct {
	Name string `json:"name"`
}

// ghRelease is a release as gh release view has it.
type ghRelease struct {
	TagName string    `json:"tagName"`
	Assets  []ghNamed `json:"assets"`
}

// release is the release of tag, the latest one for an empty tag, nil for none.
func (b *publication) release(ctx context.Context, tag string) (*ghRelease, error) {
	args := []string{"release", "view", "--json=tagName,assets"}
	if tag != "" {
		args = append(args, tag)
	}
	out, err := b.gh(ctx, args...)
	var failed *toolError
	if errors.As(err, &failed) && strings.Contains(failed.stderr, ghNoRelease) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r ghRelease
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		return nil, fmt.Errorf("gh release view: %w", err)
	}
	return &r, nil
}

// checkTag refuses a tag that is there already on another commit than the source of the manifest: the
// release would take it as it is, with code the manifest does not name.
func (b *publication) checkTag(ctx context.Context, tag string) error {
	source := b.p.manifest.Source
	if source == nil {
		return nil
	}
	host, repo, _ := strings.Cut(source.Repo, "/")
	out, err := b.Tool(ctx, b.p.dir, nil, "gh", "api", "--hostname="+host, "repos/"+repo+"/commits/"+tag, "--jq=.sha")
	var failed *toolError
	if errors.As(err, &failed) && (strings.Contains(failed.stderr, "HTTP 404") || strings.Contains(failed.stderr, "HTTP 422")) {
		return nil // no such tag: the release makes it
	}
	if err != nil {
		return err
	}
	if at := strings.TrimSpace(out); at != source.Commit {
		return fmt.Errorf("the tag %s is on the commit %s, and source.commit of %s is %s: delete the tag, or give the change a new version",
			tag, at, manifestFile, source.Commit)
	}
	return nil
}

// lastManifest is the manifest of the latest release, nil when it has none of this addon by
// protocol 3: then all the new one has is new.
func (b *publication) lastManifest(ctx context.Context) (*manifest.Manifest, error) {
	last, err := b.release(ctx, "")
	if err != nil || last == nil || !slices.Contains(last.Assets, ghNamed{manifestFile}) {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "mikan-addon-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if _, err := b.gh(ctx, "release", "download", last.TagName, "--pattern="+manifestFile, "--dir="+tmp); err != nil {
		return nil, err
	}
	raw, err := readFile(filepath.Join(tmp, manifestFile), manifest.MaxBytes)
	if err != nil {
		return nil, err
	}
	m, err := manifest.Parse(raw)
	if err != nil {
		b.warn("the manifest of the last release, %s, is not one of protocol 3, so all of this one counts as new: %v", last.TagName, err)
		return nil, nil
	}
	if m.Ref != b.p.manifest.Ref || m.Publisher == nil {
		return nil, nil
	}
	return m, nil
}

// checkBuilt refuses a new version with the image of the last release: its author has forgotten
// pack, and the servers would get new permissions with the old code.
func (b *publication) checkBuilt(last *manifest.Manifest) error {
	digest := b.p.manifest.Runtime.Digest
	if last == nil || digest == "" || digest != last.Runtime.Digest {
		return nil
	}
	return fmt.Errorf("the image of %s is that of the last release, %s: run mikan-addon pack and sign, or pass --same-image if the version changes %s alone",
		b.p.manifest.Version, last.Version, manifestFile)
}

// review is what a registry will look at by hand. A key other than that of the last release is
// among it, unless the rotation leads from there.
func (b *publication) review(last *manifest.Manifest) ([]string, error) {
	reasons := reviewed(last, b.p.manifest)
	if last == nil {
		return reasons, nil
	}
	old, err := addontrust.ParsePublisherKey(last.Publisher.Key)
	if err != nil {
		return nil, err
	}
	if old.Equal(b.key) {
		return reasons, nil
	}
	if b.rotation == nil || b.rotation.OldFP != addontrust.Fingerprint(old) {
		return append(reasons, fmt.Sprintf("the publisher's key: the last release has %s, and no %s leads from it to %s, so this is a new publisher whom every admin has to accept anew",
			addontrust.Fingerprint(old), rotateFile, addontrust.Fingerprint(b.key))), nil
	}
	return reasons, b.p.checkSignature(addontrust.ContextPublisherRotate, old, rotateFile, b.rotationRaw)
}

func (b *publication) sayReview(reasons []string) {
	if len(reasons) == 0 {
		b.say("Nothing new in it needs a review by hand in the community registry.")
		return
	}
	b.say("The community registry reviews by hand:")
	for _, reason := range reasons {
		b.say("  %s", reason)
	}
}

// create makes the release with the signed files, named one by one: nothing else of the project
// gets into it.
func (b *publication) create(ctx context.Context, tag string) error {
	files := []string{manifestFile, manifestFile + signatureSuffix}
	if b.rotation != nil {
		files = append(files, rotateFile, rotateFile+signatureSuffix)
	}
	args := append([]string{"release", "create", tag}, files...)
	args = append(args, "--title="+tag, "--generate-notes")
	if b.p.manifest.Source != nil {
		args = append(args, "--target="+b.p.manifest.Source.Commit)
	}
	if core, _, _ := strings.Cut(b.p.manifest.Version, "+"); strings.Contains(core, "-") {
		args = append(args, "--prerelease")
	}
	_, err := b.gh(ctx, args...)
	return err
}

// addTopic gives the repository the topic of the registry. The release is out by then, and the
// token of a workflow may not change topics, so a failure is no more than a warning.
func (b *publication) addTopic(ctx context.Context) {
	// gh repo takes the repository as an argument, not by --repo.
	repo := func(command, flag string) (string, error) {
		args := []string{"repo", command, flag}
		if b.repo != "" {
			args = append(args, b.repo)
		}
		return b.Tool(ctx, b.p.dir, nil, "gh", args...)
	}
	var view struct {
		Topics []ghNamed `json:"repositoryTopics"`
	}
	out, err := repo("view", "--json=repositoryTopics")
	if err == nil {
		err = json.Unmarshal([]byte(out), &view)
	}
	if err == nil && !slices.Contains(view.Topics, ghNamed{registryTopic}) {
		_, err = repo("edit", "--add-topic="+registryTopic)
	}
	if err != nil {
		b.warn("the repository has to have the topic %s, by which the registry finds it; add it by hand: %v", registryTopic, err)
	}
}
