package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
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
// as a stream up to its BodyMax and checks every rule as it goes; a body whose Content-Length
// is past BodyMax is refused unread. The sha256 names the bundle, so one the panel has answers
// 204 unread, without an Idempotency-Key. Nothing is written before every rule holds, and no
// transaction is open while the body is read. A refused upload, and one the panel failed to
// save, pauses the installation's next ones of the bundle (uploadSlots).

const (
	uiBundleOp   = "put-addon-ui-bundle"
	uiBundlePath = "/api/v1/addon/ui/bundle"
	// uploadsLimit names the bounds of uploadSlots in a refusal (rate_limited's value): they are
	// the panel's own, no budget of budgets.yaml.
	uploadsLimit = "ui_bundle_uploads"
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

type addonUIBundleInput struct {
	// body is the request's, which the handler reads itself once it has a slot.
	body io.Reader
	// size is the body's Content-Length, -1 for a body that declares none (chunked).
	size int64
	lang spec.Lang
}

func (in *addonUIBundleInput) Resolve(ctx huma.Context) []error {
	in.body, in.size, in.lang = ctx.BodyReader(), declaredSize(ctx.Header("Content-Length")), addonLang(ctx)
	return nil
}

// declaredSize is the size a Content-Length declares, -1 without one: the server has refused a
// request whose Content-Length is no number before it reaches a handler.
func declaredSize(contentLength string) int64 {
	size, err := strconv.ParseInt(contentLength, 10, 64)
	if err != nil {
		return -1
	}
	return size
}

func (h *handlers) registerAddonUIBundle() {
	op := huma.Operation{OperationID: uiBundleOp, Method: http.MethodPut, Path: uiBundlePath, Summary: "Загрузить бандл страниц",
		Description: "Только на слушателе аддонов. Тело — tar (ustar или PAX) или tar в gzip до 16 МиБ, его sha256 равен `contributes.ui.bundle` " +
			"манифеста запущенной сборки. Правила файла — в разделе «Бандл страниц» справочника очереди. Бандл с этим sha256 у панели уже есть — " +
			"204, тело не разбирается; `Idempotency-Key` не нужен. Отказы: 413 `body_too_large`, с `Content-Length` больше 16 МиБ — сразу, тело не читается; " +
			"422 `bundle_invalid` с путём записи или правилом в `errors[0].value` (без значения — архив целиком, например битый или обрезанный), ничего не записано; " +
			"429 `rate_limited` со значением `ui_bundle_uploads` и `Retry-After`, пока идёт другая загрузка этой установки или две загрузки панели, " +
			"а после отказа в этом бандле (413, 422, оборванное тело или сбой панели при записи, 500) — 30 секунд, за каждый следующий отказ подряд вдвое дольше, до 10 минут. " +
			"В паузе 429 получает любая загрузка этого бандла, с `Content-Length` больше 16 МиБ тоже.",
		Tags: []string{"addon"}, Security: []map[string][]string{{}}, DefaultStatus: http.StatusNoContent}
	// The handler reads the body itself, as a stream, so huma documents none. Both archives are
	// one body type, application/octet-stream: uibundle tells a gzip by its first bytes, the
	// handler never reads Content-Type, and the Python SDK's generator drops an operation
	// whose body is application/gzip or application/x-tar.
	op.RequestBody = &huma.RequestBody{Required: true, Content: octetStream(),
		Description: "Архив бандла до 16 МиБ: tar или tar в gzip. Вид архива панель узнаёт по первым байтам, `Content-Type` не проверяет"}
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
	switch {
	case err != nil:
		return nil, err
	case have:
		return &struct{}{}, nil
	}
	if err := h.uploadUIBundle(ctx, p.IID, p.UIBundle, in); err != nil {
		return nil, err
	}
	return &struct{}{}, nil
}

// uploadUIBundle reads the body as bundle, which iid's manifest names and the panel has not
// got, and keeps it. The pause after a refused upload comes before the size the body declares:
// in the pause every upload of the bundle is 429, and one declared past the bound does not
// make the pause longer.
func (h *handlers) uploadUIBundle(ctx context.Context, iid, bundle string, in *addonUIBundleInput) error {
	gate, now := h.d.AddonGate, h.d.Now()
	if pause := gate.uploads.pause(iid, bundle, now); pause > 0 {
		return uploadsRefused(pause, in.lang)
	}
	if in.size > uibundle.BodyMax {
		// Refused unread, before a slot: the body declares it is past the bound.
		gate.uploads.refuse(iid, bundle, now)
		return v3auth.NewProblem(addonauth.CodeBodyTooLarge, in.lang)
	}
	release, wait := gate.uploads.take(iid, bundle, now)
	if release == nil {
		return uploadsRefused(wait, in.lang)
	}
	defer release()
	b, refusal := h.readUIBundle(in, bundle)
	if refusal != nil {
		gate.uploads.refuse(iid, bundle, h.d.Now())
		return refusal
	}
	// The body is read whole and keeps every rule, so it is saved to the end whether its
	// client waits for the answer or not: net/http cancels the request's context once the
	// client hangs up after its last byte, and a save cut there would leave the files written
	// without an index, for the next upload to read and write them all again.
	ctx = context.WithoutCancel(ctx)
	if err := h.addonStillIn(ctx, in.lang); err != nil {
		return err // stopped or removed while the body came: the bundle is not at fault
	}
	if err := gate.UIBundles.Save(ctx, iid, b); err != nil {
		// Paused as a refusal is: nothing else bounds an addon that uploads again at once.
		gate.uploads.refuse(iid, bundle, h.d.Now())
		return err
	}
	gate.uploads.forgive(iid)
	return nil
}

// readUIBundle reads the body as the bundle want; the error refuses it.
func (h *handlers) readUIBundle(in *addonUIBundleInput, want string) (*uibundle.Bundle, error) {
	b, err := uibundle.Read(in.body)
	if err != nil {
		return nil, h.bundleReadRefusal(err, in.lang)
	}
	if b.SHA256 != want {
		return nil, bundleInvalid(bundleOtherSHA256, "the body is "+b.SHA256+", the manifest names "+want, in.lang)
	}
	return b, nil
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

// uploadsRefused is 429 rate_limited for an upload that found no slot, with Retry-After of
// wait: for a busy one, or for the pause after a refused one.
func uploadsRefused(wait time.Duration, lang spec.Lang) error {
	p := v3auth.NewProblem(addonauth.CodeRateLimited, lang)
	p.Errors = []*huma.ErrorDetail{{Message: string(addonauth.CodeRateLimited), Value: uploadsLimit}}
	return huma.ErrorWithHeaders(p, http.Header{"Retry-After": {retryAfter(wait)}})
}
