package v3trust_test

import (
	"errors"
	"testing"
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

// now is the time the fixtures are of.
var now = v3trusttest.Now

// skew is the tolerance for the clock of trust.yaml.
const skew = time.Hour

// wantFault fails t unless err is the fault kind of document.
func wantFault(t *testing.T, err error, document string, kind error) {
	t.Helper()
	var e *v3trust.DocumentError
	if !errors.As(err, &e) || !errors.Is(err, kind) || e.Document != document {
		t.Errorf("got %v, want %s: %v", err, document, kind)
	}
}

// wantRefusal fails t unless err is the refusal of code with value.
func wantRefusal(t *testing.T, err error, code, value string) {
	t.Helper()
	var e *spec.InstallError
	if !errors.As(err, &e) || e.Code != code || e.Value != value {
		t.Errorf("got %v, want %s %q", err, code, value)
	}
}

// releases are the fixtures' by name.
func releases() map[string]v3trusttest.Release {
	return map[string]v3trusttest.Release{
		"catalog": v3trusttest.Catalog(now), "registry": v3trusttest.Registry(now), "source": v3trusttest.Source(now),
	}
}

// verifyRoot verifies the root of r alone, at now with nothing seen.
func verifyRoot(r v3trusttest.Release) (*v3trust.Root, error) {
	return verifyRootOf(r, r.Files(), v3trust.Seen{}, now)
}

func verifyRootOf(r v3trusttest.Release, files map[string][]byte, seen v3trust.Seen, at time.Time) (*v3trust.Root, error) {
	return v3trust.VerifyRoot(r.Origin(), files[v3trusttest.RootFile], files[v3trusttest.RootFile+v3trust.SignatureSuffix], seen, at)
}

// edited is r with the document of kind and id changed before it is hashed and signed.
func edited(r v3trusttest.Release, kind, id string, change func(doc v3trusttest.Doc)) v3trusttest.Release {
	before := r.Edit
	r.Edit = func(k, i string, doc v3trusttest.Doc) {
		if before != nil {
			before(k, i, doc)
		}
		if k == kind && i == id {
			change(doc)
		}
	}
	return r
}

// document verifies the root of r and the doc of ref, with its publisher's when it has one.
func document(r v3trusttest.Release, ref string) (*v3trust.Document, map[string][]byte, error) {
	files := r.Files()
	root, err := verifyRootOf(r, files, v3trust.Seen{}, now)
	if err != nil {
		return nil, nil, err
	}
	entry, _ := root.Entry(ref)
	doc, err := v3trust.VerifyDocument(root, ref, files[entry.Doc])
	if err == nil && doc.PublisherDoc != "" {
		doc, err = v3trust.VerifyPublisher(doc, files[doc.PublisherDoc], now)
	}
	return doc, files, err
}

// link verifies the chain of a version from the root down.
func link(r v3trusttest.Release, ref, version string) (v3trust.Verified, error) {
	doc, files, err := document(r, ref)
	if err != nil {
		return v3trust.Verified{}, err
	}
	for _, v := range doc.Versions {
		if v.Version == version {
			return v3trust.Link(doc, version, files[v3trust.ManifestFile(v.ManifestSHA256)])
		}
	}
	return v3trust.Link(doc, version, nil)
}
