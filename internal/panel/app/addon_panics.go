package app

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"sync"
	"time"
)

const (
	// panicLogEvery is how often a panic of an addon's request is an error of the log, stack and
	// all: an addon that finds one may repeat it 20 times a second, and a line for each would
	// push everything else out of the container's log.
	panicLogEvery = time.Minute
	// panicTextMax is how much of what was panicked with the log cites, in characters.
	panicTextMax = 500
	// panicAnswer is what addonFail answers a failure of the panel's own with.
	panicAnswer = `{"title":"Internal Server Error","status":500,"detail":"internal error"}` + "\n"
)

// answerPanics answers a request whose handler panicked 500. net/http would drop the connection, so
// the addon would not know what it asked for wrong, and write a stack of its own past the panel's log
// each time. huma panics when it cannot encode an answer, with the status set and nothing written:
// the status waits for the first byte. Once a byte is out the connection is all there is to drop.
func answerPanics(next http.Handler, log *slog.Logger) http.Handler {
	told := &panicLog{log: log}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		held := &heldStatus{ResponseWriter: w}
		defer func() {
			p := recover()
			if p == nil {
				held.release()
				return
			}
			if err, ok := p.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(p)
			}
			told.tell(r, p, debug.Stack(), time.Now())
			if held.sent {
				panic(http.ErrAbortHandler) // the one panic net/http is silent about
			}
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, panicAnswer)
		}()
		next.ServeHTTP(held, r)
	})
}

// heldStatus keeps the status of an answer until its first byte.
type heldStatus struct {
	http.ResponseWriter
	status int // 0: none given yet
	sent   bool
}

func (h *heldStatus) WriteHeader(status int) {
	if status < http.StatusOK { // an interim answer (103) goes out at once, the final one is to come
		h.ResponseWriter.WriteHeader(status)
		return
	}
	if h.status == 0 {
		h.status = status
	}
}

func (h *heldStatus) Write(b []byte) (int, error) {
	h.release()
	h.sent = true
	return h.ResponseWriter.Write(b)
}

func (h *heldStatus) Flush() {
	h.release()
	h.sent = true
	if f, ok := h.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap is for http.ResponseController: the deadlines of the connection are the server's.
func (h *heldStatus) Unwrap() http.ResponseWriter { return h.ResponseWriter }

// release sends the status kept, once.
func (h *heldStatus) release() {
	if h.sent || h.status == 0 {
		return
	}
	h.sent = true
	h.ResponseWriter.WriteHeader(h.status)
}

// panicLog tells of the panics of the addons' requests: one with its stack every panicLogEvery, with
// how many there were since the last one told, and each of those between for the debug level alone.
type panicLog struct {
	log *slog.Logger

	mu     sync.Mutex
	last   time.Time
	untold int
}

// tell names no path: a key of the KV in it may be a person's. The stack says which operation it was.
func (l *panicLog) tell(r *http.Request, p any, stack []byte, now time.Time) {
	what := fmt.Sprint(p)
	if text := []rune(what); len(text) > panicTextMax {
		what = string(text[:panicTextMax])
	}
	at := []any{"method", r.Method, "peer", r.RemoteAddr, "panic", what}
	l.mu.Lock()
	due := now.Sub(l.last) >= panicLogEvery
	untold := l.untold
	if due {
		l.last, l.untold = now, 0
	} else {
		l.untold++
	}
	l.mu.Unlock()
	if !due {
		l.log.Debug("addon request panicked", at...)
		return
	}
	l.log.Error("addon request panicked", append(at, "untold_before", untold, "stack", string(stack))...)
}
