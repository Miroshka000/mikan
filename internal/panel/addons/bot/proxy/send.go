package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/tgapi"
)

// maxTurn is how long a call waits for its turn in the outbox, a pause Telegram asked for included.
// Past it the addon gets a 429, as from Telegram itself.
const maxTurn = 30 * time.Second

// maxQueued are the calls of a level that may be in the outbox at once, each with its body: the ideas of
// the addon's own take no place from the answers.
const maxQueued = 64

// Level is where a call stands among all the bot sends (tgapi.Outbox.Do).
type Level string

const (
	LevelReply  Level = "reply"  // the subscriber waits in the chat
	LevelNotice Level = "notice" // a notice of his subscription
	LevelBulk   Level = "bulk"   // the addon's own idea
)

// Usage holds the calls of the bot's holder to its limits and counts them: *Meter. The refusals are a
// *Refusal.
type Usage interface {
	// Count counts a call that keeps the rules of its method, before the database is asked about it:
	// against the calls an update or a notice gave, or else against the rate.
	Count(p v3auth.Principal, t Target) (Pass, error)
	// Spend takes what the messages of a call that is about to go cost of messages_per_day. giveBack
	// returns it when nothing was sent; nil: nothing was taken.
	Spend(ctx context.Context, p v3auth.Principal, t Target, pass Pass) (giveBack func(ctx context.Context) error, err error)
	// Done is told of every call once it is over: status is that of its answer, and code the panel's
	// reason when the panel refused it.
	Done(iid string, t Target, status int, code addonauth.Code)
}

// Pass is a call Usage let in.
type Pass struct {
	Level Level
	// Given: an update or a notice gave the call, so its messages are not the addon's own idea.
	Given bool
}

// errNoAnswer: a call went to Telegram and no answer came, so whether it was done is not known.
var errNoAnswer = errors.New("proxy: no answer from Telegram")

// reply is what Telegram answered.
type reply struct {
	status int
	body   []byte
}

// send gives a call that passed every check to Telegram, and its answer to the addon. A call goes once:
// one without an answer may have been done, and the addon is told so rather than have it done twice.
// face is what the call changes of the bot's face, nil for nothing.
func (h *Handler) send(ctx context.Context, p v3auth.Principal, pass Pass, way rules.Call, face *faceChange, out *Outgoing) (answer, error) {
	client, outbox := h.d.Telegram.Client(), h.d.Telegram.Outbox()
	if client == nil || outbox == nil {
		return answer{}, botOff()
	}
	var (
		giveBack func(context.Context) error
		pictures []int64
		got      reply
	)
	err := h.working(ctx, p.IID, func() (err error) {
		if giveBack, err = h.d.Usage.Spend(ctx, p, out.Target, pass); err != nil {
			return err
		}
		pictures, err = h.sending(ctx, out)
		return err
	})
	if err != nil && giveBack == nil && len(pictures) == 0 {
		return answer{}, err // there is nothing to take back
	}
	switch {
	case err != nil:
	case way == rules.CallQueued:
		got, err = h.queued(ctx, outbox, pass.Level, out)
	case face != nil:
		got, err = h.refaced(ctx, client, p.IID, face, out)
	default:
		got, err = h.direct(ctx, client, p.IID, out)
	}
	var limited *tgapi.APIError
	if errors.As(err, &limited) {
		err = tooMany(limited.RetryAfter)
	}
	noting, noted := h.noting(ctx, p.IID)
	defer noted()
	if notDone(got, err) {
		h.notSent(noting, pictures)
	}
	if giveBack != nil && (err != nil && !errors.Is(err, errNoAnswer) || got.status >= http.StatusBadRequest) {
		if err := giveBack(noting); err != nil {
			h.d.Log.Warn("addons v3: what a call to the bot did not send is not given back", "addon", p.IID, "err", err)
		}
	}
	if errors.Is(err, errNoAnswer) {
		if ctx.Err() == nil { // one the addon left ends so too
			h.d.Log.Warn("telegram: a call of the bot's holder", "method", out.Method, "err", err)
		}
		return answer{}, noAnswer()
	}
	if err != nil {
		return answer{}, err
	}
	return h.answered(noting, p.IID, out, pictures, got)
}

// sending notes the pictures the panel drew for a call that is about to go (echo.Media.Sending): a note
// for each of out.QR. Without them the call does not go, as its answer may be lost with them sent.
func (h *Handler) sending(ctx context.Context, out *Outgoing) ([]int64, error) {
	notes := make([]int64, 0, len(out.QR))
	for _, picture := range out.QR {
		note, err := h.d.Media.Sending(ctx, out.Chat, picture.User)
		if err != nil {
			return notes, err
		}
		notes = append(notes, note)
	}
	return notes, nil
}

// notSent takes the notes of the pictures back: Telegram refused their call, or it never began.
func (h *Handler) notSent(ctx context.Context, notes []int64) {
	for _, note := range notes {
		if err := h.d.Media.NotSent(ctx, note); err != nil {
			h.d.Log.Warn("addons v3: a picture that did not go is still noted as sent", "err", err)
		}
	}
}

// notDone: the call did not go, or Telegram refused it.
func notDone(got reply, err error) bool {
	return err != nil && !errors.Is(err, errNoAnswer) || isRefusal(got.status)
}

// isRefusal: Telegram did not do the call. After an error of its own, a 5xx, that is not known.
func isRefusal(status int) bool {
	return status >= http.StatusBadRequest && status < http.StatusInternalServerError
}

// forward makes the call. The error is a *tgapi.APIError for a 429, and errNoAnswer for no answer.
func forward(ctx context.Context, client *tgapi.Client, out *Outgoing) (reply, error) {
	status, body, err := client.ForwardFrom(ctx, out.Method, out.ContentType, out.Body.Reader, out.Body.Size())
	var limited *tgapi.APIError
	if err != nil && !errors.As(err, &limited) {
		err = fmt.Errorf("%w: %w", errNoAnswer, err)
	}
	return reply{status: status, body: body}, err
}

// direct makes the call at once, as one of maxDirects.
func (h *Handler) direct(ctx context.Context, client *tgapi.Client, iid string, out *Outgoing) (reply, error) {
	release, err := h.directs.within(ctx, iid, worksLimit)
	if err != nil {
		return reply{}, err
	}
	defer release()
	return forward(ctx, client, out)
}

// queued makes the call in the turn of its chat. Until it begins, the end of ctx and a wait past h.turn
// take it out of the queue; from then on what comes of it is waited for.
func (h *Handler) queued(ctx context.Context, outbox *tgapi.Outbox, level Level, out *Outgoing) (reply, error) {
	cost := float64(max(1, out.Makes))
	if wait := outbox.Turn(out.Chat, string(level)); wait > h.turn {
		return reply{}, tooMany(wait) // its turn would not come in time
	}
	if !h.queue.enter(level) {
		return reply{}, tooMany(time.Second)
	}
	defer h.queue.leave(level)
	type outcome struct {
		reply reply
		err   error
	}
	var (
		t        = &turn{}
		over     = make(chan outcome, 1)
		deadline = time.Now().Add(h.turn)
	)
	drop := outbox.Do(out.Chat, string(level), cost, func(run context.Context, client *tgapi.Client) error {
		if ctx.Err() != nil || !t.begin() {
			return context.Canceled // the outbox drops it without a word
		}
		got, err := forward(run, client, out)
		var limited *tgapi.APIError
		if !errors.As(err, &limited) {
			over <- outcome{got, err}
			return nil // the outbox would make a call that failed once more
		}
		// The outbox keeps to the pause, and has the call come again after it.
		if !time.Now().Add(limited.RetryAfter).Before(deadline) || !t.again() {
			t.leave()
			over <- outcome{err: err}
		}
		return err
	}, func(error) {})
	defer drop() // nobody waits for it past here
	wait := time.NewTimer(h.turn)
	defer wait.Stop()
	var gone error
	select {
	case o := <-over:
		return o.reply, o.err
	case <-ctx.Done():
		gone = context.Cause(ctx)
	case <-wait.C:
		gone = tooMany(outbox.Turn(out.Chat, string(level)))
	case <-outbox.Stopped():
		gone = botOff()
	}
	if t.leave() {
		return reply{}, gone
	}
	o := <-over
	return o.reply, o.err
}

// queue counts the calls in the outbox, by their level.
type queue struct {
	mu sync.Mutex
	of map[Level]int
}

func newQueue() *queue { return &queue{of: map[Level]int{}} }

// enter: there is a place for one more.
func (q *queue) enter(level Level) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.of[level] >= maxQueued {
		return false
	}
	q.of[level]++
	return true
}

func (q *queue) leave(level Level) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.of[level]--
}

// turn is a call in the outbox, which the one who waits for it may leave until it begins.
type turn struct {
	mu          sync.Mutex
	going, left bool
}

// begin: the call goes to Telegram now; false: nobody waits for it any more.
func (t *turn) begin() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.going = !t.left
	return t.going
}

// again: the call that began was refused for a while and waits for another turn; false: it is not
// waited for.
func (t *turn) again() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.left {
		return false
	}
	t.going = false
	return true
}

// leave takes the call out of the queue; false: it is on its way already, and its outcome will come.
func (t *turn) leave() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.left = true
	return !t.going
}
