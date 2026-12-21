package v3authtest

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
)

// WantRefusal fails t unless err is the refusal of code with status.
func WantRefusal(t testing.TB, err error, status int, code addonauth.Code) {
	t.Helper()
	var p *v3auth.Problem
	if !errors.As(err, &p) {
		t.Fatalf("got %v, want the refusal %s", err, code)
	}
	if p.Status != status || p.Detail != string(code) {
		t.Fatalf("got %d %s, want %d %s", p.Status, p.Detail, status, code)
	}
}

// WantSuspended fails t unless err is 403 grant_suspended with reason in errors[0].value, where
// the addon reads why (§4.9, §12.2).
func WantSuspended(t testing.TB, err error, reason v3auth.SuspendReason) {
	t.Helper()
	WantRefusal(t, err, http.StatusForbidden, addonauth.CodeGrantSuspended)
	var p *v3auth.Problem
	errors.As(err, &p)
	if len(p.Errors) != 1 || p.Errors[0].Location != "reason" || p.Errors[0].Value != string(reason) {
		t.Fatalf("errors %+v, want the reason %s", p.Errors, reason)
	}
}
