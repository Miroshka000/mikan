// Package bundle reads what an addon carries beside its program: its manifest and the archive
// with its pages (spec §8.6).
package bundle

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"github.com/Miroshka000/mikan/sdk/addon-go/uibundle"
)

// The files, as mikan-addon pack writes them.
const (
	ManifestFile = "mikan.addon.json"
	ArchiveFile  = "ui.tar.gz"
)

// manifestMax is over what the panel takes for a manifest.
const manifestMax = 1 << 20

// Bundle is the archive with the pages of an addon. SHA256 is its name for the panel, as
// contributes.ui.bundle has it.
type Bundle struct {
	SHA256 string
	Data   []byte
}

// ReadManifest reads the manifest of the addon in dir, by the rules the panel reads it by.
func ReadManifest(dir fs.FS) (*manifest.Manifest, error) { return ReadManifestFile(dir, ManifestFile) }

// ReadManifestFile is ReadManifest of a file with a name of its own.
func ReadManifestFile(dir fs.FS, name string) (*manifest.Manifest, error) {
	raw, err := readFile(dir, name, manifestMax)
	if err != nil {
		return nil, err
	}
	m, err := manifest.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return m, nil
}

// Read reads the archive with the pages m names, nil for an addon without pages. An archive the
// manifest does not name is refused here: the panel would refuse it after each start.
func Read(dir fs.FS, m *manifest.Manifest) (*Bundle, error) {
	if m.Contributes.UI == nil {
		return nil, nil
	}
	data, err := readFile(dir, ArchiveFile, uibundle.BodyMax)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	b := &Bundle{SHA256: "sha256:" + hex.EncodeToString(sum[:]), Data: data}
	if b.SHA256 != m.Contributes.UI.Bundle {
		return nil, fmt.Errorf("%s is %s and %s names %s: run mikan-addon pack after a change of the pages",
			ArchiveFile, b.SHA256, ManifestFile, m.Contributes.UI.Bundle)
	}
	return b, nil
}

func readFile(dir fs.FS, name string, limit int64) ([]byte, error) {
	f, err := dir.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s is not beside the program: %w", name, fs.ErrNotExist)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	switch {
	case err != nil:
		return nil, err
	case int64(len(data)) > limit:
		return nil, fmt.Errorf("%s is over %d bytes", name, limit)
	}
	return data, nil
}
