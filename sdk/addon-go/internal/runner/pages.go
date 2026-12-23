package runner

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

const (
	uploadTimeout = 5 * time.Minute
	// uploadPauseMax bounds the pause after a failed upload; the panel's own pauses are up to this.
	uploadPauseMax = 10 * time.Minute

	statusBundle = "ui_bundle"
)

var bundleMessage = map[string]string{
	"ru": "Страницы аддона не открываются: панель не приняла их файлы. Причина — в журнале аддона",
	"en": "The addon's pages do not open: the panel did not take their files. The reason is in its journal",
}

// giveBundle uploads the bundle of the pages whenever a session says the panel has none, beside
// the polls. A bundle the panel refuses is not sent again: it would refuse it again.
func (r *Runner) giveBundle(ctx context.Context) {
	for {
		changed := r.session.Changed()
		if r.session.State().WantsBundle && !r.uploadBundle(ctx) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}

// uploadBundle uploads the bundle and tells whether it may be asked for again.
func (r *Runner) uploadBundle(ctx context.Context) bool {
	if r.options.Bundle == nil {
		r.log.Error("the panel asks for the bundle of the pages, and the addon carries none: run mikan-addon pack")
		r.status.Report(statusBundle, bundleMessage)
		return false
	}
	call := &transport.Call{Op: "put-addon-ui-bundle", Method: http.MethodPut, Path: "/api/v1/addon/ui/bundle",
		Body: r.options.Bundle.Data, ContentType: "application/octet-stream", Repeat: true, Attempts: 1, Timeout: uploadTimeout}
	pauses := transport.Backoff{Max: uploadPauseMax}
	for {
		_, err := r.transport.Do(ctx, call)
		if err == nil {
			r.status.Clear(statusBundle)
			return true
		}
		if ctx.Err() != nil || r.session.Err() != nil {
			return false
		}
		pause := pauses.Next()
		var p *transport.Problem
		if errors.As(err, &p) {
			if refusedBundle(p) {
				r.log.Error("the panel refuses the bundle of the pages", "code", p.Code, "reason", err)
				r.status.Report(statusBundle, bundleMessage)
				return false
			}
			pause = max(pause, p.RetryAfter)
		}
		r.log.Warn("the bundle of the pages is not uploaded yet", "reason", err, "again_in", pause)
		if transport.Sleep(ctx, pause) != nil {
			return false
		}
	}
}

func refusedBundle(p *transport.Problem) bool {
	switch addonauth.Code(p.Code) {
	case addonauth.CodeBodyTooLarge, addonauth.CodeBundleInvalid:
		return true
	}
	return p.Status == http.StatusRequestEntityTooLarge || p.Status == http.StatusUnprocessableEntity
}
