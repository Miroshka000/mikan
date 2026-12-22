package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"mikan/internal/panel/addons/v3auth"
)

// How long an addon has for an item of the control lane, which takes 10 to 60 seconds (§12.3).
const (
	// adminDeadline is how long an admin waits for the addon to look at the settings: long
	// enough for a request of its own to a partner, 10 seconds by default (§9.3).
	adminDeadline = 30 * time.Second
	// stopDeadline is how long a stop waits for the addon to agree, the least the lane takes.
	stopDeadline = 10 * time.Second
)

// ControlStore is what the control lane keeps in the panel's database (v3store.Runtimes).
type ControlStore interface {
	// ControlDue is what the addons of iids have not been told of yet, for those that have
	// anything to hear.
	ControlDue(ctx context.Context, iids []string) ([]v3auth.ControlDue, error)
	// GrantSeen and SettingsSeen note that the addon knows its grant or its settings of rev.
	GrantSeen(ctx context.Context, iid string, rev int64) error
	SettingsSeen(ctx context.Context, iid string, rev int64) error
	// Migrated notes that the addon moved its data from a version to another, MigrationFailed
	// counts a failure to and gives how many there are; final: they are as many as end the move.
	Migrated(ctx context.Context, iid, from, to string) error
	MigrationFailed(ctx context.Context, iid, from, code string, final bool) (int, error)
	// SaveCheck keeps the outcome of the last check for the admin's card.
	SaveCheck(ctx context.Context, iid string, c v3auth.CheckOutcome) error
}

// Control is the control lane of the inbox as the panel uses it (§12.3, §12.5). An admin waits
// for Configure, Check and Stop; what the panel has to tell an addon by itself, Run sends out of
// the database. Both go through the lane of the dispatcher, so an addon gets one item at a time
// whoever it comes from, and an admin's goes before the panel's own that waits.
type Control struct {
	inbox *Dispatcher
	store ControlStore
	clock Clock
	log   *slog.Logger
	// news holds one signal: Run is to look at the database at once.
	news chan struct{}

	mu sync.Mutex
	// telling are the installations with an item of Run's on its way, until its outcome is
	// stored: the database has it due till then.
	telling map[string]bool
	// tries are the items an addon had and did not take in.
	tries map[tryKey]try
}

// NewControl is the control lane of d with what store keeps of it. Run is the panel's to start.
func NewControl(d *Dispatcher, store ControlStore, clock Clock, log *slog.Logger) *Control {
	return &Control{inbox: d, store: store, clock: clock, log: log, news: make(chan struct{}, 1),
		telling: map[string]bool{}, tries: map[tryKey]try{}}
}

// Proposal is what an admin is about to save (§12.5).
type Proposal struct {
	// ItemID names the item to the addon (NewItemID), which sends it as Mikan-Item to use the
	// secrets the admin entered with the values and has not saved yet; "" is a new one.
	ItemID string
	// Values are the form's by field, SecretsSet the names of the secrets that have a value.
	Values     map[string]any
	SecretsSet []string
}

// Configure offers the values of p to iid's addon before they are saved and waits for its
// verdict up to 30 seconds. Unchecked tells the errors after which the panel saves them all the
// same: the addon takes no work, had them and did not answer, or failed the item.
func (c *Control) Configure(ctx context.Context, iid string, p Proposal) (Verdict, error) {
	body := struct {
		Settings   map[string]any `json:"settings"`
		SecretsSet []string       `json:"secrets_set"`
	}{p.Values, p.SecretsSet}
	if body.Settings == nil {
		body.Settings = map[string]any{}
	}
	if body.SecretsSet == nil {
		body.SecretsSet = []string{}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return Verdict{}, fmt.Errorf("inbox: the values offered to %s: %w", iid, err)
	}
	id := p.ItemID
	if id == "" {
		id = NewItemID()
	}
	return ask(ctx, c.inbox, iid, Request{ID: id, Kind: "configure", Deadline: adminDeadline, Body: raw}, verdictOf)
}

// Unchecked: err ended a Configure in which the addon said nothing of the values, so the panel
// saves them marked unchecked (§12.5). After any other, the end of the admin's request above
// all, it saves nothing.
func Unchecked(err error) bool {
	var failed *AnswerError
	return errors.Is(err, ErrUnavailable) || errors.Is(err, ErrTimeout) || errors.As(err, &failed)
}

// Check asks iid's addon how it does with its settings (the button «Check»), waits for it as
// Configure does and keeps the outcome for the card. An addon that gave none leaves the one
// before.
func (c *Control) Check(ctx context.Context, iid string) (v3auth.CheckOutcome, error) {
	outcome, err := ask(ctx, c.inbox, iid, Request{ID: NewItemID(), Kind: "check", Deadline: adminDeadline}, checkOf)
	if err != nil {
		return v3auth.CheckOutcome{}, err
	}
	outcome.At = c.clock.Now()
	if err := c.store.SaveCheck(ctx, iid, outcome); err != nil {
		return v3auth.CheckOutcome{}, err
	}
	return outcome, nil
}

// StopReason is why the panel asks an addon to stop (inbox.yaml, stop).
type StopReason string

const (
	StopAdmin  StopReason = "admin"
	StopUpdate StopReason = "update"
	StopRemove StopReason = "remove"
)

// Stop asks iid's addon to finish what it has in hand and exit, and waits up to 10 seconds for
// it to agree. It goes before the change that ends the addon's tokens, a stop or a removal: after
// that the addon takes no item. An error is the addon that did not agree, which keeps nobody from
// stopping it.
func (c *Control) Stop(ctx context.Context, iid string, reason StopReason) error {
	body, err := json.Marshal(struct {
		Reason StopReason `json:"reason"`
	}{reason})
	if err != nil {
		return fmt.Errorf("inbox: stop %s: %w", iid, err)
	}
	agreed := func(json.RawMessage) (struct{}, error) { return struct{}{}, nil }
	_, err = ask(ctx, c.inbox, iid, Request{ID: NewItemID(), Kind: "stop", Deadline: stopDeadline, Body: body}, agreed)
	return err
}

// ask puts r, an item an admin waits for, into the control lane of iid and gives the result of
// the answer as read has it. An answer read refuses is refused to the addon too, which may send
// it anew until the deadline; {ok: false} is an *AnswerError.
func ask[T any](ctx context.Context, d *Dispatcher, iid string, r Request, read func(result json.RawMessage) (T, error)) (T, error) {
	var none T
	r.Lane = laneControl
	r.Check = func(a Answer) error {
		if !a.OK {
			return nil
		}
		_, err := read(a.Result)
		return err
	}
	a, err := d.Call(ctx, iid, r)
	switch {
	case err != nil:
		return none, err
	case !a.OK:
		return none, a.Error
	}
	return read(a.Result)
}
