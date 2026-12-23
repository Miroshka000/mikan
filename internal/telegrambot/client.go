package telegrambot

import (
	"context"
	"errors"
	"strconv"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

// The operations the areas of the SDK have no method of.
const (
	opBotConfig  = "get-bot-config"
	opService    = "get-service"
	opUnlinkUser = "unlink-user"
)

// client is the API over the client of the SDK, which puts the interaction and the key of the update
// into each call by its context.
type client struct {
	money

	c *api.Client
}

// NewAPI is the panel by the client of the addon's SDK.
func NewAPI(c *api.Client) API { return &client{c: c} }

func (p *client) Config(ctx context.Context) (BotConfig, error) {
	var cfg BotConfig
	err := p.do(ctx, opBotConfig, api.Request{}, &cfg)
	return cfg, err
}

func (p *client) Service(ctx context.Context) (Service, error) {
	var s Service
	err := p.do(ctx, opService, api.Request{}, &s)
	return s, err
}

func (p *client) Shop(ctx context.Context) (api.Shop, error) {
	return valueOf(p.c.Accounts.GetShop(ctx))
}

func (p *client) Account(ctx context.Context, acc, expand string) (api.Account, error) {
	return valueOf(p.c.Accounts.GetAccount(ctx, acc, api.GetAccountQuery{Expand: expand}))
}

func (p *client) Membership(ctx context.Context, acc string, fresh bool) (api.Membership, error) {
	var q api.GetAccountMembershipQuery
	if fresh {
		q.Fresh = &fresh
	}
	return valueOf(p.c.Accounts.GetAccountMembership(ctx, acc, q))
}

func (p *client) Promocodes(ctx context.Context, acc string) (bool, error) {
	out, err := valueOf(p.c.Accounts.ListAccountPromocodes(ctx, acc))
	return out.Accepts, err
}

func (p *client) Offers(ctx context.Context, acc string, query api.ListAccountOffersQuery) ([]api.Offer, error) {
	out, err := valueOf(p.c.Accounts.ListAccountOffers(ctx, acc, query))
	return out.Items, err
}

func (p *client) BalanceHistory(ctx context.Context, acc string, limit int64) ([]api.BalanceEntry, error) {
	out, err := valueOf(p.c.Accounts.ListAccountBalanceHistory(ctx, acc, api.ListAccountBalanceHistoryQuery{Limit: &limit}))
	return out.Items, err
}

func (p *client) TopupDraft(ctx context.Context, acc string) (*api.AccountTopup, error) {
	out, err := valueOf(p.c.Accounts.GetAccountTopupDraft(ctx, acc))
	return out.Draft, err
}

func (p *client) UnbindState(ctx context.Context, user int64) (api.UnbindState, error) {
	return valueOf(p.c.Accounts.GetUserUnbindState(ctx, user))
}

func (p *client) ReissueState(ctx context.Context, user int64) (api.ReissueState, error) {
	return valueOf(p.c.Accounts.GetUserReissueState(ctx, user))
}

func (p *client) SetMenu(ctx context.Context, acc string, message int64) error {
	return p.c.Accounts.SetAccountMenu(ctx, acc, api.AddonMenuInputBody{MessageID: message})
}

func (p *client) SetCurrent(ctx context.Context, acc string, user int64) error {
	return p.c.Accounts.SetAccountCurrent(ctx, acc, api.AddonCurrentInputBody{User: user})
}

func (p *client) TagCampaign(ctx context.Context, acc, campaign string) error {
	_, err := p.c.Accounts.TagAccountCampaign(ctx, acc, api.AddonCampaignInputBody{Campaign: campaign})
	return err
}

func (p *client) Unbind(ctx context.Context, acc string, user, device int64) error {
	_, err := p.c.Accounts.UnbindAccountDevice(ctx, acc, user, device)
	return err
}

func (p *client) Reissue(ctx context.Context, acc string, user int64) error {
	_, err := p.c.Accounts.ReissueAccountUser(ctx, acc, user)
	return err
}

func (p *client) Unlink(ctx context.Context, user int64) error {
	return p.do(ctx, opUnlinkUser, api.Request{Path: []string{strconv.FormatInt(user, 10)}}, nil)
}

// do calls an operation by its id.
func (p *client) do(ctx context.Context, id string, r api.Request, out any) error {
	op, known := api.OperationOf(id)
	if !known {
		return errors.New("the SDK knows no operation " + id)
	}
	return p.c.Do(ctx, &op, r, out)
}

// valueOf is what a method of the SDK gave, the zero value beside an error.
func valueOf[T any](out *T, err error) (T, error) {
	if err != nil {
		var none T
		return none, err
	}
	return *out, nil
}
