package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"

	"mikan/internal/release"
)

// gzipMagic starts every gzip stream (RFC 1952).
var gzipMagic = []byte{0x1f, 0x8b}

// installShReads are the texts install.sh reads a manifest's installer checksum and the
// index's releases by: it reads no JSON, only drops spaces and line breaks and runs sed,
// whatever bytes are around them.
var installShReads = [][]byte{[]byte(`"sha256":"`), []byte(`"version":"`)}

// signArchive signs a gzip archive with the release key over its bytes as they are, as a
// release's own manifest.json is signed: <archive>.sig is the base64 signature and a newline.
// The spec asset of .github/workflows/addon-spec.yml is signed so. That same signature is
// what makes a manifest or the release index the release's, so an archive is signed only if
// no reader of the key can take it for one: the panel and the installer read JSON, which a
// gzip stream is not, and install.sh reads by the texts installShReads, which deflate may
// keep as they are (a stored block).
func signArchive(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	in := fs.String("in", "", "the gzip archive to sign; the signature goes next to it as <archive>.sig")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *in == "" || fs.NArg() != 0 {
		return errors.New("usage: mikan-release sign -in ARCHIVE.tgz")
	}
	key, err := privateKey(os.Getenv("RELEASE_SIGNING_KEY"))
	if err != nil {
		return err
	}
	data, err := os.ReadFile(*in)
	if err != nil {
		return err
	}
	if !bytes.HasPrefix(data, gzipMagic) {
		return fmt.Errorf("%s is not a gzip archive: a manifest and the index are signed by their own commands", *in)
	}
	if err := checkUnreadableByInstallSh(data); err != nil {
		return fmt.Errorf("%s: %w", *in, err)
	}
	sig := []byte(release.Sign(data, key) + "\n")
	//nolint:gosec // G703 follows RELEASE_SIGNING_KEY into the signature; the path is the operator's -in.
	if err := os.WriteFile(*in+".sig", sig, 0o600); err != nil {
		return err
	}
	fmt.Printf("signed %s\n", *in)
	return nil
}

// checkUnreadableByInstallSh refuses data that holds one of installShReads once its ASCII white
// space is dropped: install.sh drops spaces and line breaks, and dropping the rest too refuses
// more archives, never fewer.
func checkUnreadableByInstallSh(data []byte) error {
	flat := make([]byte, 0, len(data))
	for _, b := range data {
		switch b {
		case ' ', '\t', '\n', '\v', '\f', '\r':
		default:
			flat = append(flat, b)
		}
	}
	for _, text := range installShReads {
		if bytes.Contains(flat, text) {
			return fmt.Errorf("holds %s, by which install.sh would read it as a manifest or the index", text)
		}
	}
	return nil
}
