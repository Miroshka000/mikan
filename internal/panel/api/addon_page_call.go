package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/audit"
)

// A call of an addon's page (spec §8.6): the frame's {method, params} reach the addon as an item
// ui.rpc of its interactive lane, and the caller waits for the answer. Which page calls and who
// opened it the panel says, never the frame, and a body with a credential of the panel's in it goes
// no further (§10.5). The addon carries the call out by its own grant; a support operator who may
// call it at all (supportOpensPages) leaves a line in the journal for each call.

const (
	addonPageCallPath = addonPagesPath + "/{page}/rpc"
	pageCallLane      = "interactive"
	pageCallKind      = "ui.rpc"
	// pageCallAgain is the Retry-After of a call whose addon takes no work: an addon that restarts,
	// or whose connection broke, polls again within seconds.
	pageCallAgain = 5 * time.Second
)

type addonPageCallInput struct {
	AddonPageInput
	Body struct {
		Method string          `json:"method" minLength:"1" maxLength:"64" pattern:"^[A-Za-z0-9_.-]+$" doc:"Метод, как его назвал кадр"`
		Params json.RawMessage `json:"params,omitempty" doc:"Любой JSON кадра; без поля аддон получает {}"`
		// The bounds are inbox.yaml's for ui.rpc (TestPageCallKeepsToTheContract).
		DeadlineMS int    `json:"deadline_ms,omitempty" minimum:"300" maximum:"15000" doc:"Сколько ждать ответа аддона, мс; без поля — 10 секунд"`
		Lang       string `json:"lang" enum:"ru,en" doc:"Язык админки: его ставит сама админка, а не кадр"`
	}
}

// AddonPageAnswer is what an addon answered a call of its page.
type AddonPageAnswer struct {
	OK     bool              `json:"ok" doc:"false — аддон сообщил об ошибке: она в error"`
	Result json.RawMessage   `json:"result,omitempty" doc:"Ответ аддона как есть"`
	Error  *AddonPageFailure `json:"error,omitempty"`
}

// AddonPageFailure is the failure of a call as the addon named it.
type AddonPageFailure struct {
	Code  string `json:"code" doc:"Код ошибки самого аддона"`
	Retry bool   `json:"retry" doc:"Вызов можно повторить позже"`
}

type addonPageCallOutput struct{ Body AddonPageAnswer }

func (h *handlers) registerAddonPageCall() {
	call := addonPageOp("call-addon-page-rpc", addonPageCallPath, "Вызов аддона его страницей", 0)
	call.Description = "Аддон получает элемент `ui.rpc` полосы `interactive`: страницу и открывшего её называет панель, а не кадр. " +
		"Ошибка, о которой сообщил сам аддон, — ответ 200 с `ok: false`. Аддон не забирает работу — 503 `addon_unavailable` с `Retry-After`, " +
		"взял и не ответил в срок — 504 `addon_timeout`. Значение, похожее на учётные данные панели, — 403 `admin_credential_refused`. " +
		"Вызов оператора поддержки пишется в журнал."
	huma.Register(h.api, call, h.callAddonPageRPC)
}

func (h *handlers) callAddonPageRPC(ctx context.Context, in *addonPageCallInput) (*addonPageCallOutput, error) {
	inst, err := h.openAddonPage(ctx, in.IID, in.Page)
	if err != nil {
		return nil, err
	}
	addons := h.d.AddonGate.Inbox
	if addons == nil || !inst.Live(h.d.Now()) {
		return nil, errAddonUnavailable()
	}
	item := inbox.Request{ID: inbox.NewItemID(), Lane: pageCallLane, Kind: pageCallKind, Deadline: time.Duration(in.Body.DeadlineMS) * time.Millisecond}
	if item.Body, err = h.pageCallBody(ctx, in.Body.Method, in.Body.Params); err != nil {
		return nil, err
	}
	if item.Ctx, err = h.pageCallContext(ctx, in); err != nil {
		return nil, err
	}
	if err := h.auditOperatorCall(ctx, in); err != nil {
		return nil, err
	}
	answer, err := addons.Call(ctx, inst.IID, item)
	switch {
	case errors.Is(err, inbox.ErrUnavailable):
		return nil, errAddonUnavailable()
	case errors.Is(err, inbox.ErrTimeout):
		return nil, huma.Error504GatewayTimeout(string(addonauth.CodeAddonTimeout))
	case err != nil:
		return nil, err
	}
	out := &addonPageCallOutput{Body: AddonPageAnswer{OK: answer.OK, Result: answer.Result}}
	if answer.Error != nil {
		out.Body.Error = &AddonPageFailure{Code: answer.Error.Code, Retry: answer.Error.Retry}
	}
	return out, nil
}

// pageCallBody is the body of the item, seen to hold no credential of the panel's. What is looked at
// is what the addon reads: a body with two members of one name, of which each reader of JSON takes
// its own, huma has refused.
func (h *handlers) pageCallBody(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
	if len(params) == 0 {
		params = json.RawMessage("{}")
	}
	// A poll of the addon that carried them deeper would fail each time, with all it brings.
	if nestedPast(params, bodyDepthMax) {
		return nil, fieldErr("body.params", "expected no more than "+strconv.Itoa(bodyDepthMax)+" levels of nesting")
	}
	call := map[string]any{"method": method, "params": params}
	secrets, err := credscan.LoadSecrets(ctx, h.d.Store.Q, call)
	if err != nil {
		return nil, err
	}
	// The body is the addon's own, so it is held to no secret an admin chose: the refusals would
	// answer its guesses (credscan.PanelSecrets.Unguessable).
	if found := credscan.Scan(call, secrets.Unguessable()); found != nil {
		return nil, credentialRefusal(found)
	}
	return json.Marshal(call)
}

// credentialRefusal refuses a body for what credscan found in it, and says where: what is there it
// does not repeat. One credscan could not look through to its end is too large.
func credentialRefusal(found *credscan.Finding) error {
	if found.Kind == credscan.KindTooLarge {
		return huma.NewError(http.StatusRequestEntityTooLarge, string(addonauth.CodeBodyTooLarge))
	}
	code := string(addonauth.CodeAdminCredentialRefused)
	return huma.Error403Forbidden(code, &huma.ErrorDetail{Location: "body." + found.Path, Message: code})
}

// pageCallContext is ctx of the item (inbox.yaml, ui.rpc), all of it the panel's word.
func (h *handlers) pageCallContext(ctx context.Context, in *addonPageCallInput) (json.RawMessage, error) {
	ref, err := h.pageCallerRef(ctx, in.IID)
	if errors.Is(err, v3auth.ErrNotFound) { // removed since it was read above
		return nil, errNoAddonPages()
	}
	if err != nil {
		return nil, err
	}
	type caller struct {
		AdminRef string `json:"admin_ref"`
		Role     string `json:"role"`
		Lang     string `json:"lang"`
	}
	return json.Marshal(struct {
		Page   string `json:"page"`
		Caller caller `json:"caller"`
	}{in.Page, caller{AdminRef: ref, Role: pageRole(ctx), Lang: in.Body.Lang}})
}

// pageCallerRef is the addon's handle of who opened the page: the admin's, or the support access's
// of an operator, so that an addon that knows its admin by the handle does not take an operator of
// his for him.
func (h *handlers) pageCallerRef(ctx context.Context, iid string) (string, error) {
	handles := h.d.AddonPages.Handles
	if g, operator := supportGrantOf(ctx); operator {
		return handles.Operator(ctx, iid, g.ID)
	}
	return handles.Admin(ctx, iid, sessionOf(ctx).AdminID)
}

// auditOperatorCall writes an operator's call into the journal before the addon gets it: who called
// which method of which page, never the params. A call the journal does not take is not made, as an
// operator acts through the addon where no other line would name him.
func (h *handlers) auditOperatorCall(ctx context.Context, in *addonPageCallInput) error {
	actor, operator := supportActor(ctx)
	if !operator {
		return nil
	}
	return audit.Write(ctx, h.d.Store.Q, h.d.Now(), audit.Entry{Action: "addon.page_call", TargetType: "addon", TargetID: in.IID, IP: clientOf(ctx).IP,
		Details: map[string]any{"actor": actor, "page": in.Page, "method": in.Body.Method}})
}

func errAddonUnavailable() error {
	return huma.ErrorWithHeaders(huma.Error503ServiceUnavailable(string(addonauth.CodeAddonUnavailable)), http.Header{"Retry-After": {retryAfter(pageCallAgain)}})
}
