package v3auth

import (
	"fmt"
	"net/http"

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

// SetLang puts the hint into lang: the services refuse in English, as they do not know the
// request's language, and the handler that writes the refusal asks for the reader's. It
// changes p in place, so an error that wraps it keeps its headers (Retry-After).
func (p *Problem) SetLang(lang spec.Lang) {
	if e, ok := spec.Errors[p.Detail]; ok {
		p.Hint = e.Hint.In(lang)
	}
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
