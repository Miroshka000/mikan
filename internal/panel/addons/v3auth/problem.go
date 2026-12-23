package v3auth

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
)

// problemType is the RFC 9457 type of every answer: the code in detail says what it is.
const problemType = "about:blank"

// Problem is a refusal of the addon API (§6.6): detail is the machine code of errors.yaml,
// hint is for a person in the request's language. A handler returns it as an error, which huma
// writes as it is (StatusError); Retry-After goes through huma.ErrorWithHeaders.
type Problem struct {
	Type   string              `json:"type"`
	Title  string              `json:"title"`
	Status int                 `json:"status"`
	Detail string              `json:"detail"`
	Errors []*huma.ErrorDetail `json:"errors,omitempty"`
	Hint   string              `json:"hint,omitempty"`
}

// NewProblem is the refusal of code with its status and hint from errors.yaml. A code the
// table lacks is a mistake of the code that asks for it: the generated codes of addonauth
// and spec.Errors come from the same file.
func NewProblem(code addonauth.Code, lang spec.Lang) *Problem {
	e, ok := spec.Errors[string(code)]
	if !ok {
		panic(fmt.Sprintf("v3auth: error code %q is not in spec/addons/errors.yaml", code))
	}
	return &Problem{Type: problemType, Title: http.StatusText(e.Status), Status: e.Status, Detail: e.Code, Hint: e.Hint.In(lang)}
}

// RateLimitedProblem is 429 rate_limited naming the limit that ran out in errors[0].value: a
// rate of budgets.yaml (rps, mutations), the sessions of a minute or the polls an installation
// may hold.
func RateLimitedProblem(limit string, lang spec.Lang) *Problem {
	p := NewProblem(addonauth.CodeRateLimited, lang)
	p.Errors = []*huma.ErrorDetail{{Message: string(addonauth.CodeRateLimited), Value: limit}}
	return p
}

// RateLimited is RateLimitedProblem for a service or handler to return, with Retry-After in
// whole seconds, at least one; its hint is English until the handler calls SetLang.
func RateLimited(limit string, wait time.Duration) error {
	secs := max(1, int64(math.Ceil(wait.Seconds())))
	return huma.ErrorWithHeaders(RateLimitedProblem(limit, spec.LangEn), http.Header{"Retry-After": {strconv.FormatInt(secs, 10)}})
}

// SetLang puts the hint into lang: the services refuse in English, as they do not know the
// request's language, and the handler that writes the refusal asks for the reader's. It
// changes p in place, so an error that wraps it keeps its headers (Retry-After).
func (p *Problem) SetLang(lang spec.Lang) {
	if e, ok := spec.Errors[p.Detail]; ok {
		p.Hint = e.Hint.In(lang)
	}
}

// MarshalJSON writes the problem with the hint's {value} placeholder filled from the first
// error's value, as errors.yaml promises the author. Until then the hint stays the template
// of its language, so SetLang can still switch it whoever set the errors.
func (p *Problem) MarshalJSON() ([]byte, error) {
	type plain Problem // the same fields without this method
	out := plain(*p)
	out.Hint = p.FilledHint()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // a hint shows {{mikan:import:<app>}} as it is
	if err := enc.Encode(out); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}

// FilledHint is the hint with errors[0].value in its placeholder, as MarshalJSON writes it. A refusal
// that has no value to give, such as a suspension the admin gave no reason for, loses the aside
// " ({reason})" rather than show the author a template; any other placeholder stays.
func (p *Problem) FilledHint() string {
	e, ok := spec.Errors[p.Detail]
	if !ok || e.Value == "" {
		return p.Hint
	}
	placeholder := "{" + e.Value + "}"
	if len(p.Errors) == 0 || p.Errors[0] == nil || p.Errors[0].Value == nil {
		return strings.ReplaceAll(p.Hint, " ("+placeholder+")", "")
	}
	return strings.ReplaceAll(p.Hint, placeholder, fmt.Sprint(p.Errors[0].Value))
}

// WithValue puts value into errors[0] under the name errors.yaml gives the code's value (the
// reason of grant_suspended): the addon reads it there, and the hint's placeholder shows it.
// An empty value names nothing, and the hint loses its aside.
func (p *Problem) WithValue(value string) *Problem {
	if value != "" {
		p.Errors = []*huma.ErrorDetail{{Location: spec.Errors[p.Detail].Value, Message: p.Detail, Value: value}}
	}
	return p
}

func (p *Problem) Error() string { return p.Detail }

// GetStatus makes it a huma.StatusError.
func (p *Problem) GetStatus() int { return p.Status }

// ContentType makes it a huma.ContentTypeFilter, as huma's own ErrorModel.
func (p *Problem) ContentType(ct string) string {
	if ct == "application/json" {
		return "application/problem+json"
	}
	return ct
}
