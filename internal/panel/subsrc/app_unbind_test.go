package subsrc

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/sub/apps"
	"mikan/internal/subrelay"
)

// unbindBinder unbinds by what the test sets: err for every unbind, next as the next one's
// moment.
type unbindBinder struct {
	Binder
	err    error
	next   time.Time
	device int64 // the last device asked to be unbound
}

func (b *unbindBinder) Unbind(_ context.Context, _, deviceID int64, bySubscriber bool) error {
	if !bySubscriber {
		return errors.New("unbound as the admin")
	}
	b.device = deviceID
	return b.err
}

func (b *unbindBinder) UnbindState(context.Context, int64) (domain.UnbindState, error) {
	return domain.UnbindState{Rules: domain.DefaultUnbindRules, Used: 1, Next: b.next}, nil
}

// The app's unbind answers as the page's does, in JSON; through mikan-sub its 204 names the
// subscription, for the edge to forget the profiles it keeps of it. A refusal changes nothing,
// and a request straight to the panel needs no such word.
func TestAppUnbindAnswersAndTellsMikanSub(t *testing.T) {
	st := openStore(t)
	u := newUser(t, st, 1)
	b := &unbindBinder{}
	h := NewHandler(st, nil, nil, time.Now, b, false)
	unbind := func(relayed bool) *httptest.ResponseRecorder {
		t.Helper()
		ctx := context.Background()
		if relayed {
			ctx = subrelay.WithRelay(ctx)
		}
		r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/"+u.SubToken+"/app/devices/7/unbind", nil)
		r.Header.Set(apps.OwnHeader, "kabosu/0.3.0")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := unbind(true); w.Code != http.StatusNoContent || w.Body.Len() != 0 || b.device != 7 || w.Header().Get(subrelay.RelayInvalidateHeader) != "/"+u.SubToken {
		t.Fatalf("relayed: %d %v %q, device %d", w.Code, w.Header(), w.Body, b.device)
	}
	if w := unbind(false); w.Code != http.StatusNoContent || w.Header().Get(subrelay.RelayInvalidateHeader) != "" || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("straight to the panel: %d %v", w.Code, w.Header())
	}
	next := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		err       error
		next      time.Time
		status    int
		body      string
		plainText bool
	}{
		{domain.ErrUnbindCooldown, next, http.StatusTooManyRequests, `{"code":"unbind_cooldown","unbind_after":"2026-12-04T09:00:00Z"}`, false},
		{domain.ErrUnbindCooldown, time.Time{}, http.StatusTooManyRequests, `{"code":"unbind_cooldown"}`, false},
		{domain.ErrUnbindOff, time.Time{}, http.StatusForbidden, `{"code":"unbind_off"}`, false},
		{errors.New("database is gone"), time.Time{}, http.StatusInternalServerError, `{"code":"internal"}`, false},
		{domain.ErrNotFound, time.Time{}, http.StatusNotFound, "", true},
	} {
		b.err, b.next = c.err, c.next
		w := unbind(true)
		if w.Code != c.status || w.Header().Get(subrelay.RelayInvalidateHeader) != "" {
			t.Errorf("%v: %d %v", c.err, w.Code, w.Header())
		}
		if isJSON := w.Header().Get("Content-Type") == "application/json"; isJSON == c.plainText || !c.plainText && strings.TrimSpace(w.Body.String()) != c.body {
			t.Errorf("%v: %q %q", c.err, w.Header().Get("Content-Type"), w.Body)
		}
	}
}

// The page's unbind keeps its own words: the same refusals, its own same-site check, and the
// panel's failure in plain text.
func TestAppUnbindLeavesThePageAsItWas(t *testing.T) {
	st := openStore(t)
	u := newUser(t, st, 1)
	b := &unbindBinder{}
	h := NewHandler(st, nil, nil, time.Now, b, false)
	unbind := func(site string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/"+u.SubToken+"/devices/7/unbind", nil)
		r.Header.Set("Sec-Fetch-Site", site)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := unbind("cross-site"); w.Code != http.StatusNotFound || b.device != 0 {
		t.Fatalf("from another site: %d", w.Code)
	}
	if w := unbind("same-origin"); w.Code != http.StatusNoContent || b.device != 7 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("from the page: %d %v", w.Code, w.Header())
	}
	b.err = domain.ErrUnbindOff
	if w := unbind("same-origin"); w.Code != http.StatusForbidden || strings.TrimSpace(w.Body.String()) != `{"code":"unbind_off"}` {
		t.Fatalf("unbinding off: %d %q", w.Code, w.Body)
	}
	b.err = errors.New("database is gone")
	if w := unbind("same-origin"); w.Code != http.StatusInternalServerError || w.Body.String() != "internal error\n" {
		t.Fatalf("the panel's failure: %d %q", w.Code, w.Body)
	}
}
