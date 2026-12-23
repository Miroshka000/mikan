package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

const (
	inboxPath = "/api/v1/addon/inbox"
	// pollSlack is how much longer than its wait a poll may take on the way.
	pollSlack = 10 * time.Second
)

var errBadPoll = errors.New("the answer to a poll is not one of the inbox")

// answerBody is the answer to an item (inbox.yaml, answer).
type answerBody struct {
	OK     bool         `json:"ok"`
	Result any          `json:"result,omitempty"`
	Error  *answerError `json:"error,omitempty"`
}

type answerError struct {
	Code  string `json:"code"`
	Retry bool   `json:"retry"`
}

// protocolCall is a POST of the protocol itself, which is harmless to repeat.
func protocolCall(op, path string, body any) (*transport.Call, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return &transport.Call{Op: op, Method: http.MethodPost, Path: path, Body: raw, ContentType: "application/json",
		Rate: transport.RateProtocol, Repeat: true}, nil
}

// poll waits for items of lane, up to most of them. It goes once: the lane itself decides when to
// poll again.
func (r *Runner) poll(ctx context.Context, lane string, most int) ([]*Item, error) {
	wait := r.session.State().PollWait()
	c, err := protocolCall("poll-addon-inbox", inboxPath+"/poll",
		map[string]any{"lanes": []string{lane}, "max": min(most, contract.PollMaxItems), "wait_ms": wait.Milliseconds()})
	if err != nil {
		return nil, err
	}
	c.Attempts, c.Timeout = 1, wait+pollSlack
	resp, err := r.transport.Do(ctx, c)
	if err != nil {
		return nil, err
	}
	var answer struct {
		Items []wireItem `json:"items"`
	}
	if json.Unmarshal(resp.Body, &answer) != nil {
		return nil, errBadPoll
	}
	now := time.Now()
	items := make([]*Item, len(answer.Items))
	for i := range answer.Items {
		if items[i], err = answer.Items[i].item(lane, now); err != nil {
			return nil, err
		}
	}
	return items, nil
}

// answer sends the answer to it until the panel has it or stops waiting for it. The answer the
// panel would not take, too large or with problems over the limits, gives way to a failure:
// whoever waits for the item learns of it at once and not at the deadline.
func (r *Runner) answer(it *Item, result any, failure error) {
	if result == nil {
		result = struct{}{}
	}
	body := answerBody{OK: true, Result: result}
	if failure != nil {
		body = r.refusal(it, failure)
	}
	raw, err := r.encode(it, body)
	switch {
	case err != nil:
		r.log.Error("the handler's result is no JSON", "kind", it.Kind, "item", it.ID)
		raw = failed("bad_result")
	case len(raw) > contract.AnswerBodyMax:
		r.log.Error("the handler's result is over the limit", "kind", it.Kind, "item", it.ID, "bytes", len(raw))
		raw = failed("result_too_large")
	}
	err = r.send(it, raw)
	var p *transport.Problem
	if errors.As(err, &p) && p.Status == http.StatusUnprocessableEntity {
		r.log.Error("the panel does not take the answer", "kind", it.Kind, "item", it.ID, "code", p.Code, "at", places(p))
		err = r.send(it, failed(string(addonauth.CodeProblemsInvalid)))
	}
	if err != nil {
		r.log.Warn("the item is not answered", "kind", it.Kind, "item", it.ID, "reason", err)
	}
}

// encode is body as JSON. A result the author gives writes itself, and may panic as his handler may.
func (r *Runner) encode(it *Item, body answerBody) (raw []byte, err error) {
	defer func() {
		if p := recover(); p != nil {
			r.panicked(it, p)
			raw, err = nil, errPanic
		}
	}()
	return json.Marshal(body)
}

// failed is the answer of a failure that comes back the same however often the item is tried.
func failed(code string) json.RawMessage {
	return json.RawMessage(`{"ok":false,"error":{"code":"` + code + `","retry":false}}`)
}

// places are the fields a refusal points at.
func places(p *transport.Problem) []string {
	var at []string
	for _, d := range p.Errors {
		at = append(at, d.Location)
	}
	return at
}

// send puts one answer to the lease of it. A lease unknown on a repeat was answered by the attempt
// whose own answer got lost.
func (r *Runner) send(it *Item, raw json.RawMessage) error {
	ctx, cancel := context.WithDeadline(r.work, it.Deadline)
	defer cancel()
	c, err := protocolCall("answer-addon-inbox", inboxPath+"/"+url.PathEscape(it.Lease), raw)
	if err != nil {
		return err
	}
	c.Attempts = transport.UntilDeadline
	_, err = r.transport.Do(ctx, c)
	var p *transport.Problem
	if errors.As(err, &p) && p.Code == string(addonauth.CodeLeaseUnknown) && p.Attempt > 1 {
		return nil
	}
	return err
}

// ack counts the events up to upTo as handled.
func (r *Runner) ack(ctx context.Context, upTo int64) error {
	c, err := protocolCall("ack-addon-inbox", inboxPath+"/ack", map[string]any{"lane": laneEvents, "upto": upTo})
	if err != nil {
		return err
	}
	_, err = r.transport.Do(ctx, c)
	return err
}

// extend asks for a lease to live for d from now and gives how long it does.
func (r *Runner) extend(ctx context.Context, lease string, d time.Duration) (time.Duration, error) {
	c, err := protocolCall("extend-addon-inbox", inboxPath+"/"+url.PathEscape(lease)+"/extend", map[string]any{"ms": d.Milliseconds()})
	if err != nil {
		return 0, err
	}
	resp, err := r.transport.Do(ctx, c)
	if err != nil {
		return 0, err
	}
	var left struct {
		DeadlineMS int64 `json:"deadline_ms"`
	}
	if json.Unmarshal(resp.Body, &left) != nil {
		return 0, errors.New("the answer to an extension has no " + strconv.Quote("deadline_ms"))
	}
	return time.Duration(min(left.DeadlineMS, deadlineMax.Milliseconds())) * time.Millisecond, nil
}
