package addon

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
	"github.com/Miroshka000/mikan/sdk/addon-go/bot"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/runner"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/session"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/uirpc"
	"github.com/Miroshka000/mikan/sdk/addon-go/kv"
	"github.com/Miroshka000/mikan/sdk/addon-go/secrets"
	"github.com/Miroshka000/mikan/sdk/addon-go/settings"
)

// Ctx is what a handler works with. It is the context of its calls: give it to each, so that they
// carry the item's key and interaction and end with the handler.
type Ctx struct {
	context.Context
	// API are the operations of the panel. One outside the grant is api.ErrScope without a request.
	API     *api.Client
	KV      kv.Store
	Secrets secrets.Refs
	// Net goes to the hosts of the manifest's egress, through the proxy of the container.
	Net *http.Client
	// Subject is who the interaction is with, nil without one.
	Subject *Subject
	// Caller is who opened the page, nil outside of the pages' calls.
	Caller *Caller
	// Settings are those the admin saved. In the check of Settings they are still the ones before.
	Settings settings.Values
	// Log is the journal. The credentials of the addon are cut out of it, the partners' are not.
	Log *slog.Logger

	run *run
}

// Subject is a subscriber who has turned to the bot.
type Subject struct {
	// Account is the handle of the account, for /api/v1/accounts and as the key of the addon's data.
	Account string
	// Link is what the panel linked by this update, nil when nothing.
	Link *bot.Link
}

// Caller is the admin, or an operator of the support, who has a page of the addon open.
type Caller struct {
	Page     string // by its id in the manifest
	AdminRef string // his handle in this installation
	Role     string // owner or support today
	Lang     string // of the admin panel, ru or en
}

type ctxKey struct{}

// context is the Ctx of a handler that works under ctx.
func (r *run) context(ctx context.Context, log *slog.Logger) (*Ctx, error) {
	values, err := r.settings.load(ctx)
	if err != nil {
		return nil, err
	}
	c := &Ctx{API: r.client, KV: kv.New(r.client), Net: r.net, Settings: values, Log: log, run: r}
	c.under(context.WithValue(ctx, ctxKey{}, c))
	return c, nil
}

// under has c work under ctx.
func (c *Ctx) under(ctx context.Context) {
	c.Context, c.Secrets = ctx, secrets.New(ctx, c.API)
}

// describe reads what the panel says of the item.
func (c *Ctx) describe(it *runner.Item) {
	if it.Kind != kindPageCall {
		return
	}
	var said uirpc.Context
	if json.Unmarshal(it.Ctx, &said) == nil {
		c.Caller = &Caller{Page: said.Page, AdminRef: said.Caller.AdminRef, Role: said.Caller.Role, Lang: said.Caller.Lang}
	}
}

// Can tells whether the admin has granted scope and the panel has it on. Of objects, such as
// contacts, all are to be in the grant: "all" of the grant covers any, and so does a scope without
// objects. One call may be refused for its object all the same.
func (c *Ctx) Can(scope string, objects ...addonauth.Selector) bool {
	state := c.run.session.State()
	if state == nil || !state.Grants(scope) {
		return false
	}
	return slices.ContainsFunc(state.Grant.Scopes, func(g session.Scope) bool {
		return g.Scope == scope && !slices.ContainsFunc(objects, func(o addonauth.Selector) bool { return !opens(g, o) })
	})
}

func opens(g session.Scope, o addonauth.Selector) bool {
	granted := addonauth.Selector(g.Objects)
	return granted == "" || granted == addonauth.SelectorAll || granted == o
}

// Has tells whether the panel has a capability, such as kv.batch.
func (c *Ctx) Has(feature string) bool {
	state := c.run.session.State()
	return state != nil && slices.Contains(state.Features, feature)
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
