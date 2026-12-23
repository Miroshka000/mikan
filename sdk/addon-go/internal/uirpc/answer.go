package uirpc

import (
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/runner"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

var codes = regexp.MustCompile(contract.CodePattern)

// Answer makes the answer to the item of what the application answered its request with. A 2xx is
// the result: its body as it is when that is JSON, or else as a string, {} without one. Any other
// status is a *runner.Failure with the code of the body.
func Answer(status int, header http.Header, body []byte) (any, error) {
	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		return nil, failureOf(status, body)
	}
	if len(body) == 0 {
		return struct{}{}, nil
	}
	kind, _, _ := mime.ParseMediaType(header.Get("Content-Type"))
	says := kind == "application/json" || strings.HasSuffix(kind, "+json")
	switch {
	case (says || kind == "") && json.Valid(body):
		return json.RawMessage(body), nil
	case !says && utf8.Valid(body):
		return string(body), nil
	}
	return nil, &runner.Failure{Code: "bad_result", Err: fmt.Errorf("the application answered %d with a body that is neither JSON nor text", status)}
}

// failureOf reads {code, retry}, {error: {code, retry}} or a problem of RFC 9457 with a code for its
// detail, as the panel's own refusals are. A body without a code gives http_<status>.
func failureOf(status int, body []byte) *runner.Failure {
	type failure struct {
		Code  string `json:"code"`
		Retry *bool  `json:"retry"`
	}
	var said struct {
		failure
		Error  json.RawMessage `json:"error"` // of some applications a string
		Detail json.RawMessage `json:"detail"`
	}
	_ = json.Unmarshal(body, &said) // a page of HTML has no code either
	var inner failure
	var detail string
	_ = json.Unmarshal(said.Error, &inner)
	_ = json.Unmarshal(said.Detail, &detail)
	if said.Retry == nil {
		said.Retry = inner.Retry
	}
	f := &runner.Failure{Code: fmt.Sprintf("http_%d", status), Err: fmt.Errorf("the application answered %d", status)}
	known := ""
	for _, code := range []string{said.Code, inner.Code, detail} {
		if codes.MatchString(code) {
			f.Code, known = code, code
			break
		}
	}
	f.Retry = transport.Passes(status, known)
	if said.Retry != nil {
		f.Retry = *said.Retry
	}
	return f
}
