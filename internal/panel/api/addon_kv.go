package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/addonkv"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// The addon's own store on the addon listener (spec §9.2, addon_api.yaml): addonkv, which
// Panel API v2 serves too, over the namespace of the installation the token names, never one
// a request names (И9). A value is the bytes the addon put, as in v2 (§16.9.4); where an
// answer is JSON (the list, the batch) a value that is JSON goes in it as it is and any other,
// one nested past bodyDepthMax too, in base64.

// kvBudget is the budget of spec/addons/budgets.yaml a full store refuses with.
const kvBudget = "kv_mib"

const kvKeyPath = "/api/v1/addon/kv/{key}"

// AddonHintLang, embedded in the input of an addon-only operation, is the language of a
// refusal's hint. It is exported for huma alone, which resolves no unexported field.
type AddonHintLang struct{ lang spec.Lang }

func (l *AddonHintLang) Resolve(ctx huma.Context) []error {
	l.lang = addonLang(ctx)
	return nil
}

type addonKVKeyInput struct {
	AddonHintLang
	Key string `path:"key" doc:"1–256 знаков из A-Z a-z 0-9 . _ : / -, кроме «.» и «..»; «/» в пути передаётся как %2F"`
}

type addonKVGetOutput struct {
	ContentType string `header:"Content-Type"`
	ETag        string `header:"ETag" doc:"Версия значения в кавычках"`
	Body        []byte
}

type addonKVPutInput struct {
	Key      string `path:"key" doc:"1–256 знаков из A-Z a-z 0-9 . _ : / -, кроме «.» и «..»; «/» в пути передаётся как %2F"`
	TTL      int64  `query:"ttl" minimum:"1" maximum:"31622400" doc:"Секунды до истечения, до 366 суток; без него значение живёт до удаления"`
	IfAbsent bool   `query:"if_absent" doc:"1 — записать, только если живого значения нет"`
	IfMatch  string `header:"If-Match" doc:"Версия: записать только поверх неё"`
	value    []byte
	lang     spec.Lang
}

// Resolve reads the value, no more than a byte past its limit: a body of any size is 413
// kv_value_too_large rather than read whole. The input resolves its hint's language too, as
// huma calls no resolver embedded in one that has its own.
func (in *addonKVPutInput) Resolve(ctx huma.Context) []error {
	in.lang = addonLang(ctx)
	value, err := io.ReadAll(io.LimitReader(ctx.BodyReader(), addonkv.MaxValue+1))
	if err != nil {
		return []error{huma.Error400BadRequest("the body could not be read")}
	}
	in.value = value
	return nil
}

type addonKVPutOutput struct {
	ETag string `header:"ETag" doc:"Новая версия в кавычках"`
	Body struct {
		Version int64 `json:"version" doc:"Новая версия"`
	}
}

type addonKVDeleteInput struct {
	AddonHintLang
	Key     string `path:"key" doc:"1–256 знаков из A-Z a-z 0-9 . _ : / -, кроме «.» и «..»; «/» в пути передаётся как %2F"`
	IfMatch string `header:"If-Match" doc:"Версия: удалить только её"`
}

type addonKVListInput struct {
	AddonHintLang
	Prefix string `query:"prefix" doc:"Начало ключей; пусто — все"`
	Cursor string `query:"cursor" doc:"next_cursor прошлой страницы"`
	Limit  int    `query:"limit" minimum:"1" maximum:"1000" default:"100" doc:"Ключей на странице, не больше"`
}

// AddonKVItem is a key of the addon's store with its value.
type AddonKVItem struct {
	Key         string          `json:"key"`
	Value       json.RawMessage `json:"value,omitempty" doc:"Значение, если это JSON в UTF-8 с вложенностью до 100: как JSON, без незначащих пробелов"`
	ValueBase64 *string         `json:"value_base64,omitempty" doc:"Любое другое значение, в base64; у элемента всегда одно из двух полей"`
	Version     int64           `json:"version"`
	ExpiresAt   *time.Time      `json:"expires_at" doc:"Когда значение истечёт; null — живёт до удаления"`
}

type addonKVListOutput struct {
	Body struct {
		Items      []AddonKVItem `json:"items"`
		NextCursor *string       `json:"next_cursor" doc:"cursor следующей страницы; null — эта последняя"`
	}
}

type addonKVIncrInput struct {
	AddonHintLang
	Body struct {
		_   struct{} `additionalProperties:"true"`
		Key string   `json:"key" doc:"1–256 знаков из A-Z a-z 0-9 . _ : / -, кроме «.» и «..»"`
		By  *int64   `json:"by,omitempty" doc:"Сколько прибавить, можно меньше нуля; без него 1"`
		TTL int64    `json:"ttl,omitempty" minimum:"1" maximum:"31622400" doc:"Секунды до истечения итога; без него срок прежнего значения остаётся"`
	}
}

type addonKVIncrOutput struct {
	Body struct {
		Key     string `json:"key"`
		Value   int64  `json:"value" doc:"Итог"`
		Version int64  `json:"version"`
	}
}

// AddonKVOp is one operation of a batch.
type AddonKVOp struct {
	_        struct{}        `additionalProperties:"true"`
	Op       string          `json:"op" enum:"get,put,delete"`
	Key      string          `json:"key" doc:"1–256 знаков из A-Z a-z 0-9 . _ : / -, кроме «.» и «..»"`
	Value    json.RawMessage `json:"value,omitempty" doc:"put: значение, любой JSON; хранится его текст"`
	TTL      int64           `json:"ttl,omitempty" minimum:"1" maximum:"31622400" doc:"put: секунды до истечения"`
	IfAbsent bool            `json:"if_absent,omitempty" doc:"put: только если живого значения нет"`
	IfMatch  *int64          `json:"if_match,omitempty" doc:"put, delete: только поверх этой версии"`
}

type addonKVBatchInput struct {
	AddonHintLang
	Body struct {
		_   struct{}    `additionalProperties:"true"`
		Ops []AddonKVOp `json:"ops" minItems:"1" maxItems:"100"`
	}
}

// AddonKVResult is what one operation of a batch came to.
type AddonKVResult struct {
	Status      int             `json:"status" doc:"Статус, как у такой же операции отдельно"`
	Value       json.RawMessage `json:"value,omitempty" doc:"get: значение, если это JSON в UTF-8 с вложенностью до 100: как JSON, без незначащих пробелов"`
	ValueBase64 *string         `json:"value_base64,omitempty" doc:"get: любое другое значение, в base64"`
	Version     int64           `json:"version,omitempty" doc:"get и put: версия значения"`
	Code        string          `json:"code,omitempty" doc:"Код отказа из справочника ошибок"`
}

type addonKVBatchOutput struct {
	Body struct {
		Results []AddonKVResult `json:"results"`
	}
}

// addonKV serves the operations of the store.
type addonKV struct {
	store *addonkv.Store
	// stillIn is addonStillIn.
	stillIn func(ctx context.Context, lang spec.Lang) error
}

func (h *handlers) registerAddonKV() {
	kv := addonKV{store: addonkv.New(h.d.Store, h.d.Settings, h.d.Now), stillIn: h.addonStillIn}
	huma.Register(h.api, kvOperation("list-addon-kv", http.MethodGet, "/api/v1/addon/kv", "Ключи KV со значениями",
		"Живые ключи по префиксу в порядке ключей. Значение, которое является JSON в UTF-8 с вложенностью до 100, приходит в `value` как JSON без незначащих пробелов, "+
			"другое — в `value_base64`; байт в байт значение отдаёт `GET /api/v1/addon/kv/{key}`. Страница — не больше `limit` ключей и около 1 МиБ "+
			"значений, хотя бы одно: следующую даёт `cursor` из `next_cursor`, `null` — страница последняя."), kv.list)
	get := kvOperation("get-addon-kv", http.MethodGet, kvKeyPath, "Значение KV",
		"Значение — байты, как их записали, версия — в `ETag`. Нет ключа или истёк срок — 404.")
	get.Responses = map[string]*huma.Response{"200": {Description: "Значение", Content: octetStream()}}
	huma.Register(h.api, get, kv.get)
	put := kvOperation("put-addon-kv", http.MethodPut, kvKeyPath, "Записать значение KV",
		"Тело — значение до 64 КиБ, больше — 413 `kv_value_too_large`. `?if_absent=1` пишет, только если живого значения нет; "+
			"`If-Match` — только поверх этой версии. Условие не выполнено — 412 `kv_version_mismatch`, квота занята — 507 `kv_quota_exceeded`. "+
			"Ключ занимает в квоте свои байты, байты значения и ещё 80 байт. Версия растёт, пока у ключа есть значение; удалённый ключ начинает версии с 1.")
	// The handler reads the body itself (addonKVPutInput.Resolve), so huma documents none.
	put.RequestBody = &huma.RequestBody{Description: "Значение, до 64 КиБ", Content: octetStream()}
	huma.Register(h.api, put, kv.put)
	del := kvOperation("delete-addon-kv", http.MethodDelete, kvKeyPath, "Удалить ключ KV",
		"С `If-Match` — только эту версию, иначе 412 `kv_version_mismatch`. Ключа нет — тоже 204. Следующая запись ключа начинает версии с 1.")
	del.DefaultStatus = http.StatusNoContent
	huma.Register(h.api, del, kv.delete)
	incr := kvOperation("incr-addon-kv", http.MethodPost, "/api/v1/addon/kv-incr", "Счётчик KV",
		"Прибавляет `by` к целому числу под ключом и отдаёт итог; живого значения нет — счёт с 0. Без `ttl` срок прежнего значения остаётся. "+
			"Значение не целое число или итог не помещается в 64 бита — 422, квота занята — 507 `kv_quota_exceeded`. "+
			"Тело — до 16 КиБ, больше — 413 `body_too_large`.")
	incr.MaxBodyBytes = addonShortBodyMax
	huma.Register(h.api, incr, kv.incr)
	huma.Register(h.api, kvOperation("batch-addon-kv", http.MethodPost, "/api/v1/addon/kv-batch", "До 100 операций KV разом",
		"Операции get, put и delete идут по порядку с теми же условиями, что отдельно: следующая видит, что сделала прошлая. "+
			"У каждой свой статус и код; отказ одной не отменяет другие. Неверная операция — 422 всего пакета, и ни одна не выполняется. "+
			"Тело — до 1 МиБ, больше — 413 `body_too_large`. Значение get приходит, как в списке; ответ несёт около 1 МиБ значений, "+
			"get сверх этого получает 413 `kv_answer_full`."), kv.batch)
}

// kvOperation is an operation of the store: the addon listener's alone, with the
// installation's token mat_, which no scheme of the admin's API describes.
func kvOperation(id, method, path, summary, description string) huma.Operation {
	return huma.Operation{OperationID: id, Method: method, Path: path, Summary: summary, Description: description,
		Tags: []string{"addon"}, Security: []map[string][]string{{}}}
}

// octetStream is a body of bytes the handler reads or writes itself, a KV value or a bundle's
// archive: application/octet-stream, with the schema the SDK generators need to see bytes in it.
func octetStream() map[string]*huma.MediaType {
	return map[string]*huma.MediaType{"application/octet-stream": {Schema: &huma.Schema{Type: huma.TypeString, Format: "binary"}}}
}

func (kv addonKV) get(ctx context.Context, in *addonKVKeyInput) (*addonKVGetOutput, error) {
	ns, err := kvNamespace(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	e, err := kv.store.Do(ctx, ns, addonkv.Op{Kind: addonkv.OpGet, Key: in.Key})
	if err != nil {
		return nil, kvRefusal(err, "path.key", in.lang)
	}
	return &addonKVGetOutput{ContentType: "application/octet-stream", ETag: addonkv.ETag(e.Version), Body: e.Value}, nil
}

func (kv addonKV) put(ctx context.Context, in *addonKVPutInput) (*addonKVPutOutput, error) {
	ns, err := kvNamespace(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	want, err := addonkv.IfMatch(in.IfMatch)
	if err != nil {
		return nil, fieldErr("header.If-Match", err.Error())
	}
	// The value has come since the token was read (Resolve).
	if err := kv.stillIn(ctx, in.lang); err != nil {
		return nil, err
	}
	e, err := kv.store.Do(ctx, ns, addonkv.Op{Kind: addonkv.OpPut, Key: in.Key, Value: in.value, TTL: in.TTL, IfAbsent: in.IfAbsent, IfMatch: want})
	if err != nil {
		return nil, kvRefusal(err, "path.key", in.lang)
	}
	out := &addonKVPutOutput{ETag: addonkv.ETag(e.Version)}
	out.Body.Version = e.Version
	return out, nil
}

func (kv addonKV) delete(ctx context.Context, in *addonKVDeleteInput) (*struct{}, error) {
	ns, err := kvNamespace(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	want, err := addonkv.IfMatch(in.IfMatch)
	if err != nil {
		return nil, fieldErr("header.If-Match", err.Error())
	}
	if _, err := kv.store.Do(ctx, ns, addonkv.Op{Kind: addonkv.OpDelete, Key: in.Key, IfMatch: want}); err != nil {
		return nil, kvRefusal(err, "path.key", in.lang)
	}
	return &struct{}{}, nil
}

func (kv addonKV) list(ctx context.Context, in *addonKVListInput) (*addonKVListOutput, error) {
	ns, err := kvNamespace(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	// A prefix and a cursor are keys or the start of one: anything else matches nothing.
	if in.Prefix != "" && !addonkv.ValidPrefix(in.Prefix) {
		return nil, fieldErr("query.prefix", addonkv.ErrBadKey.Error())
	}
	if in.Cursor != "" && !addonkv.ValidPrefix(in.Cursor) {
		return nil, fieldErr("query.cursor", addonkv.ErrBadKey.Error())
	}
	page, next, err := kv.store.List(ctx, ns, in.Prefix, in.Cursor, in.Limit)
	if err != nil {
		return nil, err
	}
	out := &addonKVListOutput{}
	out.Body.Items = make([]AddonKVItem, len(page))
	for i, e := range page {
		item := AddonKVItem{Key: e.Key, Version: e.Version}
		item.Value, item.ValueBase64 = kvValue(e.Value)
		if e.ExpiresAt != 0 {
			end := time.Unix(e.ExpiresAt, 0).UTC()
			item.ExpiresAt = &end
		}
		out.Body.Items[i] = item
	}
	if next != "" {
		out.Body.NextCursor = &next
	}
	return out, nil
}

func (kv addonKV) incr(ctx context.Context, in *addonKVIncrInput) (*addonKVIncrOutput, error) {
	ns, err := kvNamespace(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	by := int64(1)
	if in.Body.By != nil {
		by = *in.Body.By
	}
	e, err := kv.store.Do(ctx, ns, addonkv.Op{Kind: addonkv.OpIncr, Key: in.Body.Key, By: by, TTL: in.Body.TTL})
	if err != nil {
		return nil, kvRefusal(err, "body.key", in.lang)
	}
	count, err := addonkv.ParseInt(e.Value)
	if err != nil {
		return nil, fmt.Errorf("kv incr wrote %q: %w", e.Value, err)
	}
	out := &addonKVIncrOutput{}
	out.Body.Key, out.Body.Value, out.Body.Version = e.Key, count, e.Version
	return out, nil
}

func (kv addonKV) batch(ctx context.Context, in *addonKVBatchInput) (*addonKVBatchOutput, error) {
	ns, err := kvNamespace(ctx, in.lang)
	if err != nil {
		return nil, err
	}
	ops, err := kvBatchOps(in.Body.Ops)
	if err != nil {
		return nil, err
	}
	results, err := kv.store.Apply(ctx, ns, ops)
	if err != nil {
		return nil, err
	}
	out := &addonKVBatchOutput{}
	out.Body.Results = kvResults(ops, results, in.lang)
	return out, nil
}

// kvResults are the answers of a batch's operations. The values of its gets stop at about
// addonkv.AnswerBytes, one value at least, as a page of the list does: a get whose value would
// carry the answer past that is 413 kv_answer_full, and the addon reads that key alone. The
// store has read them all by then, at most 100 values of 64 KiB; the bound keeps the answer
// near a MiB, a third more in base64.
func kvResults(ops []addonkv.Op, results []addonkv.Result, lang spec.Lang) []AddonKVResult {
	out := make([]AddonKVResult, len(results))
	carried := 0
	for i, r := range results {
		if ops[i].Kind == addonkv.OpGet && r.Err == nil {
			if carried > 0 && carried+len(r.Entry.Value) > addonkv.AnswerBytes {
				p := v3auth.NewProblem(addonauth.CodeKVAnswerFull, lang)
				out[i] = AddonKVResult{Status: p.Status, Code: p.Detail}
				continue
			}
			carried += len(r.Entry.Value)
		}
		out[i] = kvResult(ops[i].Kind, r, lang)
	}
	return out
}

// kvOpKinds are the operations a batch takes, by their name in it.
var kvOpKinds = map[string]addonkv.OpKind{"get": addonkv.OpGet, "put": addonkv.OpPut, "delete": addonkv.OpDelete}

// kvBatchOps are a batch's operations for addonkv. A malformed one refuses the batch with
// every fault named, before any runs.
func kvBatchOps(in []AddonKVOp) ([]addonkv.Op, error) {
	ops := make([]addonkv.Op, len(in))
	var faults []error
	for i, o := range in {
		at := fmt.Sprintf("body.ops[%d]", i)
		if !addonkv.ValidKey(o.Key) {
			faults = append(faults, fieldDetail(at+".key", addonkv.ErrBadKey.Error(), o.Key))
		}
		kind := kvOpKinds[o.Op]
		if kind == addonkv.OpPut && len(o.Value) == 0 {
			faults = append(faults, fieldDetail(at+".value", "a put needs a value", nil))
		}
		ops[i] = addonkv.Op{Kind: kind, Key: o.Key, Value: o.Value, TTL: o.TTL, IfAbsent: o.IfAbsent, IfMatch: o.IfMatch}
	}
	if len(faults) > 0 {
		return nil, fieldErrs(faults...)
	}
	return ops, nil
}

// kvResult is the answer of one operation of a batch: the status and code it would get alone.
func kvResult(kind addonkv.OpKind, r addonkv.Result, lang spec.Lang) AddonKVResult {
	if p := kvProblem(r.Err, lang); p != nil {
		return AddonKVResult{Status: p.Status, Code: p.Detail}
	}
	switch {
	case errors.Is(r.Err, addonkv.ErrNotFound):
		return AddonKVResult{Status: http.StatusNotFound}
	case r.Err != nil:
		// No other refusal comes of get, put and delete: one that does is the panel's fault.
		return AddonKVResult{Status: http.StatusInternalServerError}
	case kind == addonkv.OpDelete:
		return AddonKVResult{Status: http.StatusNoContent}
	case kind == addonkv.OpGet:
		res := AddonKVResult{Status: http.StatusOK, Version: r.Entry.Version}
		res.Value, res.ValueBase64 = kvValue(r.Entry.Value)
		return res
	}
	return AddonKVResult{Status: http.StatusOK, Version: r.Entry.Version}
}

// kvValue is a value as a JSON answer carries it: as it is when it is JSON, in base64 when it
// is anything else the addon put. JSON nested past bodyDepthMax is anything else: with the levels of
// the answer around it encoding/json might refuse the whole answer.
func kvValue(b []byte) (json.RawMessage, *string) {
	if utf8.Valid(b) && json.Valid(b) && !nestedPast(b, bodyDepthMax) {
		return json.RawMessage(b), nil
	}
	s := base64.StdEncoding.EncodeToString(b)
	return nil, &s
}

// kvNamespace is the store of the installation the token names.
func kvNamespace(ctx context.Context, lang spec.Lang) (string, error) {
	p, ok := v3auth.PrincipalOf(ctx)
	if !ok {
		return "", v3auth.NewProblem(addonauth.CodeUnauthorized, lang)
	}
	return p.IID, nil
}

// kvRefusal is the answer to an error of addonkv: the contract's refusal, 404 for no value,
// 422 for a key (at keyAt) that is none or holds no count, or the panel's own failure.
func kvRefusal(err error, keyAt string, lang spec.Lang) error {
	if p := kvProblem(err, lang); p != nil {
		return p
	}
	switch {
	case errors.Is(err, addonkv.ErrNotFound):
		return huma.Error404NotFound("not_found")
	case errors.Is(err, addonkv.ErrBadKey), errors.Is(err, addonkv.ErrNotInteger):
		return fieldErr(keyAt, err.Error())
	case errors.Is(err, addonkv.ErrOverflow):
		return fieldErr("body.by", err.Error())
	}
	return err
}

// kvProblem is the refusal errors.yaml gives err; nil when it gives none.
func kvProblem(err error, lang spec.Lang) *v3auth.Problem {
	switch {
	case errors.Is(err, addonkv.ErrVersionMismatch):
		return v3auth.NewProblem(addonauth.CodeKVVersionMismatch, lang)
	case errors.Is(err, addonkv.ErrTooLarge):
		return v3auth.NewProblem(addonauth.CodeKVValueTooLarge, lang)
	case errors.Is(err, addonkv.ErrQuotaExceeded):
		p := v3auth.NewProblem(addonauth.CodeKVQuotaExceeded, lang)
		p.Errors = []*huma.ErrorDetail{{Location: "budget", Message: string(addonauth.CodeKVQuotaExceeded), Value: kvBudget}}
		return p
	}
	return nil
}
