package cli

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The files of an addon's project; a signed one has its signature next to it.
const (
	manifestFile    = "mikan.addon.json"
	rotateFile      = "mikan.publisher.rotate.json"
	bundleFile      = "ui.tar.gz"
	signatureSuffix = ".sig"
)

// signatureMax bounds a .sig file: 88 characters and the end of the line.
const signatureMax = 1 << 10

// localNS is the namespace of addons that go without a signature (§2.5).
const localNS = "local"

// project is an addon's folder with its manifest.
type project struct {
	dir string
	// raw is the manifest as the file has it, what the signature covers.
	raw      []byte
	manifest *manifest.Manifest
}

func openProject(dir string) (*project, error) {
	raw, err := readFile(filepath.Join(dir, manifestFile), manifest.MaxBytes)
	if err != nil {
		return nil, err
	}
	m, err := manifest.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", manifestFile, err)
	}
	return &project{dir: dir, raw: raw, manifest: m}, nil
}

func (p *project) path(name string) string { return filepath.Join(p.dir, name) }

// local says that the addon goes without a publisher and a signature (§2.5).
func (p *project) local() bool {
	return p.manifest.Publisher == nil || p.manifest.Publisher.NS == localNS
}

// publisher is the namespace and the key the manifest names; a local addon has none.
func (p *project) publisher() (ns string, key ed25519.PublicKey, err error) {
	if p.local() {
		return "", nil, fmt.Errorf("%s is a local addon: it is installed without a signature, and only <ns>/<name> of a publisher is signed", p.manifest.Ref)
	}
	key, err = addontrust.ParsePublisherKey(p.manifest.Publisher.Key)
	return p.manifest.Publisher.NS, key, err
}

// signature is the file with the signature of msg in ctx by key. It checks what it has made: the
// panel refuses a signature under a weak key, which crypto/ed25519 makes all the same.
func signature(ctx addontrust.Context, key ed25519.PrivateKey, pub ed25519.PublicKey, msg []byte) ([]byte, error) {
	sig, err := addontrust.Sign(ctx, key, msg)
	if err != nil {
		return nil, err
	}
	if err := addontrust.Verify(ctx, pub, msg, sig); err != nil {
		return nil, err
	}
	return []byte(base64.StdEncoding.EncodeToString(sig) + "\n"), nil
}

// checkSignature checks the .sig next to the file name, whose bytes are msg.
func (p *project) checkSignature(ctx addontrust.Context, pub ed25519.PublicKey, name string, msg []byte) error {
	file := name + signatureSuffix
	b, err := readFile(p.path(file), signatureMax)
	if err != nil {
		return err
	}
	sig, err := addontrust.ParseSigFile(b)
	if err == nil {
		err = addontrust.Verify(ctx, pub, msg, sig)
	}
	if err != nil {
		return fmt.Errorf("%s does not sign %s by %s: the file has changed since, or another key has signed it: %w",
			file, name, addontrust.Fingerprint(pub), err)
	}
	return nil
}

// checkLineEnds refuses a file with CR: git on Windows writes CRLF into a checkout and LF into the
// repository, and the release would have other bytes than the signed ones.
func checkLineEnds(name string, b []byte) error {
	if bytes.ContainsRune(b, '\r') {
		return fmt.Errorf("%s has CRLF line ends, which git changes and so breaks the signature: write it with LF and put «%s text eol=lf» into .gitattributes", name, name)
	}
	return nil
}

// readFile reads a file of at most limit bytes.
func readFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s is longer than %d bytes", path, limit)
	}
	return b, nil
}

// writeFile puts b at path whole or not at all, and keeps the mode of the file it replaces.
func writeFile(path string, b []byte) error {
	mode := fs.FileMode(0o644)
	switch info, err := os.Stat(path); {
	case err == nil:
		mode = info.Mode().Perm()
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+strings.TrimPrefix(filepath.Base(path), ".")+".*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	err = errors.Join(err, tmp.Sync(), tmp.Chmod(mode), tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
