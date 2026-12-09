package subsrc

import (
	"context"
	"errors"
	"net/http"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/server"
	"mikan/internal/panel/store/db"
	"mikan/internal/subrelay"
)

// appUnbind answers POST devices/<id>/unbind: the device c.device leaves the subscription by the
// rules the subscription page has (domain.UnbindRules). Any device of the subscription, the
// asking one included.
func (h *Handler) appUnbind(w http.ResponseWriter, r *http.Request, c appCall) {
	if h.devices == nil {
		server.NotFound(w)
		return
	}
	failed := func(w http.ResponseWriter) { appFail(w, http.StatusInternalServerError, "internal") }
	if !h.unbindDevice(w, r, c.u, c.device, failed) {
		return
	}
	// mikan-sub keeps the subscription's profiles to answer with while the panel is out of reach.
	// After the page's unbind it forgets them by the request's path; the app's path names no
	// subscription to it, so the answer does.
	if subrelay.IsRelay(r.Context()) {
		w.Header().Set(subrelay.RelayInvalidateHeader, "/"+c.u.SubToken)
	}
	w.WriteHeader(http.StatusNoContent)
}

// unbindDevice unbinds the device id from the subscription u by the subscriber's rules, for the
// page and the apps alike. true: it left, and the caller answers. false has answered why not: 429
// unbind_cooldown, with unbind_after when the next unbind's moment is known, 403 unbind_off, the
// ordinary 404 for a device that is not u's, and the panel's own failure, logged, by failed.
func (h *Handler) unbindDevice(w http.ResponseWriter, r *http.Request, u db.User, id int64, failed func(http.ResponseWriter)) bool {
	err := h.devices.Unbind(r.Context(), u.ID, id, true)
	switch {
	case err == nil:
		h.log.Info("subs: the subscriber unbound a device", "user", u.ID, "device", id)
		return true
	case errors.Is(err, domain.ErrUnbindCooldown):
		out := map[string]any{"code": "unbind_cooldown"}
		// Without the moment the subscriber is told only that they cannot: never a date of year one.
		if st, err := h.devices.UnbindState(r.Context(), u.ID); err == nil && !st.Next.IsZero() {
			out["unbind_after"] = st.Next
		}
		appJSON(w, http.StatusTooManyRequests, out)
	case errors.Is(err, domain.ErrUnbindOff):
		appFail(w, http.StatusForbidden, "unbind_off")
	case errors.Is(err, domain.ErrNotFound):
		server.NotFound(w)
	default:
		h.log.Warn("subs: device not unbound", "user", u.ID, "device", id, "err", err)
		failed(w)
	}
	return false
}

// unbindStateOf is how the subscriber of userID may unbind devices now. Rules that do not read
// are logged, and the state is taken as it came; without a Binder only the admin unbinds.
func (h *Handler) unbindStateOf(ctx context.Context, userID int64) domain.UnbindState {
	if h.devices == nil {
		return domain.UnbindState{Rules: domain.UnbindRules{Off: true}}
	}
	st, err := h.devices.UnbindState(ctx, userID)
	if err != nil {
		h.log.Warn("subs: unbind rules not read", "user", userID, "err", err)
	}
	return st
}
