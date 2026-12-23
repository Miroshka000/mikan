package proxy

import (
	"context"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/bot/links"
	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/bot/values"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
	"mikan/internal/tgapi"
)

// Prefix begins the paths of the proxy: /bot<n>:mbt_…/<method>.
const Prefix = "/bot"

const (
	// uploadTime is how long an addon may take to send the files of a call, the wait for a slot
	// included.
	uploadTime = 2 * time.Minute
	// answerTime is how long it may take to read an answer. The whole call has no bound of the
	// server's: a file goes to Telegram for minutes.
	answerTime = 30 * time.Second
)

const (
	methodUpdates = "getUpdates"
	methodGetChat = "getChat"
)

// Callers tells whose bot token a request came with: api.AddonGate.
type Callers interface {
	// BotCaller refuses with a *v3auth.Problem; wait is how long a rate_limited holds.
	BotCaller(ctx context.Context, remote, token string, now time.Time) (p v3auth.Principal, wait time.Duration, err error)
}

// Telegram is the running bot, nil while it is off: tgate.Gateway.
type Telegram interface {
	Client() *tgapi.Client
	Outbox() *tgapi.Outbox
}

// Deps are what a Handler asks. All are required but Grants.
type Deps struct {
	Callers  Callers
	Holder   *holder.Holder
	Telegram Telegram
	Contacts Contacts
	Parser   *Parser
	// Links is the policy of a message of p to chat (links.Policies.For).
	Links  func(ctx context.Context, p v3auth.Principal, chat links.Chat) (Policy, error)
	Values *values.Resolver
	// Media and Redactor clean Telegram's answers, by the ledger of Holder.
	Media    *echo.Media
	Redactor *echo.Redactor
	// Grants is nil while the panel grants no chats: every group and channel is closed then.
	Grants ChatGrants
	Usage  Usage
	Log    *slog.Logger
	Now    func() time.Time
}

// Handler is the Bot API of the installation that holds the bot (§8.2). It is the one place a call
// goes to Telegram from (send), and the one a refusal is written in (ServeHTTP).
type Handler struct {
	d      Deps
	blocks Blocks
	// turn is how long a call waits for its turn in the outbox (maxTurn; a test has less).
	turn time.Duration
	// core are the commands of the panel's own (merged).
	core      []any
	files     *paths
	downloads *slots
	// works are the calls that work with the database (working).
	works *slots
	// directs are the calls that went to Telegram past the outbox (direct).
	directs *slots
	// queue are the calls in the outbox.
	queue *queue
}

// New makes a Handler.
func New(d Deps) *Handler {
	return &Handler{d: d, blocks: Blocks{Contacts: d.Contacts, Grants: d.Grants}, turn: maxTurn, core: coreCommands, files: newPaths(),
		downloads: newSlots(maxUploads, maxUploadsEach), works: newSlots(maxWorks, maxWorks),
		directs: newSlots(maxDirects, maxDirects), queue: newQueue()}
}

// answer is Telegram's answer, or the panel's own to a call it answers itself, as the addon gets it.
type answer struct {
	status int
	body   []byte
}

// ServeHTTP implements http.Handler. The path holds the token: nothing of it is told or logged. What the
// call asks of the database, the look at its token too, goes by the connections of the addons.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.serveHTTP(w, r.WithContext(store.ForAddon(r.Context())))
}

func (h *Handler) serveHTTP(w http.ResponseWriter, r *http.Request) {
	conn := http.NewResponseController(w)
	_ = conn.SetWriteDeadline(time.Time{}) // a recorder of a test has no deadlines
	if rest, ok := strings.CutPrefix(r.URL.Path, FilePrefix); ok {
		h.serveFile(conn, w, r, rest)
		return
	}
	token, method, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, Prefix), "/")
	if !ok || !strings.HasPrefix(r.URL.Path, Prefix) || method == "" || strings.Contains(method, "/") {
		notFound().Write(w)
		return
	}
	p, wait, err := h.d.Callers.BotCaller(r.Context(), r.RemoteAddr, token, h.d.Now())
	if err != nil {
		h.refuseCaller(r.Context(), conn, w, p.IID, method, wait, err)
		return
	}
	ctx, done := h.d.Holder.Track(r.Context(), p.IID)
	defer done()
	target := Target{Method: method}
	a, err := h.serve(ctx, conn, r, p, &target)
	refused := h.refusal(ctx, method, 0, err)
	h.count(p.IID, target, a.status, refused, err)
	if ctx.Err() != nil {
		// The addon left, or its grant ended while the call was under way: whatever the call came to is
		// not told.
		refused = h.refusal(ctx, method, 0, context.Cause(ctx))
	}
	h.answer(ctx, conn, w, a, refused)
}

// refuseCaller answers a call BotCaller has refused with err. It counts among the refusals of iid, whose the
// address of the call is; "": the panel does not know whose.
func (h *Handler) refuseCaller(ctx context.Context, conn *http.ResponseController, w http.ResponseWriter, iid, method string, wait time.Duration, err error) {
	refused := h.refusal(ctx, method, wait, err)
	if iid != "" {
		h.count(iid, Target{Method: method}, 0, refused, err)
	}
	h.answer(ctx, conn, w, answer{}, refused)
}

// answer writes a, or the refusal when there is one.
func (h *Handler) answer(ctx context.Context, conn *http.ResponseController, w http.ResponseWriter, a answer, refused *Refusal) {
	_ = conn.SetWriteDeadline(time.Now().Add(answerTime))
	_ = conn.SetReadDeadline(time.Now().Add(answerTime)) // the server reads on to the end of the body
	if refused != nil {
		refused.Write(w)
		return
	}
	w.Header().Set("Content-Type", contentJSON)
	w.WriteHeader(a.status)
	if _, err := w.Write(a.body); err != nil && ctx.Err() == nil {
		h.d.Log.Debug("addons v3: an answer to the bot's holder is not written", "err", err)
	}
}

// serve does the call r of p, and puts what it is about into target once that is known.
func (h *Handler) serve(ctx context.Context, conn *http.ResponseController, r *http.Request, p v3auth.Principal, target *Target) (answer, error) {
	// After Track: a suspension from now on ends ctx, and one before is seen here. getUpdates looks by
	// itself.
	if target.Method != methodUpdates {
		if err := h.admit(ctx, p); err != nil {
			return answer{}, err
		}
	}
	call, err := h.read(ctx, conn, r, p.IID, target.Method)
	if err != nil {
		return answer{}, h.misread(p, *target, err)
	}
	defer func() {
		if err := call.Close(); err != nil {
			h.d.Log.Warn("addons v3: the files of a call to the bot are left on the disk", "method", call.Method, "err", err)
		}
	}()
	*target = call.Target
	pass, err := h.d.Usage.Count(p, call.Target)
	if err != nil {
		return answer{}, err
	}
	if call.method.Call == rules.CallLocal {
		return h.local(ctx, p, call)
	}
	face := faceOf(call)
	var out *Outgoing
	if err := h.workingApart(ctx, p.IID, func(at *place) (err error) {
		if err := h.allowed(ctx, p, call); err != nil {
			return err
		}
		h.withCore(call)
		out, err = call.Check(ctx, Checks{Values: at.apartFrom(h.d.Values), Links: func(ctx context.Context, chat links.Chat) (Policy, error) {
			return h.d.Links(ctx, p, chat)
		}})
		return err
	}); err != nil {
		return answer{}, err
	}
	a, err := h.send(ctx, p, pass, call.method.Call, face, out)
	if err == nil && a.status == http.StatusOK {
		h.remember(p.IID, call.Method, a)
	}
	return a, err
}

// remember keeps of a call that did what it asked what the panel needs later: the path of a file, and that
// the holder read of a subscriber.
func (h *Handler) remember(iid, method string, a answer) {
	switch method {
	case methodGetFile:
		h.files.keep(iid, pathOf(a.body), h.d.Now())
	case methodGetChat:
		h.d.Holder.CountRead(iid, 1)
	}
}

// misread is the answer to a call that was not read for err. One that breaks the rules of the Bot API
// counts in the rate as any other does: reading it is what costs the panel most.
func (h *Handler) misread(p v3auth.Principal, target Target, err error) error {
	var refused *Refusal
	if !errors.As(err, &refused) || refused.Status == http.StatusTooManyRequests {
		return err
	}
	if _, limited := h.d.Usage.Count(p, target); limited != nil {
		return limited
	}
	return err
}

// admit is Holder.Admit as work with the database.
func (h *Handler) admit(ctx context.Context, p v3auth.Principal) error {
	return h.working(ctx, p.IID, func() error { return h.d.Holder.Admit(ctx, p) })
}

// working has do work with the database for iid, as one of maxWorks.
func (h *Handler) working(ctx context.Context, iid string, do func() error) error {
	return h.workingApart(ctx, iid, func(*place) error { return do() })
}

// workingApart is working for work that waits for the network in between, away from its place.
func (h *Handler) workingApart(ctx context.Context, iid string, do func(at *place) error) error {
	at := &place{take: func() (func(), error) { return h.works.within(ctx, iid, worksLimit) }}
	if err := at.enter(); err != nil {
		return err
	}
	defer at.leave()
	return do(at)
}

// noting is the context to note in what came of a call, whether or not the addon is still there. It is
// work with the database too, and is not refused: past its time each statement fails by itself.
func (h *Handler) noting(ctx context.Context, iid string) (noting context.Context, done func()) {
	noting, cancel := context.WithTimeout(context.WithoutCancel(ctx), noteTime)
	release, err := h.works.take(noting, iid)
	if err != nil {
		release = func() {}
	}
	return noting, func() { release(); cancel() }
}

// read parses the call. The body is read for as long as its kind takes, and no longer than ctx lasts.
func (h *Handler) read(ctx context.Context, conn *http.ResponseController, r *http.Request, iid, method string) (*Call, error) {
	if contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); contentType == contentMultipart {
		_ = conn.SetReadDeadline(time.Now().Add(uploadTime))
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetReadDeadline(time.Now()) })
	call, err := h.d.Parser.Parse(iid, method, r.WithContext(ctx))
	if stop() && err == nil {
		// The deadline of the body would end the request while it waits for an update or its turn.
		_ = conn.SetReadDeadline(time.Time{})
	}
	return call, err
}

// local answers the calls that do not go to Telegram.
func (h *Handler) local(ctx context.Context, p v3auth.Principal, call *Call) (answer, error) {
	var result any = true
	switch call.Method {
	case methodUpdates:
		q := pollOf(call.Params)
		call.Forget() // it waits for minutes
		updates, err := h.d.Holder.Poll(ctx, p, q)
		if err != nil {
			return answer{}, err
		}
		result = updates
	case "deleteWebhook":
		// Frameworks drop a webhook before they poll: there is none, and the buffer is the holder's.
		if drop, _ := call.Params["drop_pending_updates"].(bool); drop {
			if err := h.working(ctx, p.IID, func() error { return h.d.Holder.Drop(ctx, p) }); err != nil {
				return answer{}, err
			}
		}
	default:
		return answer{}, errors.New("proxy: " + call.Method + " has no answer of the panel's")
	}
	body, err := written(map[string]any{"ok": true, "result": result})
	return answer{status: http.StatusOK, body: body}, err
}

// maxTimeout bounds the timeout of getUpdates before it becomes a duration; Poll has the bound of its
// own.
const maxTimeout = 3600

// pollOf reads the parameters of getUpdates, which its rules have checked.
func pollOf(params map[string]any) holder.PollQuery {
	integer := func(name string) int64 { n, _ := params[name].(int64); return n }
	q := holder.PollQuery{
		Offset: integer("offset"), Limit: int(integer("limit")),
		Timeout: time.Duration(min(max(integer("timeout"), 0), maxTimeout)) * time.Second,
	}
	kinds, _ := params["allowed_updates"].([]any)
	for _, k := range kinds {
		if kind, ok := k.(string); ok {
			q.AllowedUpdates = append(q.AllowedUpdates, kind)
		}
	}
	return q
}

// refusal is the answer to err, nil for none. A failure of the panel's own is told to the log.
func (h *Handler) refusal(ctx context.Context, method string, wait time.Duration, err error) *Refusal {
	var (
		refused *Refusal
		problem *v3auth.Problem
	)
	switch {
	case err == nil:
		return nil
	case errors.As(err, &refused):
		return refused
	case errors.As(err, &problem):
		return refusalOf(problem, wait)
	case errors.Is(err, holder.ErrConflict):
		return conflict()
	case errors.Is(err, holder.ErrStopping):
		return botOff()
	case ctx.Err() == nil:
		// An error of a value's may quote it.
		h.d.Log.Error("addons v3: a call of the bot's holder failed", "method", shown(method), "err", h.d.Redactor.Description(err.Error()))
	}
	return &Refusal{Status: http.StatusInternalServerError, Hint: "Internal Server Error"}
}
