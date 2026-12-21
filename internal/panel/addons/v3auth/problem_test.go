package v3auth

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
)

// hintOf is the hint the author reads: the problem as the panel writes it.
func hintOf(t *testing.T, p *Problem) string {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Hint   string `json:"hint"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Detail != p.Detail {
		t.Fatalf("detail %q written as %q", p.Detail, got.Detail)
	}
	return got.Hint
}

// errors.yaml promises that errors[0].value fills the hint's placeholder.
func TestProblemFillsTheHint(t *testing.T) {
	p := NewProblem(addonauth.CodeBudgetExhausted, spec.LangEn)
	p.Errors = []*huma.ErrorDetail{{Location: "body.days", Value: "days_per_day"}}
	if hint := hintOf(t, p); !strings.Contains(hint, "The days_per_day budget") || strings.Contains(hint, "{budget}") {
		t.Fatalf("hint %q", hint)
	}
	p.SetLang(spec.LangRu)
	if hint := hintOf(t, p); !strings.Contains(hint, "Бюджет days_per_day") {
		t.Fatalf("hint after SetLang %q", hint)
	}
}

// A literal {{…}} of the hint is text for the author, not a placeholder, and is not escaped.
func TestProblemKeepsLiteralBraces(t *testing.T) {
	p := NewProblem(addonauth.CodeLinkHostDenied, spec.LangEn)
	p.Errors = []*huma.ErrorDetail{{Value: "example.org"}}
	hint := hintOf(t, p)
	if !strings.Contains(hint, "Host example.org") || !strings.Contains(hint, "{{mikan:import:<app>}}") {
		t.Fatalf("hint %q", hint)
	}
	raw, _ := json.Marshal(p)
	if strings.Contains(string(raw), `<`) {
		t.Fatalf("the hint is HTML-escaped: %s", raw)
	}
}

// Without errors[0].value a parenthetical placeholder goes with its parentheses, and any other
// stays.
func TestProblemWithoutValue(t *testing.T) {
	p := NewProblem(addonauth.CodeGrantSuspended, spec.LangEn)
	if hint := hintOf(t, p); strings.Contains(hint, "{reason}") || !strings.Contains(hint, "suspended the addon's grant. Work resumes") {
		t.Fatalf("hint %q", hint)
	}
	p = NewProblem(addonauth.CodeBudgetExhausted, spec.LangEn)
	if hint := hintOf(t, p); hint != spec.Errors[string(addonauth.CodeBudgetExhausted)].Hint.In(spec.LangEn) {
		t.Fatalf("hint %q", hint)
	}
}

// The session limit names itself in the refusal, so its hint is filled too.
func TestSessionRefusalNamesItsLimit(t *testing.T) {
	err := RateLimited(SessionsLimit, 0)
	var p *Problem
	if !errors.As(err, &p) {
		t.Fatalf("refusal %T", err)
	}
	if hint := hintOf(t, p); !strings.Contains(hint, SessionsLimit) {
		t.Fatalf("hint %q", hint)
	}
}

// A refusal names its value in errors[0] under the name errors.yaml gives it: the reason of
// grant_suspended, which the hint shows as well.
func TestProblemWithValue(t *testing.T) {
	p := NewProblem(addonauth.CodeGrantSuspended, spec.LangEn).WithValue(string(SuspendRevoked))
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Errors []struct {
			Location string `json:"location"`
			Message  string `json:"message"`
			Value    string `json:"value"`
		} `json:"errors"`
		Hint string `json:"hint"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Errors) != 1 || got.Errors[0].Location != "reason" || got.Errors[0].Message != "grant_suspended" ||
		got.Errors[0].Value != "revoked" || !strings.Contains(got.Hint, "grant (revoked). Work resumes") {
		t.Fatalf("refusal %s", raw)
	}
	none := NewProblem(addonauth.CodeGrantSuspended, spec.LangEn).WithValue("")
	if hint := hintOf(t, none); len(none.Errors) != 0 || !strings.Contains(hint, "grant. Work resumes") {
		t.Fatalf("no value: errors %v, hint %q", none.Errors, hint)
	}
}
