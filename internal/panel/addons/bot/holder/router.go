package holder

import (
	"context"
	"errors"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
)

// Router is the gateway's handler: it takes an update to whoever holds the bot. It does what an
// installation of protocol 3 gets itself (Holder); without one an update goes to the buffer of
// protocol 2, which keeps it for an addon of protocol 2 or for the holder to come.
type Router struct {
	holder *Holder
	before tgate.Handler
}

var _ tgate.Handler = (*Router)(nil)

// NewRouter gives the updates to h or, while no installation of protocol 3 holds the bot, to before.
func NewRouter(h *Holder, before tgate.Handler) *Router { return &Router{holder: h, before: before} }

// Update implements tgate.Handler.
func (r *Router) Update(ctx context.Context, up tgapi.Update) error {
	holder, err := r.holder.current(ctx, "")
	if errors.Is(err, v3auth.ErrNotFound) {
		return r.before.Update(ctx, up)
	}
	if err != nil {
		return err
	}
	return r.holder.keep(ctx, holder.IID, up)
}
