package api

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/uibundle"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/auth"
)

// uiEntry is one entry of a bundle a test builds: a regular file, or a symlink to link.
type uiEntry struct{ name, body, link string }

// uiTar is a PAX tar of entries.
func uiTar(t *testing.T, entries ...uiEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(e.body)), Format: tar.FormatPAX}
		if e.link != "" {
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, e.link, 0
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func uiGzip(t *testing.T, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	if _, err := z.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// uiPage is the page a bundle cannot go without.
var uiPage = uiEntry{name: uibundle.Entry, body: "<!doctype html><script src=./app.js></script>"}

// bundleSum is the sha256 of a body in the form contributes.ui.bundle takes.
func bundleSum(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

// upload puts body as the installation's bundle on the addon listener; headers go in pairs of
// name and value.
func (w *v3World) upload(body io.Reader, headers ...string) addonAnswer {
	return send(w.via(v3Peer, true), http.MethodPut, uiBundlePath, body, append([]string{"Authorization", bearerAccess + w.token}, headers...)...)
}

// manifestBundle is the bundle the manifest of the running build names; "" for none.
func (w *v3World) manifestBundle(bundle string) {
	w.exec(`UPDATE addon_grants_v3 SET ui_bundle = $2 WHERE iid = $1`, v3IID, bundle)
}

// haveBundle says whether the panel has the installation's bundle whole.
func (w *v3World) haveBundle(bundle string) bool {
	w.t.Helper()
	have, err := v3store.NewUIBundles(w.st, w.uiDir, w.now).Have(context.Background(), v3IID, bundle)
	if err != nil {
		w.t.Fatal(err)
	}
	return have
}

// stored is what the panel keeps of bundles: rows of the index and files on disk.
func (w *v3World) stored() (rows int64, files []string) {
	w.t.Helper()
	rows = w.count(`SELECT (SELECT count(*) FROM addon_ui_bundles) + (SELECT count(*) FROM addon_ui_files)`)
	entries, err := os.ReadDir(w.uiDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		w.t.Fatal(err)
	}
	for _, e := range entries {
		files = append(files, e.Name())
	}
	return rows, files
}

// The bundle the manifest names goes in once: the panel has it then, its files on disk by
// the sha256 of their contents, and a repeat answers 204 with not a byte of its body read.
func TestAddonUIBundleUpload(t *testing.T) {
	w := newV3World(t)
	app := uiEntry{name: "assets/app.js", body: "app()"}
	body := uiGzip(t, uiTar(t, uiPage, app))
	w.manifestBundle(bundleSum(body))
	expect(t, "the upload", w.upload(bytes.NewReader(body)), http.StatusNoContent, "")
	if !w.haveBundle(bundleSum(body)) {
		t.Fatal("after the upload the panel has no bundle")
	}
	if rows, files := w.stored(); rows != 3 || len(files) != 2 {
		t.Fatalf("stored %d rows and files %v, want a bundle of two files", rows, files)
	}
	expect(t, "a repeat, unread", w.upload(strings.NewReader("no tar at all")), http.StatusNoContent, "")
}

// The panel tells a gzip from a tar by its first bytes and never reads Content-Type: the
// operation documents one body, application/octet-stream, the type the SDKs' generators take,
// and an archive sent as application/gzip, application/x-tar, octet-stream or with no type
// at all is taken the same.
func TestAddonUIBundleAnyContentType(t *testing.T) {
	w := newV3World(t)
	for _, contentType := range []string{"application/gzip", "application/x-tar", "application/octet-stream", ""} {
		sent := cmp.Or(contentType, "no Content-Type")
		archive := uiTar(t, uiPage, uiEntry{name: "app.js", body: sent})
		var headers []string
		if contentType != "" {
			headers = []string{"Content-Type", contentType}
		}
		for kind, body := range map[string][]byte{"a tar": archive, "a gzip": uiGzip(t, archive)} {
			w.manifestBundle(bundleSum(body))
			// A second of its own for each upload: an installation's budget is five mutations a second.
			w.clock.Add(1)
			expect(t, kind+" sent as "+sent, w.upload(bytes.NewReader(body), headers...), http.StatusNoContent, "")
			if !w.haveBundle(bundleSum(body)) {
				t.Errorf("%s sent as %s: the panel has no bundle", kind, sent)
			}
		}
	}
}

// A bundle that breaks a rule is refused whole, by the entry at fault or the rule, and nothing
// of it is written: no index, no file. So is a bundle of rules kept but not the manifest's.
func TestAddonUIBundleRefusals(t *testing.T) {
	w := newV3World(t)
	bomb := uiGzip(t, uiTar(t, uiPage, uiEntry{name: "big.txt", body: strings.Repeat("0", uibundle.UnpackedMax)}))
	for name, c := range map[string]struct {
		body  []byte
		value string
	}{
		"a path out of the bundle":    {uiTar(t, uiPage, uiEntry{name: "../www/index.html", body: "x"}), "../www/index.html"},
		"a symlink":                   {uiTar(t, uiPage, uiEntry{name: "app.js", link: "/etc/passwd"}), "app.js"},
		"a gzip past 32 MiB unpacked": {bomb, "size"},
		"no entry":                    {uiTar(t, uiEntry{name: "app.js", body: "x"}), uibundle.Entry},
	} {
		w.manifestBundle(bundleSum(c.body))
		got := w.upload(bytes.NewReader(c.body))
		expect(t, name, got, http.StatusUnprocessableEntity, "bundle_invalid")
		if got.value != c.value {
			t.Errorf("%s: value %q, want %q", name, got.value, c.value)
		}
	}
	w.manifestBundle("sha256:" + strings.Repeat("0", 64))
	got := w.upload(bytes.NewReader(uiTar(t, uiPage)))
	expect(t, "another sha256", got, http.StatusUnprocessableEntity, "bundle_invalid")
	if got.value != bundleOtherSHA256 {
		t.Errorf("another sha256: value %q", got.value)
	}
	if rows, files := w.stored(); rows != 0 || len(files) != 0 {
		t.Fatalf("after the refusals: %d rows, files %v", rows, files)
	}
}

// A body of 16 MiB and a byte is 413 body_too_large, one of 16 MiB is taken; a build whose
// manifest has no pages uploads nothing (422, manifest).
func TestAddonUIBundleBounds(t *testing.T) {
	w := newV3World(t)
	over := append(uiTar(t, uiPage), make([]byte, uibundle.BodyMax)...)[:uibundle.BodyMax+1]
	w.manifestBundle(bundleSum(over))
	expect(t, "16 MiB and a byte", w.upload(bytes.NewReader(over)), http.StatusRequestEntityTooLarge, "body_too_large")
	w.manifestBundle("")
	got := w.upload(bytes.NewReader(uiTar(t, uiPage)))
	expect(t, "no pages", got, http.StatusUnprocessableEntity, "bundle_invalid")
	if got.value != bundleNoManifest {
		t.Errorf("no pages: value %q", got.value)
	}
	if rows, files := w.stored(); rows != 0 || len(files) != 0 {
		t.Fatalf("after the refusals: %d rows, files %v", rows, files)
	}
	whole := over[:uibundle.BodyMax]
	w.manifestBundle(bundleSum(whole))
	expect(t, "16 MiB", w.upload(bytes.NewReader(whole)), http.StatusNoContent, "")
}

// An installation uploads one bundle at a time: a second one while the first is read is 429
// rate_limited with Retry-After, and the first goes on to the end.
func TestAddonUIBundleOneUploadAtATime(t *testing.T) {
	w := newV3World(t)
	body := uiTar(t, uiPage)
	w.manifestBundle(bundleSum(body))
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pr.Close() }) // a write left waiting by a failure returns
	first := make(chan addonAnswer, 1)
	go func() { first <- w.upload(pr) }()
	// The write returns once the handler reads the body: it holds its slot from then on. An
	// answer before that would leave the write waiting for good.
	written := make(chan error, 1)
	go func() {
		_, err := pw.Write(body[:512])
		written <- err
	}()
	select {
	case err := <-written:
		if err != nil {
			t.Fatal(err)
		}
	case got := <-first:
		t.Fatalf("the first upload answered before it read its body: %d %s", got.status, got.body)
	}
	second := w.upload(bytes.NewReader(body))
	expect(t, "a second upload", second, http.StatusTooManyRequests, "rate_limited")
	if second.retryAfter == "" || second.value != uploadsLimit {
		t.Errorf("a second upload: Retry-After %q, value %q", second.retryAfter, second.value)
	}
	if _, err := pw.Write(body[512:]); err != nil {
		t.Fatal(err)
	}
	if err := pw.Close(); err != nil {
		t.Fatal(err)
	}
	expect(t, "the first upload", <-first, http.StatusNoContent, "")
}

// A body whose Content-Length is past 16 MiB is 413 body_too_large unread, whatever it holds:
// this one breaks a rule at its first entry, which the same body sent as a stream is refused
// for with 422. Nothing is written.
func TestAddonUIBundleDeclaredPastTheBound(t *testing.T) {
	w := newV3World(t)
	body := make([]byte, uibundle.BodyMax+1)
	copy(body, uiTar(t, uiEntry{name: "app.js", link: "/etc/passwd"}, uiPage))
	w.manifestBundle(bundleSum(body))
	expect(t, "a Content-Length past the bound", w.upload(bytes.NewReader(body), "Content-Length", strconv.Itoa(len(body))),
		http.StatusRequestEntityTooLarge, "body_too_large")
	if rows, files := w.stored(); rows != 0 || len(files) != 0 {
		t.Fatalf("after the refusal: %d rows, files %v", rows, files)
	}
	w.clock.Add(int64(uploadPause / time.Second))
	expect(t, "the body as a stream", w.upload(bytes.NewReader(body)), http.StatusUnprocessableEntity, "bundle_invalid")
}

// A refused upload makes the installation wait: its next upload of the bundle its manifest
// names is 429 rate_limited with Retry-After until the pause ends, then read again, and the
// pause after a second refusal in a row is twice as long. Another bundle, of a manifest
// approved since, is read at once.
func TestAddonUIBundleWaitsAfterARefusal(t *testing.T) {
	w := newV3World(t)
	bad := uiTar(t, uiPage, uiEntry{name: "app.js", link: "/etc/passwd"})
	w.manifestBundle(bundleSum(bad))
	expect(t, "the refusal", w.upload(bytes.NewReader(bad)), http.StatusUnprocessableEntity, "bundle_invalid")
	waits := func(name string, pause time.Duration) {
		t.Helper()
		got := w.upload(bytes.NewReader(bad))
		expect(t, name, got, http.StatusTooManyRequests, "rate_limited")
		secs, err := strconv.Atoi(got.retryAfter)
		if got.value != uploadsLimit || err != nil || secs <= int((pause-uploadPause)/time.Second) || secs > int(pause/time.Second) {
			t.Errorf("%s: value %q, Retry-After %q, want within %v", name, got.value, got.retryAfter, pause)
		}
	}
	waits("a retry at once", uploadPause)
	w.clock.Add(int64(uploadPause / time.Second))
	expect(t, "a retry after the pause", w.upload(bytes.NewReader(bad)), http.StatusUnprocessableEntity, "bundle_invalid")
	waits("a retry after a second refusal", 2*uploadPause)
	good := uiTar(t, uiPage)
	w.manifestBundle(bundleSum(good))
	expect(t, "another bundle", w.upload(bytes.NewReader(good)), http.StatusNoContent, "")
}

// In the pause every upload of the bundle is 429, one whose Content-Length is past 16 MiB too:
// the pause comes before the size, so such an upload neither gets a 413 of its own nor makes
// the pause longer, and the next upload after the first pause is read.
func TestAddonUIBundleDeclaredPastTheBoundInThePause(t *testing.T) {
	w := newV3World(t)
	bad := uiTar(t, uiPage, uiEntry{name: "app.js", link: "/etc/passwd"})
	w.manifestBundle(bundleSum(bad))
	expect(t, "the refusal", w.upload(bytes.NewReader(bad)), http.StatusUnprocessableEntity, "bundle_invalid")
	over := make([]byte, uibundle.BodyMax+1)
	got := w.upload(bytes.NewReader(over), "Content-Length", strconv.Itoa(len(over)))
	expect(t, "a Content-Length past the bound in the pause", got, http.StatusTooManyRequests, "rate_limited")
	if got.value != uploadsLimit || got.retryAfter == "" {
		t.Errorf("a Content-Length past the bound in the pause: value %q, Retry-After %q", got.value, got.retryAfter)
	}
	w.clock.Add(int64(uploadPause / time.Second))
	expect(t, "a retry after the first pause", w.upload(bytes.NewReader(bad)), http.StatusUnprocessableEntity, "bundle_invalid")
}

// A body that breaks off is 400, no fault of the bundle, and nothing of it is written.
func TestAddonUIBundleBodyBreaksOff(t *testing.T) {
	w := newV3World(t)
	body := uiTar(t, uiPage, uiEntry{name: "app.js", body: strings.Repeat("x", 4096)})
	w.manifestBundle(bundleSum(body))
	cut := io.MultiReader(bytes.NewReader(body[:len(body)/2]), iotest.ErrReader(errors.New("connection lost")))
	expect(t, "a body cut", w.upload(cut), http.StatusBadRequest, "the body could not be read")
	if rows, files := w.stored(); rows != 0 || len(files) != 0 {
		t.Fatalf("after the body broke off: %d rows, files %v", rows, files)
	}
}

// cancelAtEOF is a body that cancels its request's context once it is read to its end, as
// net/http does when the client hangs up after its last byte: the server's read in the
// background meets the end of the connection then.
type cancelAtEOF struct {
	body   io.Reader
	cancel context.CancelFunc
}

func (c *cancelAtEOF) Read(p []byte) (int, error) {
	n, err := c.body.Read(p)
	if errors.Is(err, io.EOF) {
		c.cancel()
	}
	return n, err
}

// A body read whole whose client hangs up before the answer is kept all the same: it broke no
// rule, and a save cut there would leave its files written without an index, for the next
// upload to read and write them all again with no refusal to pause it. That one is 204 unread.
func TestAddonUIBundleClientGoneAfterTheBody(t *testing.T) {
	w := newV3World(t)
	body := uiGzip(t, uiTar(t, uiPage, uiEntry{name: "assets/app.js", body: "app()"}))
	w.manifestBundle(bundleSum(body))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodPut, uiBundlePath, &cancelAtEOF{body: bytes.NewReader(body), cancel: cancel})
	r.Header.Set("Authorization", bearerAccess+w.token)
	rec := httptest.NewRecorder()
	w.via(v3Peer, true).ServeHTTP(rec, r)
	if have := w.haveBundle(bundleSum(body)); rec.Code != http.StatusNoContent || !have {
		t.Fatalf("a bundle read whole, its client gone: %d, have %t", rec.Code, have)
	}
	expect(t, "the next upload, unread", w.upload(strings.NewReader("no tar at all")), http.StatusNoContent, "")
}

// A bundle the panel fails to keep is 500, and its installation waits as after a refusal: an
// addon that uploaded again at once would have the panel read and write the same bytes on end.
// Its next upload of the bundle is 429 rate_limited with Retry-After.
func TestAddonUIBundleSaveFailurePauses(t *testing.T) {
	w := newV3World(t)
	body := uiTar(t, uiPage)
	w.manifestBundle(bundleSum(body))
	// A file where the folder of the bundles goes: no file of a bundle can be written.
	if err := os.WriteFile(w.uiDir, []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := w.upload(bytes.NewReader(body)); got.status != http.StatusInternalServerError {
		t.Fatalf("a bundle not kept: %d %s", got.status, got.body)
	}
	got := w.upload(bytes.NewReader(body))
	expect(t, "the next upload", got, http.StatusTooManyRequests, "rate_limited")
	if got.value != uploadsLimit || got.retryAfter == "" {
		t.Errorf("the next upload: value %q, Retry-After %q", got.value, got.retryAfter)
	}
}

// The upload is the addon listener's alone, whoever calls on the main one, and a build whose
// grant is suspended uploads nothing.
func TestAddonUIBundleListenerAndGrant(t *testing.T) {
	w := newV3World(t)
	body := uiTar(t, uiPage)
	w.manifestBundle(bundleSum(body))
	main := w.via(v3Peer, false)
	expect(t, "the addon's token on the main listener", send(main, http.MethodPut, uiBundlePath, bytes.NewReader(body),
		"Authorization", bearerAccess+w.token), http.StatusUnauthorized, "wrong_listener")
	expect(t, "the admin on the main listener", send(main, http.MethodPut, uiBundlePath, bytes.NewReader(body),
		"Cookie", auth.CookieName+"="+w.cookie, "X-CSRF-Token", w.csrf), http.StatusUnauthorized, "wrong_listener")
	w.exec(`UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1 WHERE iid = $1`, v3IID)
	expect(t, "a suspended grant", w.upload(bytes.NewReader(body)), http.StatusForbidden, "grant_suspended")
	if rows, files := w.stored(); rows != 0 || len(files) != 0 {
		t.Fatalf("after the refusals: %d rows, files %v", rows, files)
	}
}
