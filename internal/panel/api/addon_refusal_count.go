package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
)

// watchedAnswer is the answer to a request on the addon listener, which keeps what a refusal says.
// Every refusal passes through it, whoever writes it: the middleware, huma or a handler.
type watchedAnswer struct {
	humaContext
	// iid is the installation that asks, "" while nobody knows which.
	iid string
	// operation is the one it asks for, "" while its token has not told who it is: whoever has none may
	// name any operation there is.
	operation string
	status    int
	refusal   bytes.Buffer
}

func (a *watchedAnswer) SetStatus(code int) {
	a.status = code
	a.humaContext.SetStatus(code)
}

func (a *watchedAnswer) BodyWriter() io.Writer {
	if a.status < http.StatusBadRequest {
		return a.humaContext.BodyWriter()
	}
	return io.MultiWriter(a.humaContext.BodyWriter(), &a.refusal)
}

// countRefusal counts the answer among the refusals to its installation, if it is one (§6.9).
func (h *handlers) countRefusal(a *watchedAnswer) {
	if a.status < http.StatusBadRequest || a.iid == "" {
		return
	}
	h.d.AddonGate.Activity.Refused(a.iid, a.operation, a.status, refusalCode(a.refusal.Bytes()))
}

// refusalCode is the detail of a refusal, "" for a body that is no problem.
func refusalCode(body []byte) string {
	var refused struct {
		Detail string `json:"detail"`
	}
	if json.Unmarshal(body, &refused) != nil {
		return ""
	}
	return refused.Detail
}
