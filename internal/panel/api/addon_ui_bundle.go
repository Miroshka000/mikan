package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/uibundle"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// The bundle of an addon's pages (spec §8.6, put-addon-ui-bundle of addon_api.yaml): the archive
// the manifest of the build names by its sha256, which the addon uploads when the handshake
// says the panel has none. The body goes past addonIdempotent and its MiB: uibundle reads it
// as a stream up to its BodyMax and checks every rule as it goes. The sha256 names the bundle,
// so one the panel has answers 204 unread, without an Idempotency-Key. Nothing is written
// before every rule holds, and no transaction is open while the body is read.

const (
	uiBundleOp   = "put-addon-ui-bundle"
	uiBundlePath = "/api/v1/addon/ui/bundle"
	// uploadsAtOnce bounds the bundles the panel reads at once: each holds up to
	// uibundle.UnpackedMax of files in memory until they are written. An installation reads
	// one at a time.
	uploadsAtOnce = 2
	// uploadsLimit names that bound in a refusal (rate_limited's value): it is the panel's own,
	// no budget of budgets.yaml.
	uploadsLimit = "ui_bundle_uploads"
	// uploadRetry is when to come back after a refusal for a busy upload: one takes seconds.
	uploadRetry = 5 * time.Second
)

// The values of bundle_invalid the panel gives itself (errors.yaml); uibundle gives the rest.
const (
	bundleNoManifest  = "manifest" // the manifest has no contributes.ui
	bundleOtherSHA256 = "sha256"   // the body is not the bundle the manifest names
)

// errNoUIBundles: the panel keeps no bundles, as it runs without a data directory.
var errNoUIBundles = errors.New("addon ui bundle: no store of bundles")

// UIBundleStore keeps the bundles of the addons' pages (v3store.UIBundles).
type UIBundleStore interface {
	// Have: the installation has the bundle whole, its index and every file of it on disk.
	Have(ctx context.Context, iid, bundle string) (bool, error)
	// Save writes the files of a bundle uibundle.Read took, then its index.
	Save(ctx context.Context, iid string, b *uibundle.Bundle) error
}

// uploadSlots are the bundles the panel reads now, by installation. The panel is one process,
// as the rate counters of §4.6 are.
type uploadSlots struct {
	mu   sync.Mutex
	busy map[string]bool
}

// take holds a slot for an upload of iid until release; false: the panel reads uploadsAtOnce
// bundles now, or one of iid's.
func (u *uploadSlots) take(iid string) (release func(), ok bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if len(u.busy) >= uploadsAtOnce || u.busy[iid] {
		return nil, false
	}
	if u.busy == nil {
		u.busy = map[string]bool{}
	}
	u.busy[iid] = true
	return func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		delete(u.busy, iid)
	}, true
}

type addonUIBundleInput struct {
	// body is the request's, which the handler reads itself once it has a slot.
	body io.Reader
	lang spec.Lang
}

func (in *addonUIBundleInput) Resolve(ctx huma.Context) []error {
	in.body, in.lang = ctx.BodyReader(), addonLang(ctx)
	return nil
}

func (h *handlers) registerAddonUIBundle() {
	op := huma.Operation{OperationID: uiBundleOp, Method: http.MethodPut, Path: uiBundlePath, Summary: "Загрузить бандл страниц",
		Description: "Только на слушателе аддонов. Тело — tar (ustar или PAX) или tar в gzip до 16 МиБ, его sha256 равен `contributes.ui.bundle` " +
			"манифеста запущенной сборки. Правила файла — в разделе «Бандл страниц» справочника очереди. Бандл с этим sha256 у панели уже есть — " +
			"204, тело не разбирается; `Idempotency-Key` не нужен. Отказы: 413 `body_too_large`; 422 `bundle_invalid` с путём записи или правилом " +
			"в `errors[0].value`, ничего не записано; 429 `rate_limited` с `Retry-After`, пока идёт другая загрузка этой установки или две загрузки панели.",
		Tags: []string{"addon"}, Security: []map[string][]string{{}}, DefaultStatus: http.StatusNoContent}
	// The handler reads the body itself, as a stream, so huma documents none.
	binary := &huma.MediaType{Schema: &huma.Schema{Type: huma.TypeString, Format: "binary"}}
	op.RequestBody = &huma.RequestBody{Description: "Архив бандла, до 16 МиБ", Required: true,
		Content: map[string]*huma.MediaType{"application/x-tar": binary, "application/gzip": binary}}
	huma.Register(h.api, op, h.putAddonUIBundle)
}

func (h *handlers) putAddonUIBundle(ctx context.Context, in *addonUIBundleInput) (*struct{}, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return nil, v3auth.NewProblem(addonauth.CodeUnauthorized, in.lang)
	}
	if p.UIBundle == "" {
		return nil, bundleInvalid(bundleNoManifest, "the manifest of the build names no bundle: it has no contributes.ui", in.lang)
	}
	gate := h.d.AddonGate
	if gate.UIBundles == nil {
		return nil, errNoUIBundles
	}
	have, err := gate.UIBundles.Have(ctx, p.IID, p.UIBundle)
	if err != nil {
		return nil, err
	}
	if have {
		return &struct{}{}, nil
	}
	release, ok := gate.uploads.take(p.IID)
	if !ok {
		return nil, uploadsBusy(in.lang)
	}
	defer release()
	b, err := uibundle.Read(in.body)
	if err != nil {
		return nil, h.bundleReadRefusal(err, in.lang)
	}
	if b.SHA256 != p.UIBundle {
		return nil, bundleInvalid(bundleOtherSHA256, "the body is "+b.SHA256+", the manifest names "+p.UIBundle, in.lang)
	}
	if err := gate.UIBundles.Save(ctx, p.IID, b); err != nil {
		return nil, err
	}
	return &struct{}{}, nil
}

// bundleReadRefusal is the answer to what uibundle.Read refused the body with: 413 for a body
// past its limit, 422 for a bundle that breaks a rule, 400 for a body that could not be read.
func (h *handlers) bundleReadRefusal(err error, lang spec.Lang) error {
	var invalid *uibundle.Error
	switch {
	case errors.Is(err, uibundle.ErrTooLarge):
		return v3auth.NewProblem(addonauth.CodeBodyTooLarge, lang)
	case errors.As(err, &invalid):
		return bundleInvalid(invalid.Value, invalid.Reason, lang)
	}
	h.d.Log.Debug("addon bundle not read", "err", err)
	return huma.Error400BadRequest("the body could not be read")
}

// bundleInvalid is 422 bundle_invalid with value in errors[0].value, the path of the entry at
// fault or the rule broken, and what is wrong for the author; no value when no entry is.
func bundleInvalid(value, reason string, lang spec.Lang) *v3auth.Problem {
	p := v3auth.NewProblem(addonauth.CodeBundleInvalid, lang)
	detail := &huma.ErrorDetail{Location: "body", Message: reason}
	if value != "" {
		detail.Value = value
	}
	p.Errors = []*huma.ErrorDetail{detail}
	return p
}

// uploadsBusy is 429 rate_limited with Retry-After for an upload that found no slot.
func uploadsBusy(lang spec.Lang) error {
	p := v3auth.NewProblem(addonauth.CodeRateLimited, lang)
	p.Errors = []*huma.ErrorDetail{{Message: string(addonauth.CodeRateLimited), Value: uploadsLimit}}
	return huma.ErrorWithHeaders(p, http.Header{"Retry-After": {strconv.Itoa(int(uploadRetry / time.Second))}})
}
