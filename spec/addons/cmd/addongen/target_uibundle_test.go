package main

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	addonspec "mikan/spec/addons"
)

// uiBundleRules are the bundle rules of the contract, a copy a test may change.
func uiBundleRules(t *testing.T) addonspec.BundleRules {
	t.Helper()
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	p, _ := c.Points.Points.Get(uiBundlePoint)
	if p.Bundle == nil {
		t.Fatal("ui.pages has no bundle")
	}
	return *p.Bundle
}

// The sizes are written in bytes, the denied segments and prefixes as lists, none as a nil
// list, and a format the reader does not know stops the generator: the reader would turn
// such bundles away with no code of the contract's.
func TestUIBundleRules(t *testing.T) {
	r := uiBundleRules(t)
	var b bytes.Buffer
	if err := writeUIBundleRules(&b, &r); err != nil {
		t.Fatal(err)
	}
	body, err := addonspec.ParseSize(r.BodyMax)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"BodyMax = " + strconv.FormatInt(body.Bytes(), 10), "formatTar = true", "formatTarGzip = true",
		`segmentsDenied = []string{".", ".."}`, `segmentPrefixesDenied = []string{"._"}`} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q in\n%s", want, b.String())
		}
	}
	plain := r
	plain.Formats = []string{"tar"}
	b.Reset()
	if err := writeUIBundleRules(&b, &plain); err != nil || !strings.Contains(b.String(), "formatTarGzip = false") {
		t.Errorf("tar alone: %v\n%s", err, b.String())
	}
	none := r
	none.SegmentPrefixesDenied = nil
	b.Reset()
	if err := writeUIBundleRules(&b, &none); err != nil || !strings.Contains(b.String(), "var segmentPrefixesDenied []string\n") {
		t.Errorf("no prefixes: %v\n%s", err, b.String())
	}
	for name, formats := range map[string][]string{"an unknown format": {"tar", "tar+zstd"}, "none": nil} {
		r.Formats = formats
		if err := writeUIBundleRules(&b, &r); err == nil {
			t.Errorf("%s: written", name)
		}
	}
}
