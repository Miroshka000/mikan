package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Item is an item of the inbox.
type Item struct {
	ID string // the same in every delivery
	// Seq is the id of an item of the events lane, its place in the feed; 0 in the other lanes.
	Seq      int64
	Lease    string // of this delivery
	Lane     string
	Kind     string
	Deadline time.Time // when the panel stops waiting for the answer, or the lease of the batch ends
	Ctx      json.RawMessage
	Body     json.RawMessage
}

// Handler takes an item of its kind. The result is the answer's; an event has none. A *Failure
// says what to answer instead, an *Unseen that nobody looked at the item, any other error that it may
// be tried again.
type Handler func(ctx context.Context, it *Item) (result any, err error)

// Failure is an answer {ok: false}. An event refused without Retry is passed over.
type Failure struct {
	Code  string // of the addon's own: a-z, 0-9, _ and .
	Retry bool
	Err   error // for the journal
}

func (f *Failure) Error() string {
	if f.Err == nil {
		return f.Code
	}
	return f.Code + ": " + f.Err.Error()
}

func (f *Failure) Unwrap() error { return f.Err }

// Unseen is an item its handler has not looked at, because of a trouble that is not the item's: an
// event waits until it is over, however long, and no such delivery counts as a try. Any other item is
// answered as after Err.
type Unseen struct {
	Message map[string]string // what the admin reads while the events wait, in ru and en
	Err     error
}

func (u *Unseen) Error() string { return "the handler has not seen the item: " + u.Err.Error() }

func (u *Unseen) Unwrap() error { return u.Err }

// wireItem is an item as a poll gives it.
type wireItem struct {
	ID         json.RawMessage `json:"id"`
	Lease      string          `json:"lease"`
	Lane       string          `json:"lane"`
	Kind       string          `json:"kind"`
	DeadlineMS int64           `json:"deadline_ms"`
	Ctx        json.RawMessage `json:"ctx"`
	Body       json.RawMessage `json:"body"`
}

// deadlineMax bounds deadline_ms, so that it fits a duration.
const deadlineMax = 24 * time.Hour

func (w *wireItem) item(lane string, now time.Time) (*Item, error) {
	it := &Item{Lease: w.Lease, Lane: lane, Kind: w.Kind, Ctx: w.Ctx, Body: w.Body,
		Deadline: now.Add(time.Duration(min(w.DeadlineMS, deadlineMax.Milliseconds())) * time.Millisecond)}
	if lane == laneEvents {
		if json.Unmarshal(w.ID, &it.Seq) != nil || it.Seq <= 0 {
			return nil, errors.New("an item of the events lane has no number for an id")
		}
		it.ID = string(w.ID)
		return it, nil
	}
	if json.Unmarshal(w.ID, &it.ID) != nil || it.ID == "" {
		return nil, fmt.Errorf("an item of the %s lane has no id", lane)
	}
	return it, nil
}

// interaction is the interaction the panel gave the item: in its ctx, or in the body of a notice.
// The body of any other kind comes from whoever called, and is not asked.
func (it *Item) interaction() string {
	from := it.Ctx
	if it.Kind == kindNotice {
		from = it.Body
	}
	var given struct {
		Interaction string `json:"interaction"`
	}
	if json.Unmarshal(from, &given) != nil {
		return ""
	}
	return given.Interaction
}
