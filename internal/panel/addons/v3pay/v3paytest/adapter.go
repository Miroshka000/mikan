// Package v3paytest is a payment adapter of protocol v3 for the tests of what asks one: it runs in the
// test's process, polls the panel's own inbox and answers as the test has it.
package v3paytest

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
)

const (
	lane = "payments"
	// liveWithin is how long an adapter has to begin its first poll.
	liveWithin = 10 * time.Second
	pollItems  = 16
	pollWait   = 25 * time.Second
)

// grantees read the token of a poll as the iid of the adapter that made it.
type grantees struct{}

func (grantees) Grantee(_ context.Context, c inbox.Credential) (inbox.Grantee, error) {
	return granteeOf(c.Token), nil
}

func granteeOf(iid string) inbox.Grantee {
	return inbox.Grantee{Principal: v3auth.Principal{IID: iid, PaymentProvider: true}, Lanes: []string{lane}}
}

// NewInbox is an inbox the adapters of Run poll.
func NewInbox() *inbox.Dispatcher { return inbox.New(inbox.SystemClock{}, grantees{}, nil) }

// Answer is what an adapter says to an item of kind with body; false: it says nothing.
type Answer func(kind string, body json.RawMessage) (inbox.Answer, bool)

// OK is an answer with result, which is made JSON of; a json.RawMessage goes as it is.
func OK(result any) inbox.Answer {
	raw, err := json.Marshal(result)
	if err != nil {
		panic("v3paytest: " + err.Error())
	}
	return inbox.Answer{OK: true, Result: raw}
}

// Fail is an answer that fails the item.
func Fail(code string, retry bool) inbox.Answer {
	return inbox.Answer{Error: &inbox.AnswerError{Code: code, Retry: retry}}
}

// Adapter is one that runs.
type Adapter struct {
	iid    string
	inbox  *inbox.Dispatcher
	answer Answer
	stop   context.CancelFunc
	done   sync.WaitGroup

	mu    sync.Mutex
	items []inbox.Item
}

// Run has the adapter iid poll d, an inbox of NewInbox, until the test ends or it is stopped. It gives
// the adapter once its first poll serves the lane.
func Run(t testing.TB, d *inbox.Dispatcher, iid string, answer Answer) *Adapter {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	a := &Adapter{iid: iid, inbox: d, answer: answer, stop: stop}
	a.done.Go(func() { a.poll(ctx) })
	t.Cleanup(a.Stop)
	for end := time.Now().Add(liveWithin); !d.Live(iid, lane); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the adapter %s did not poll", iid)
		}
	}
	return a
}

// Stop ends the polls; the lane is not live from then on.
func (a *Adapter) Stop() {
	a.stop()
	a.done.Wait()
	a.inbox.Revoke(a.iid)
}

// Items are those it got, in the order they came.
func (a *Adapter) Items() []inbox.Item {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.items)
}

func (a *Adapter) poll(ctx context.Context) {
	for ctx.Err() == nil {
		items, err := a.inbox.Poll(ctx, inbox.PollRequest{Grantee: granteeOf(a.iid), ReadAt: a.inbox.Now(),
			Credential: inbox.Credential{Token: a.iid}, Lanes: []string{lane}, Max: pollItems, Wait: pollWait})
		if err != nil {
			return
		}
		a.mu.Lock()
		a.items = append(a.items, items...)
		a.mu.Unlock()
		for _, item := range items {
			// Each by itself, as the SDK does: one that waits holds up no other.
			a.done.Go(func() {
				if answer, says := a.answer(item.Kind, item.Body); says {
					_ = a.inbox.Answer(a.iid, item.Lease, answer) // its caller may have gone
				}
			})
		}
	}
}
