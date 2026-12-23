package addon

import (
	"errors"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/runner"
	"github.com/Miroshka000/mikan/sdk/addon-go/settings"
)

// Settings checks what the admin is about to save, after the panel has checked it by the manifest.
// S has the fields of the form by their tags json. Without problems the values are saved; with
// them the admin sees each at its field, and may save all the same. When check fails, the values
// are saved as unchecked.
//
// The values are only proposed: Ctx.Settings has them once they are saved. Fetch and Verify of
// Ctx.Secrets take the secrets from the same form already.
func Settings[S any](a *App, check func(*Ctx, S) []settings.Problem) {
	a.Handle(kindConfigure, func(c *Ctx, it *Item) (any, error) {
		var body struct {
			Settings S `json:"settings"`
		}
		if err := decode(it.Body, &body); err != nil {
			return nil, err
		}
		problems := check(c, body.Settings)
		return struct {
			OK       bool               `json:"ok"`
			Problems []settings.Problem `json:"problems,omitempty"`
		}{len(problems) == 0, problems}, nil
	})
}

// Check answers the button Check on the addon's card.
func (a *App) Check(h func(*Ctx) settings.Status) {
	a.Handle(kindCheck, func(c *Ctx, _ *Item) (any, error) {
		status := h(c)
		if status.State == "" {
			status.State = settings.OK
			if len(status.Problems) > 0 {
				status.State = settings.Fail
			}
		}
		return status, nil
	})
}

// GrantChanged tells that the admin has changed the grant or the chats of the bot: Can and the
// calls go by the new one already. Any error but a Fail without retry brings it again, three times
// in all.
func (a *App) GrantChanged(h func(*Ctx) error) {
	a.Handle(kindGrantChanged, func(c *Ctx, _ *Item) (any, error) {
		if err := h(c); err != nil {
			return nil, triedAgain(err)
		}
		return struct{}{}, nil
	})
}

// OnMigrate brings the addon's data to this version after an update or a rollback; from is the
// version they are of. It comes before anything else of the lane and may take 10 minutes. After an
// error it comes again, three times in all, so it has to go on from where it stopped. Fail without
// retry, and the third failure, leave the addon degraded until the next update.
func (a *App) OnMigrate(h func(c *Ctx, from string) error) {
	a.Handle(kindMigrate, func(c *Ctx, it *Item) (any, error) {
		var body struct {
			From string `json:"from"`
		}
		if err := decode(it.Body, &body); err != nil {
			return nil, err
		}
		if err := h(c, body.From); err != nil {
			return nil, triedAgain(err)
		}
		return struct{}{}, nil
	})
}

// triedAgain has the item come again after any error but that of Fail, which says itself whether.
func triedAgain(err error) error {
	var said *runner.Failure
	if errors.As(err, &said) {
		return err
	}
	code := "failed"
	var refused *api.Error
	if errors.As(err, &refused) && refused.Code != "" {
		code = refused.Code
	}
	return Fail(code, true, err)
}
