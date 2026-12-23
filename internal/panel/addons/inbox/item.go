package inbox

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
)

// ItemID is the id of an item: the feed's number in a lane of integer ids (events), a string
// in the others (inbox.yaml, item.id). It stays the same when an item comes again, so the
// addon dedupes by it.
type ItemID struct {
	text    string
	number  int64
	integer bool
}

// TextID is the id of an item of a lane of string ids: the call's, the update's or the run's.
func TextID(s string) ItemID { return ItemID{text: s} }

// FeedID is the id of an item of a lane of integer ids: the event's number in the feed, which
// ack takes.
func FeedID(n int64) ItemID { return ItemID{number: n, integer: true} }

func (id ItemID) String() string {
	if id.integer {
		return strconv.FormatInt(id.number, 10)
	}
	return id.text
}

// MarshalJSON writes a feed's id as a number and any other as a string.
func (id ItemID) MarshalJSON() ([]byte, error) {
	if id.integer {
		return strconv.AppendInt(nil, id.number, 10), nil
	}
	return json.Marshal(id.text)
}

// Schema is what MarshalJSON writes, for the description of the addon API that SDKs build
// their types from: huma would make an object of a struct with no exported field.
func (ItemID) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{OneOf: []*huma.Schema{{Type: huma.TypeInteger, Format: "int64"}, {Type: huma.TypeString}}}
}

// Item is one item of a poll's answer (inbox.yaml, item).
type Item struct {
	ID    ItemID `json:"id"`
	Lease string `json:"lease"`
	Lane  string `json:"lane"`
	Kind  string `json:"kind"`
	// DeadlineMS is what is left to answer in; in the events lane, until the batch's lease ends.
	DeadlineMS int64           `json:"deadline_ms"`
	Ctx        json.RawMessage `json:"ctx,omitempty"`
	Body       json.RawMessage `json:"body"`
}

// Request is an item a caller puts into a lane in memory and waits on (Call).
type Request struct {
	// ID names the item to the addon: the call's, the update's or the payment's. It must be
	// unique, as relay builds idempotency keys from it (§12.6).
	ID   string
	Lane string // control, interactive or payments
	Kind string // a kind of the lane in inbox.yaml
	// Deadline is how long the caller waits from Call on, within the kind's bounds or else the
	// lane's; zero takes the kind's default where inbox.yaml gives one.
	Deadline time.Duration
	// Ctx is what the panel says of the call, never what its caller asks for (§8.6); optional.
	Ctx  json.RawMessage
	Body json.RawMessage
	// Check refuses an answer the caller cannot take, such as problems over the limits of
	// inbox.yaml, with the refusal the addon gets: the lease lives on until the deadline, so a
	// fixed answer may follow. Nil takes any answer.
	Check func(Answer) error
	// Delivered is told once that a poll hands the item out, whatever comes of it; optional. It runs
	// under the inbox's lock, so it neither waits nor calls the inbox.
	Delivered func()
	// Yields: the item gives its place in a full queue to one that does not, and its caller gets
	// ErrUnavailable and puts it in again later. What the panel tells an addon by itself yields
	// to what an admin waits for.
	Yields bool
}

// prepared is r as its lane takes it: the deadline within its bounds, no body as {}.
func (r Request) prepared() (Request, error) {
	if !inMemory(r.Lane) {
		return r, fmt.Errorf("inbox: the %q lane takes no calls", r.Lane)
	}
	if k, ok := spec.InboxKinds[r.Kind]; !ok || k.Lane != r.Lane {
		return r, fmt.Errorf("inbox: %q is no kind of the %s lane", r.Kind, r.Lane)
	}
	if r.ID == "" {
		return r, errors.New("inbox: an item needs an id")
	}
	if len(r.Body) == 0 {
		r.Body = json.RawMessage("{}")
	}
	if !json.Valid(r.Body) || (len(r.Ctx) > 0 && !json.Valid(r.Ctx)) {
		return r, fmt.Errorf("inbox: the body and ctx of %s must be JSON", r.ID)
	}
	deadline, err := boundedDeadline(r.Lane, r.Kind, r.Deadline)
	if err != nil {
		return r, err
	}
	r.Deadline = deadline
	return r, nil
}

// Answer is the addon's answer to an item, the body of POST /api/v1/addon/inbox/{lease}.
// Decoding it skips unknown fields, as an SDK of a later minor may send more (§14.2): the
// tags tell huma so, at both levels, as it refuses an unknown property by default.
type Answer struct {
	_      struct{}        `additionalProperties:"true"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *AnswerError    `json:"error,omitempty"`
}

// AnswerError is the addon's failure of an item, {ok: false, error} in its answer, and the error
// of a call that wants more of the addon than an answer (Control).
type AnswerError struct {
	_ struct{} `additionalProperties:"true"`
	// Code is the addon's own, under the rules of inbox.yaml problems.code: the admin sees it.
	// huma does not require it, so a failure without it gets checked's refusal, which points
	// the addon at /error/code, rather than huma's of a missing property.
	Code string `json:"code" required:"false"`
	// Retry: the item may be tried again later; an SDK may leave false out.
	Retry bool `json:"retry,omitempty"`
}

func (e *AnswerError) Error() string { return "inbox: the addon failed the item: " + e.Code }

// answerCode is what a code the addon shows the admin looks like.
var answerCode = regexp.MustCompile(spec.InboxCodePattern)

// errorCodePointer is where a failure keeps its code, for a refusal of the code.
const errorCodePointer = "/error/code"

// itemIDPrefix and itemIDBytes make the id of an item that names nothing else.
const (
	itemIDPrefix = "item_"
	itemIDBytes  = 16
)

// NewItemID is an id for an item of a call of its own, such as an admin's configure: no other
// item ever has it, so neither has an idempotency key relay builds from it (§12.6).
func NewItemID() string {
	b := make([]byte, itemIDBytes)
	// crypto/rand.Read does not return an error since Go 1.24: it crashes the program instead.
	_, _ = rand.Read(b)
	return itemIDPrefix + hex.EncodeToString(b)
}

// checked is a without the half its ok does not take, or the refusal of a failure without a
// code the admin may see: 422 problems_invalid at /error/code.
func (a Answer) checked() (Answer, error) {
	if a.OK {
		a.Error = nil
		return a, nil
	}
	a.Result = nil
	if a.Error == nil || !answerCode.MatchString(a.Error.Code) {
		return Answer{}, refuse(addonauth.CodeProblemsInvalid, errorCodePointer)
	}
	return a, nil
}
