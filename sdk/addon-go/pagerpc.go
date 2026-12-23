package addon

import (
	"bytes"
	"errors"
	"net/http"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/uirpc"
)

// PageRPC serves the calls of the addon's pages by h, any handler of net/http. A call panel.fetch()
// comes as the request it is, any other as POST /<method> with the params for its body. Who calls is
// in FromRequest(r).Caller, and in the headers Mikan-Page, Mikan-Admin-Ref, Mikan-Role and
// Accept-Language, which the page cannot set.
//
// An answer 2xx is the result of the call, up to a mebibyte. Any other is an error with the code of
// {"code": …} in its body, or http_<status>.
func (a *App) PageRPC(h http.Handler) {
	a.Handle(kindPageCall, func(c *Ctx, it *Item) (any, error) {
		req, err := uirpc.Request(c, it.Ctx, it.Body)
		if err != nil {
			return nil, Fail("bad_request", false, err)
		}
		req.RequestURI = req.URL.RequestURI()
		w := &recorder{header: http.Header{}}
		h.ServeHTTP(w, req)
		if w.over {
			return nil, Fail("result_too_large", false, errTooLarge)
		}
		return uirpc.Answer(max(w.status, http.StatusOK), w.header, w.body.Bytes())
	})
}

// FromRequest is the Ctx of the call PageRPC serves by r, under the context of r. It is nil for a
// request that is none.
func FromRequest(r *http.Request) *Ctx {
	of, _ := r.Context().Value(ctxKey{}).(*Ctx)
	if of == nil {
		return nil
	}
	c := *of
	c.under(r.Context())
	return &c
}

var errTooLarge = errors.New("the answer of the page's handler is over the limit of the panel")

// recorder keeps an answer for the panel.
type recorder struct {
	header http.Header
	status int
	body   bytes.Buffer
	over   bool
}

func (w *recorder) Header() http.Header { return w.header }

func (w *recorder) WriteHeader(status int) {
	// 1xx only announces the answer.
	if w.status == 0 && status >= http.StatusOK {
		w.status = status
	}
}

func (w *recorder) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	if w.over = w.over || w.body.Len()+len(p) > contract.AnswerBodyMax; w.over {
		return 0, errTooLarge
	}
	return w.body.Write(p)
}
