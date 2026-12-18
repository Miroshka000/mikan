package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"mikan/internal/release"
)

// specAssetName is a spec asset's file name, addon-spec-<version>.tgz, as addonspec writes it
// and the release publishes it.
var specAssetName = regexp.MustCompile(`^addon-spec-([0-9]+\.[0-9]+(?:-rc\.[1-9][0-9]*)?)\.tgz$`)

// installShFields are the field names every published install.sh finds a manifest's installer
// checksum and the index's releases by: it reads no JSON, only drops spaces and line breaks
// and runs sed, whatever bytes are around them.
var installShFields = [][]byte{[]byte(`"sha256"`), []byte(`"version"`)}

// specContext is the line the signature of a spec asset covers before the asset's bytes. It
// names the version, so the signature of one asset does not pass for another put under its
// name; and the signed message starts with it, which neither the panel nor the installer
// takes for the JSON of a manifest or the index.
func specContext(version string) string {
	return "mikan addon spec " + version + "\n"
}

// signArchive signs the addon spec asset of .github/workflows/addon-spec.yml with the release
// key: <asset>.sig is the base64 signature over specContext and then the asset's bytes, and a
// newline. The job that signs runs none of the contract's code and gets the asset from the job
// that built it, so it signs only bytes of the sha256 the checkout keeps in
// spec/addons/asset.sha256 (addongen): those the tagged commit names. The key is the one that
// signs a release's own manifest and the index over their bytes alone, so the message must
// pass for neither with any reader of the key: install.sh checks no JSON
// (checkUnreadableByInstallSh).
func signArchive(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	in := fs.String("in", "", "the spec asset addon-spec-<version>.tgz; the signature goes next to it as <asset>.sig")
	sum := fs.String("sum", "", "the file with the sha256 the checkout keeps for the asset, spec/addons/asset.sha256")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *in == "" || *sum == "" || fs.NArg() != 0 {
		return errors.New("usage: mikan-release sign -in addon-spec-<version>.tgz -sum spec/addons/asset.sha256")
	}
	name := specAssetName.FindStringSubmatch(filepath.Base(*in))
	if name == nil {
		return fmt.Errorf("%s: want addon-spec-<version>.tgz, the version its signature names", *in)
	}
	key, err := privateKey(os.Getenv("RELEASE_SIGNING_KEY"))
	if err != nil {
		return err
	}
	data, err := os.ReadFile(*in)
	if err != nil {
		return err
	}
	msg, err := specMessage(data, *sum, name[1])
	if err != nil {
		return fmt.Errorf("%s: %w", *in, err)
	}
	sig := []byte(release.Sign(msg, key) + "\n")
	//nolint:gosec // G703 follows RELEASE_SIGNING_KEY into the signature; the path is the operator's -in.
	if err := os.WriteFile(*in+".sig", sig, 0o600); err != nil {
		return err
	}
	fmt.Printf("signed %s\n", *in)
	return nil
}

// specMessage is what the signature of the asset data of version covers, once data is the
// asset sumFile pins and the message passes for neither a manifest nor the index.
func specMessage(data []byte, sumFile, version string) ([]byte, error) {
	if err := checkPinned(data, sumFile); err != nil {
		return nil, err
	}
	msg := append([]byte(specContext(version)), data...)
	return msg, checkUnreadableByInstallSh(msg)
}

// checkPinned refuses data whose sha256 is not the one sumFile holds in hex.
func checkPinned(data []byte, sumFile string) error {
	text, err := os.ReadFile(sumFile)
	if err != nil {
		return err
	}
	pinned := strings.TrimSpace(string(text))
	want, err := hex.DecodeString(pinned)
	if err != nil || len(want) != sha256.Size {
		return fmt.Errorf("%s holds no sha256 in hex: %q", sumFile, pinned)
	}
	if got := sha256.Sum256(data); !bytes.Equal(got[:], want) {
		return fmt.Errorf("sha256 %x, but %s pins %x: not the asset of the checkout", got, sumFile, want)
	}
	return nil
}

// checkUnreadableByInstallSh refuses a message that holds one of installShFields once every
// byte outside printable ASCII (0x21-0x7e) is dropped. install.sh skips more than spaces: tr
// drops spaces and line breaks, bash drops NUL in $(…) and in read, and in a UTF-8 locale
// sed's [[:blank:]] also takes Unicode spaces such as U+1680, U+2000 and U+3000. Each byte it
// may skip is outside that range and each byte of a field name inside it, so a name install.sh
// can find is found here, whatever stands after it; dropping more only refuses more.
func checkUnreadableByInstallSh(msg []byte) error {
	flat := make([]byte, 0, len(msg))
	for _, b := range msg {
		if b > ' ' && b < 0x7f {
			flat = append(flat, b)
		}
	}
	for _, field := range installShFields {
		if bytes.Contains(flat, field) {
			return fmt.Errorf("holds %s once bytes outside printable ASCII are dropped, by which install.sh would read it as a manifest or the index", field)
		}
	}
	return nil
}
