package inbox

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"
)

// answerAPI serves the answer to an item as the addon API does: huma decodes the body into an
// Answer, which goes to d as the test's installation.
func answerAPI(d *Dispatcher) http.Handler {
	mux := http.NewServeMux()
	api := humago.New(mux, huma.DefaultConfig("inbox", "1"))
	huma.Register(api, huma.Operation{OperationID: "answer-addon-inbox", Method: http.MethodPost, Path: "/inbox/{lease}"},
		func(_ context.Context, in *struct {
			Lease string `path:"lease"`
			Body  Answer
		}) (*struct{}, error) {
			return nil, d.Answer(testIID, in.Lease, in.Body)
		})
	return mux
}

// postAnswer posts body as the answer under lease.
func postAnswer(api http.Handler, lease, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/inbox/"+lease, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	api.ServeHTTP(rec, req)
	return rec
}

// answered leases one ui.rpc item of the test's installation and is its lease and its caller.
func answered(t *testing.T, h *harness) (string, <-chan called) {
	t.Helper()
	h.pollNow(t, laneInteractive)
	c := h.queue(t, request("call_1", "ui.rpc", 0))
	return leaseOf(t, h.pollNow(t, laneInteractive)), c
}

// An SDK of a later minor may send fields this panel does not know, at either level of the
// answer, and leave out retry: the body huma decodes for the handler takes it all (§14.2).
func TestAnswerBodySkipsUnknownFields(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       Answer
	}{
		{"ok", `{"ok": true, "result": {"total": 12}, "trace": "x"}`, Answer{OK: true, Result: json.RawMessage(`{"total": 12}`)}},
		{"failure", `{"ok": false, "error": {"code": "partner_api_down", "retry": true, "detail": "?"}, "more": 1}`,
			Answer{Error: &AnswerError{Code: "partner_api_down", Retry: true}}},
		{"failure without retry", `{"ok": false, "error": {"code": "partner_api_down"}}`,
			Answer{Error: &AnswerError{Code: "partner_api_down"}}},
		{"null error", `{"ok": true, "result": {}, "error": null}`, Answer{OK: true, Result: json.RawMessage(`{}`)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newHarness(t)
				lease, c := answered(t, h)
				if rec := postAnswer(answerAPI(h.d), lease, tc.body); rec.Code != http.StatusNoContent {
					t.Fatalf("status %d: %s", rec.Code, rec.Body)
				}
				if got := ended(t, c); got.err != nil || !sameAnswer(got.answer, tc.want) {
					t.Fatalf("the caller got %+v, want %+v", got, tc.want)
				}
			})
		})
	}
}

// A failure without a code is the dispatcher's refusal at /error/code, which tells the addon
// what to fix, not huma's of a missing property; the lease lives on.
func TestAnswerBodyWithoutACodeIsProblemsInvalid(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		lease, c := answered(t, h)
		api := answerAPI(h.d)
		for _, body := range []string{`{"ok": false, "error": {"retry": true}}`, `{"ok": false}`, `{"ok": false, "error": {"code": null}}`} {
			rec := postAnswer(api, lease, body)
			var p struct {
				Status int
				Detail string
				Errors []struct{ Value any }
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
				t.Fatalf("%s: %v in %s", body, err, rec.Body)
			}
			if rec.Code != http.StatusUnprocessableEntity || p.Detail != string(addonauth.CodeProblemsInvalid) ||
				len(p.Errors) != 1 || p.Errors[0].Value != errorCodePointer {
				t.Fatalf("%s: %d %s, want 422 problems_invalid at %s", body, rec.Code, rec.Body, errorCodePointer)
			}
		}
		pending(t, c)
		if rec := postAnswer(api, lease, `{"ok": false, "error": {"code": "partner_api_down"}}`); rec.Code != http.StatusNoContent {
			t.Fatalf("the fixed answer: %d %s", rec.Code, rec.Body)
		}
		if got := ended(t, c); got.err != nil || got.answer.Error == nil || got.answer.Error.Code != "partner_api_down" {
			t.Fatalf("the caller got %+v, want the failure", got)
		}
	})
}

// The schema of an item's id is what MarshalJSON writes, so the addon API's description, which
// the SDKs build their types from, takes both forms of id.
func TestItemIDSchemaIsANumberOrAString(t *testing.T) {
	r := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
	s := r.Schema(reflect.TypeFor[Item](), false, "")
	valid := func(id any) bool {
		item := map[string]any{"id": id, "lease": "l_c41e", "lane": laneEvents, "kind": "event", "deadline_ms": 60000.0, "body": map[string]any{}}
		res := &huma.ValidateResult{}
		huma.Validate(r, s, huma.NewPathBuffer(make([]byte, 0, 64), 0), huma.ModeReadFromServer, item, res)
		return len(res.Errors) == 0
	}
	for _, id := range []ItemID{FeedID(81234), TextID("upd_77812")} {
		b, err := json.Marshal(id)
		if err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		if !valid(v) {
			t.Errorf("the id %s does not fit its own schema", b)
		}
	}
	for _, bad := range []any{true, 1.5, map[string]any{}, nil} {
		if valid(bad) {
			t.Errorf("the id %v fits the schema", bad)
		}
	}
}
