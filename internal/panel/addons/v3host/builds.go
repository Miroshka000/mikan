package v3host

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/release"
)

// Build is an image mikan addon build made on this server (§2.8), as the host has it on record.
type Build struct {
	// ImageID is the digest a version of the image has.
	ImageID string
	LocalBuild
}

// readBuilds reads the entries of builds in state.json. One that is not sound is as good as none: its
// image is anybody's then, and gets nothing of the developer mode.
func readBuilds(raw map[string]json.RawMessage) (map[string]LocalBuild, []fault) {
	builds := make(map[string]LocalBuild, len(raw))
	var faults []fault
	for id, entry := range raw {
		b, err := readBuild(id, entry)
		if err != nil {
			faults = append(faults, fault{id, err})
			continue
		}
		builds[id] = b
	}
	return builds, faults
}

func readBuild(id string, raw json.RawMessage) (LocalBuild, error) {
	var b LocalBuild
	if !release.ValidDigest(id) {
		return b, errors.New("this is no ID of an image")
	}
	if err := json.Unmarshal(raw, &b); err != nil {
		return b, err
	}
	switch {
	case b.Ref == "" || !isSHA256(b.ContextSHA256) || b.BuiltAt <= 0:
		return b, errors.New("it does not say whose the image is, what of and when it was built")
	case len(b.From) == 0:
		return b, errors.New("it has no FROM")
	}
	b.Ref = spec.CleanLine(b.Ref, LocalBuildLineMaxBytes)
	for _, lines := range []*[]string{&b.From, &b.External} {
		var err error
		if *lines, err = shownLines(*lines); err != nil {
			return b, err
		}
	}
	return b, nil
}

// shownLines are lines of a Dockerfile fit to be shown. The host cleans them as it writes them, and
// their author is a stranger, so they are cleaned here as well; a line is never cut or left out, as the
// admin would not see what the image is made of.
func shownLines(lines []string) ([]string, error) {
	if len(lines) > LocalBuildLinesMax {
		return nil, fmt.Errorf("it has %d lines of a kind, over %d", len(lines), LocalBuildLinesMax)
	}
	shown := make([]string, len(lines))
	for i, line := range lines {
		if len(line) > LocalBuildLineMaxBytes {
			return nil, fmt.Errorf("a line of it is over %d bytes", LocalBuildLineMaxBytes)
		}
		if shown[i] = spec.CleanLine(line, LocalBuildLineMaxBytes); shown[i] == "" {
			return nil, errors.New("a line of it shows nothing")
		}
	}
	return shown, nil
}

// Build is the host's record of the image with the ID, false for an image mikan addon build did not
// make on this server.
func (r *Reader) Build(imageID string) (Build, bool) {
	b, ok := r.said.Load().state.builds[imageID]
	return Build{ImageID: imageID, LocalBuild: b}, ok
}

// Builds are all the host has on record, the newest first.
func (r *Reader) Builds() []Build {
	builds := r.said.Load().state.builds
	out := make([]Build, 0, len(builds))
	for id, b := range builds {
		out = append(out, Build{ImageID: id, LocalBuild: b})
	}
	slices.SortFunc(out, func(a, b Build) int {
		return cmp.Or(cmp.Compare(b.BuiltAt, a.BuiltAt), cmp.Compare(a.ImageID, b.ImageID))
	})
	return out
}

// BuiltManifest is the manifest the host made for the image of a build, to be installed as one the
// admin uploads. The file is the panel's own by its rights, so it proves nothing: what the image is made
// of Build alone tells.
func (r *Reader) BuiltManifest(imageID string) (string, error) {
	if !release.ValidDigest(imageID) {
		return "", errors.New("v3host: this is no ID of an image")
	}
	data, err := readFile(filepath.Join(r.built, strings.TrimPrefix(imageID, ExternalDigestPrefix)+BuiltExt), BuiltMaxBytes)
	switch {
	case err != nil:
		return "", fmt.Errorf("v3host: the manifest of a build: %w", err)
	case len(data) > BuiltMaxBytes || !utf8.Valid(data):
		return "", errors.New("v3host: the manifest of a build is too large or is no text")
	}
	return string(data), nil
}
