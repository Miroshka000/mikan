package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/tgapi"
)

// FilePrefix begins the paths of the files subscribers sent the bot: /file/bot<n>:mbt_…/<file_path>
// (bot_methods.yaml, files.download).
const FilePrefix = "/file/bot"

const (
	methodGetFile = "getFile"
	// methodFile names a download where a call has its method.
	methodFile = "file"
)

// downloadTime bounds a download, both ways.
const downloadTime = 2 * time.Minute

// maxPaths is how many paths of files an installation has at once: past it the oldest go.
const maxPaths = 10_000

// errCut: a file broke off after its beginning went to the addon.
var errCut = errors.New("proxy: the file broke off")

// serveFile answers with the file of rest, <token>/<file_path>. One that breaks off on its way ends the
// connection, so that no addon takes a part of it for the whole.
func (h *Handler) serveFile(conn *http.ResponseController, w http.ResponseWriter, r *http.Request, rest string) {
	token, path, _ := strings.Cut(rest, "/")
	p, wait, err := h.d.Callers.BotCaller(r.Context(), r.RemoteAddr, token, h.d.Now())
	if err != nil {
		h.answer(r.Context(), conn, w, answer{}, h.refusal(r.Context(), methodFile, wait, err))
		return
	}
	ctx, done := h.d.Holder.Track(r.Context(), p.IID)
	defer done()
	err = h.download(ctx, conn, w, r, p, path)
	if errors.Is(err, errCut) {
		h.count(p.IID, Target{Method: methodFile}, http.StatusBadGateway, noAnswer(), nil)
		panic(http.ErrAbortHandler)
	}
	refused := h.refusal(ctx, methodFile, 0, err)
	h.count(p.IID, Target{Method: methodFile}, http.StatusOK, refused, err)
	if refused != nil && ctx.Err() != nil {
		refused = h.refusal(ctx, methodFile, 0, context.Cause(ctx))
	}
	if refused != nil {
		h.answer(ctx, conn, w, answer{}, refused)
	}
}

// download gives p the file at path. The error is errCut once anything of the answer is written.
func (h *Handler) download(ctx context.Context, conn *http.ResponseController, w http.ResponseWriter, r *http.Request, p v3auth.Principal, path string) error {
	if err := h.d.Holder.Admit(ctx, p); err != nil {
		return err
	}
	if _, err := h.d.Usage.Count(p, Target{Method: methodFile}); err != nil {
		return err
	}
	if r.Method != http.MethodGet || !h.files.has(p.IID, path, h.d.Now()) {
		return notFound()
	}
	release, err := h.downloads.take(ctx, p.IID)
	if err != nil {
		return err
	}
	defer release()
	client := h.d.Telegram.Client()
	if client == nil {
		return botOff()
	}
	loading, cancel := context.WithTimeout(ctx, downloadTime)
	defer cancel()
	body, size, err := client.Download(loading, path)
	var refused *tgapi.APIError
	switch {
	case errors.As(err, &refused) && (refused.Code == http.StatusNotFound || refused.Code == http.StatusBadRequest):
		return notFound()
	case err != nil && ctx.Err() != nil:
		return context.Cause(ctx)
	case err != nil:
		h.d.Log.Warn("telegram: a file for the bot's holder", "err", err)
		return noAnswer()
	}
	defer body.Close()
	most := rules.Limits.DownloadBytes
	if size > most {
		return tooLarge()
	}
	_ = conn.SetWriteDeadline(time.Now().Add(downloadTime))
	w.Header().Set("Content-Type", contentBinary)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	h.d.Holder.CountRead(p.IID, 1) // a subscriber sent it
	if n, err := io.Copy(w, io.LimitReader(body, most+1)); err != nil || n > most {
		return errCut
	}
	return nil
}

// pathOf is the file_path in the answer to getFile, "" without one.
func pathOf(body []byte) string {
	var a struct {
		Result struct {
			Path string `json:"file_path"`
		} `json:"result"`
	}
	_ = json.Unmarshal(body, &a) // answered has read it before
	return a.Result.Path
}

// paths are the paths getFile gave, by installation, each good for rules.Limits.FilePathTTL. In memory: after
// a restart of the panel an addon asks getFile again.
type paths struct {
	mu sync.Mutex
	of map[string]*given
}

// given are the paths of one installation; order has them from the first given to the last, one given
// again twice.
type given struct {
	at    map[string]time.Time
	order []givenPath
}

type givenPath struct {
	path string
	at   time.Time
}

func newPaths() *paths { return &paths{of: map[string]*given{}} }

func (s *paths) keep(iid, path string, now time.Time) {
	if path == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.of[iid]
	if g == nil {
		g = &given{at: map[string]time.Time{}}
		s.of[iid] = g
	}
	g.at[path] = now
	g.order = append(g.order, givenPath{path, now})
	for first := g.order[0]; len(g.order) > maxPaths || !alive(first.at, now); first = g.order[0] {
		if g.at[first.path].Equal(first.at) {
			delete(g.at, first.path)
		}
		g.order = g.order[1:]
	}
}

func (s *paths) has(iid, path string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.of[iid]
	if g == nil {
		return false
	}
	at, ok := g.at[path]
	return ok && alive(at, now)
}

func alive(at, now time.Time) bool { return now.Sub(at) < rules.Limits.FilePathTTL }
