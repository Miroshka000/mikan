package cli

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/keystore"
	"github.com/Miroshka000/mikan/sdk/addon-go/uibundle"
)

func runSign(_ context.Context, a *App, args []string) error {
	flags := a.newFlags("sign")
	dir := flags.String("dir", ".", "the folder of the project")
	keyFile := flags.String("key-file", "", "a PEM file with the publisher's key, instead of the key store")
	check := flags.Bool("check", false, "check the signature there is, without a private key")
	if _, err := parse(flags, args); err != nil {
		return err
	}
	p, err := openProject(*dir)
	if err != nil {
		return err
	}
	ns, pub, err := p.publisher()
	if err != nil {
		return err
	}
	if err := p.checkComplete(); err != nil {
		return err
	}
	what := fmt.Sprintf("%s %s", p.manifest.Ref, p.manifest.Version)
	if *check {
		if err := p.checkSignature(addontrust.ContextManifest, pub, manifestFile, p.raw); err != nil {
			return err
		}
		a.say("%s is signed by %s", what, addontrust.Fingerprint(pub))
		return nil
	}
	key, from, err := a.publisherKey(ns, *keyFile)
	if err != nil {
		return err
	}
	if err := matchKey(key, from, pub); err != nil {
		return err
	}
	sig, err := signature(addontrust.ContextManifest, key, pub, p.raw)
	if err != nil {
		return err
	}
	if err := writeFile(p.path(manifestFile+signatureSuffix), sig); err != nil {
		return err
	}
	a.say("%s is signed by %s from %s: %s", what, addontrust.Fingerprint(pub), from, manifestFile+signatureSuffix)
	return nil
}

// matchKey refuses a private key that is not the one of publisher.key.
func matchKey(key ed25519.PrivateKey, from string, pub ed25519.PublicKey) error {
	if own := keystore.PublicOf(key); !own.Equal(pub) {
		return fmt.Errorf("the key from %s is %s, and publisher.key of %s is %s: another key has to sign it",
			from, addontrust.Fingerprint(own), manifestFile, addontrust.Fingerprint(pub))
	}
	return nil
}

// checkComplete refuses a manifest no release can have: what the signature covers is final.
func (p *project) checkComplete() error {
	if err := checkLineEnds(manifestFile, p.raw); err != nil {
		return err
	}
	for name, digest := range map[string]string{"digest": p.manifest.Runtime.Digest, "module": p.manifest.Runtime.Module} {
		if hash, ok := strings.CutPrefix(digest, "sha256:"); ok && strings.Trim(hash, "0") == "" {
			return fmt.Errorf("runtime.%s of %s is all zeros: put the digest of the published build there", name, manifestFile)
		}
	}
	return p.checkBundle()
}

// checkBundle compares the archive of the addon's pages with the hash the manifest names.
func (p *project) checkBundle() error {
	ui := p.manifest.Contributes.UI
	if ui == nil {
		return nil
	}
	f, err := os.Open(p.path(bundleFile))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("no %s next to %s, which names its hash in contributes.ui.bundle", bundleFile, manifestFile)
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	bundle, err := uibundle.Read(f)
	if err != nil {
		return fmt.Errorf("%s: %w", bundleFile, err)
	}
	if bundle.SHA256 != ui.Bundle {
		return fmt.Errorf("%s is %s, and contributes.ui.bundle names %s", bundleFile, bundle.SHA256, ui.Bundle)
	}
	return nil
}
