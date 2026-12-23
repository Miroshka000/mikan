package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/item"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/runner"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/uirpc"
)

const (
	// itemPath is where the application takes the items, by their kind. uirpc keeps the pages out
	// of it.
	itemPath = "/mikan/v3/"

	kindPageCall = "ui.rpc"
	kindStop     = "stop"
)

// The headers of an item. Mikan-Item goes back to the relay with the calls made for the item.
const (
	headerItem     = "Mikan-Item"
	headerLane     = "Mikan-Lane"
	headerLease    = "Mikan-Lease"
	headerDeadline = "Mikan-Deadline" // the milliseconds left
)

// incoming gives the items of the inbox to the application.
type incoming struct {
	app   *application
	items *items
	log   *slog.Logger
	// untaken are the kinds the application had nothing for, each told of once.
	untaken sync.Map
}

// handlers take every kind but stop: which of them the application takes, its 404 tells.
func (in *incoming) handlers() map[string]runner.Handler {
	out := map[string]runner.Handler{}
	for kind := range contract.Kinds {
		if kind != kindStop {
			out[kind] = in.take
		}
	}
	return out
}

func (in *incoming) take(ctx context.Context, it *runner.Item) (any, error) {
	if err := in.app.ready(ctx); err != nil { // before the time left is told
		return nil, err
	}
	left := time.Until(it.Deadline)
	if ends, ok := ctx.Deadline(); ok {
		left = time.Until(ends)
	}
	req, err := requestOf(ctx, it, left)
	if err != nil {
		return nil, &runner.Failure{Code: "bad_request", Err: err}
	}
	call := item.From(ctx)
	defer in.items.begin(call)()
	req.Header.Set(headerItem, call.Tag())
	req.Header.Set(headerLane, it.Lane)
	req.Header.Set(headerLease, it.Lease)
	req.Header.Set(headerDeadline, strconv.FormatInt(left.Milliseconds(), 10))
	answer, err := in.app.send(ctx, req)
	if err != nil {
		return nil, err
	}
	if answer.Status == http.StatusNotFound && it.Kind != kindPageCall && !hasCode(answer.Body) {
		if _, told := in.untaken.LoadOrStore(it.Kind, true); !told {
			in.log.Warn("the application has nothing at the path of the kind: its items are passed over", "kind", it.Kind, "path", itemPath+it.Kind)
		}
		return nil, runner.ErrUnhandled
	}
	return resultOf(it, answer)
}

// hasCode: a 404 the application itself gave, for something it did not find, has a code in its body; one
// of its router, for a path nobody serves, has none.
func hasCode(body []byte) bool {
	var refusal struct {
		Code string `json:"code"`
	}
	return json.Unmarshal(body, &refusal) == nil && refusal.Code != ""
}

// envelope is an item as the application gets it: as a poll gives it, less the lease.
type envelope struct {
	ID         any             `json:"id"` // a number in the events lane
	Lane       string          `json:"lane"`
	Kind       string          `json:"kind"`
	DeadlineMS int64           `json:"deadline_ms"`
	Ctx        json.RawMessage `json:"ctx,omitempty"`
	Body       json.RawMessage `json:"body,omitempty"`
}

func requestOf(ctx context.Context, it *runner.Item, left time.Duration) (*http.Request, error) {
	if it.Kind == kindPageCall {
		return uirpc.Request(ctx, it.Ctx, it.Body)
	}
	e := envelope{ID: it.ID, Lane: it.Lane, Kind: it.Kind, DeadlineMS: left.Milliseconds(), Ctx: it.Ctx, Body: it.Body}
	if it.Seq > 0 {
		e.ID = it.Seq
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, itemPath+it.Kind, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

// resultOf is the answer of the application for the panel. Nobody waits for the answer to an
// event: any 2xx is good, whatever its body.
func resultOf(it *runner.Item, answer *transport.Response) (any, error) {
	if taken := answer.Status >= http.StatusOK && answer.Status < http.StatusMultipleChoices; taken {
		if it.Seq > 0 {
			return nil, nil
		}
		if len(answer.Body) > contract.AnswerBodyMax {
			return nil, &runner.Failure{Code: "result_too_large", Err: errors.New("the answer of the application is over the limit of the panel")}
		}
	}
	result, err := uirpc.Answer(answer.Status, answer.Header, answer.Body)
	var refused *runner.Failure
	if errors.As(err, &refused) && refused.Retry && refused.Code == string(addonauth.CodeBudgetExhausted) {
		// The panel's own refusal passed on: the event waits for the budget as it does under the SDK.
		return nil, &api.Error{Op: it.Kind, Code: refused.Code, Status: http.StatusTooManyRequests, RetryAfter: transport.RetryAfter(answer.Header)}
	}
	return result, err
}
