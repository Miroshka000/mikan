package relay

import (
	"slices"
	"sync"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/item"
)

// itemsKept is how many items the relay counts the calls of. The application may call for an item
// it has answered already.
const itemsKept = 1024

// items number the calls of the application by the item each is for. An item the relay does not
// know, as after its restart, is numbered anew: its calls get the keys they had, and the panel
// answers them with what it did the first time.
type items struct {
	mu    sync.Mutex
	known map[string]*entry
	order []string // of known, the oldest first
}

type entry struct {
	call *item.Call
	live bool // the application is at it
}

func newItems() *items { return &items{known: map[string]*entry{}} }

// begin is a new delivery of an item, whose calls are numbered from the start; end is called once
// the application has answered it.
func (t *items) begin(call *item.Call) (end func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e := &entry{call: call, live: true}
	t.put(call.Tag(), e)
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		e.live = false
	}
}

// of is the item of a tag the application gives back; ok is false for what is none.
func (t *items) of(tag string) (call *item.Call, live, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if e := t.known[tag]; e != nil {
		return e.call, e.live, true
	}
	if call, ok = item.Tagged(tag); ok {
		t.put(tag, &entry{call: call})
	}
	return call, false, ok
}

// put keeps e and drops the oldest item the application is done with, when there are too many.
func (t *items) put(tag string, e *entry) {
	if t.known[tag] == nil {
		t.order = append(t.order, tag)
	}
	t.known[tag] = e
	if len(t.order) <= itemsKept {
		return
	}
	i := slices.IndexFunc(t.order[:len(t.order)-1], func(old string) bool { return !t.known[old].live })
	if i >= 0 {
		delete(t.known, t.order[i])
		t.order = slices.Delete(t.order, i, i+1)
	}
}
