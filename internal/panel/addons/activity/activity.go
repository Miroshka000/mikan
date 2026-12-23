package activity

import (
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/store/db"
)

// kind is what a count is of (addon_activity.kind).
type kind string

const (
	kindRead    kind = "read"
	kindRefused kind = "refused"
)

// other is the one name of an operation the contract does not know.
const other = "other"

// Recorder counts what the installations read and were refused. A nil one counts nothing.
type Recorder struct {
	q   *db.Queries
	log *slog.Logger
	now func() time.Time

	mu     sync.Mutex
	counts map[row]tally
}

// row is a key of addon_activity.
type row struct {
	iid          string
	hour         int64
	kind         kind
	what, detail string
}

type tally struct{ calls, objects int64 }

// NewRecorder counts into q.
func NewRecorder(q *db.Queries, log *slog.Logger, now func() time.Time) *Recorder {
	return &Recorder{q: q, log: log, now: now, counts: map[row]tally{}}
}

// Read counts an answer or a batch to iid with the personal data of objects objects, which selector of
// its permission scope opened, "" for a scope without selectors. One without any is no read.
func (r *Recorder) Read(iid, scope string, selector addonauth.Selector, objects int) {
	if objects <= 0 {
		return
	}
	r.add(iid, kindRead, scope, string(selector), objects)
}

// Refused counts a call of operation by iid that was answered status with code. A code errors.yaml does
// not have goes as its status; a failure of the panel's own is no refusal.
func (r *Recorder) Refused(iid, operation string, status int, code string) {
	if _, known := spec.Errors[code]; !known {
		if status < http.StatusBadRequest || status >= http.StatusInternalServerError {
			return
		}
		code = strconv.Itoa(status)
	}
	if _, known := addonauth.MarkOf(operation); !known {
		operation = other
	}
	r.add(iid, kindRefused, code, operation, 0)
}

func (r *Recorder) add(iid string, k kind, what, detail string, objects int) {
	if r == nil || iid == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := row{iid: iid, hour: r.now().Truncate(time.Hour).Unix(), kind: k, what: what, detail: detail}
	r.counts[key] = r.counts[key].plus(tally{calls: 1, objects: int64(objects)})
}

func (t tally) plus(more tally) tally {
	return tally{calls: t.calls + more.calls, objects: t.objects + more.objects}
}

// widest are the selectors from the one that opens the most objects down.
var widest = []addonauth.Selector{addonauth.SelectorAll, addonauth.SelectorSegment, addonauth.SelectorContacts, addonauth.SelectorBotContacts,
	addonauth.SelectorGranted, addonauth.SelectorOwn, addonauth.SelectorRefs, addonauth.SelectorSubject, addonauth.SelectorEvent}

// SelectorOf is the selector a read is counted under: the widest of those granted, and of those that
// matched the object when the call names one. "" for a scope without selectors.
func SelectorOf(granted []addonauth.Selector, object *addonauth.ObjectMatch) addonauth.Selector {
	for _, s := range widest {
		if slices.Contains(granted, s) && (object == nil || s == addonauth.SelectorAll || slices.Contains(object.Selectors, s)) {
			return s
		}
	}
	return ""
}
