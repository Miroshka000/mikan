package subsrc

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"mikan/internal/panel/billing"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subpage"
	"mikan/internal/sub/serve"
)

// AppState is what mikan's own app shows of its subscription (GET /<token>/app/state): the term,
// the traffic, the plan, the devices, the balance and where to renew. A field the panel has
// nothing for is left out.
type AppState struct {
	Name       string `json:"name"`
	Brand      string `json:"brand"`
	SupportURL string `json:"support_url,omitempty"`
	// State is what the subscription can do now: active, expiring, limited, expired, disabled.
	State     string     `json:"state"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"` // absent: it never ends
	ResetsAt  *time.Time `json:"resets_at,omitempty"`  // the traffic's next reset; absent: none
	Traffic   AppTraffic `json:"traffic"`
	Plan      *AppPlan   `json:"plan,omitempty"`
	Speed     int64      `json:"speed_limit,omitempty"` // Mbit/s each way; 0: no cap
	Devices   AppDevices `json:"devices"`
	// Balance is the internal balance of the Telegram account the subscription is linked to,
	// while the panel keeps balances; absent otherwise.
	Balance *AppBalance `json:"balance,omitempty"`
	// Renew is where the subscriber renews or buys more; absent: nowhere the panel knows of.
	Renew *AppRenew `json:"renew,omitempty"`
	// PaymentAccess is the renewal access of an expired subscription (domain.PaymentAccess), while
	// it lasts: the profile then has the one server that reaches the payment pages.
	PaymentAccess *AppPaymentAccess `json:"payment_access,omitempty"`
	// Reports: the panel takes problem reports (POST report).
	Reports bool `json:"reports"`
}

// AppTraffic is the subscription's main traffic in bytes.
type AppTraffic struct {
	Up    int64  `json:"up"`
	Down  int64  `json:"down"`
	Limit *int64 `json:"limit,omitempty"` // absent: unlimited
	// Extra is what is left in traffic packages, spent after Limit.
	Extra int64 `json:"extra,omitempty"`
	// Left is what is left of Limit and Extra; -1: unlimited.
	Left int64 `json:"left"`
}

// AppPlan is the subscription's tariff.
type AppPlan struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// AppDevices are the subscription's devices and the subscriber's rules of unbinding them.
type AppDevices struct {
	Binding bool        `json:"binding"` // devices are bound: the list and the unbinding mean something
	Limit   int         `json:"limit"`   // 0: no limit
	Mode    string      `json:"mode"`    // bound: the limit counts the bound devices; online: the ones online at once
	List    []AppDevice `json:"list"`
	Unbind  AppUnbind   `json:"unbind"`
}

// AppDevice is a bound device; This marks the one that asks (its X-Hwid).
type AppDevice struct {
	DeviceItem
	This bool `json:"this,omitempty"`
}

// AppUnbind is how the subscriber may unbind devices now (domain.UnbindRules, domain.UnbindState).
type AppUnbind struct {
	Off         bool       `json:"off,omitempty"` // only the admin unbinds
	Limit       int        `json:"limit"`         // unbinds allowed in Days; 0: no limit
	Days        int        `json:"days"`
	Left        int        `json:"left"`            // unbinds left now; -1: no limit
	After       *time.Time `json:"after,omitempty"` // the next unbind is allowed from then
	ReturnHours int        `json:"return_hours"`    // an unbound device may not bind again for this long; 0: at once, -1: until the admin lets it
}

// AppBalance is an amount in minor units of its currency.
type AppBalance struct {
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
}

// Where the subscriber renews (AppRenew.Via).
const (
	RenewWeb      = "web"      // the panel's web checkout, on the subscription page
	RenewTelegram = "telegram" // the panel's bot, with this subscription
	RenewSupport  = "support"  // the admin's support link: the panel sells nothing itself
)

// AppRenew is where the subscriber renews: a link the app opens outside itself.
type AppRenew struct {
	Via string `json:"via"`
	URL string `json:"url"`
}

// AppPaymentAccess is what is left of an expired subscription's renewal access.
type AppPaymentAccess struct {
	Until time.Time `json:"until"`
	Left  int64     `json:"left"` // bytes
}

// appState answers GET state.
func (h *Handler) appState(w http.ResponseWriter, r *http.Request, c appCall) {
	if h.appLimited(w, h.ownApps.stateLimit, c) {
		return
	}
	out, err := h.stateOf(r, c)
	if err != nil {
		h.log.Warn("subs: the app's state not read", "user", c.u.ID, "err", err)
		appFail(w, http.StatusInternalServerError, "internal")
		return
	}
	appJSON(w, http.StatusOK, out)
}

// stateOf is the state of c's subscription, in the appearance of its subscriber's group
// (Config.forGroup).
func (h *Handler) stateOf(r *http.Request, c appCall) (AppState, error) {
	ctx := r.Context()
	cfg, err := h.cfg(ctx)
	if err != nil {
		return AppState{}, err
	}
	sub, err := h.subscriptionOf(ctx, c.u, cfg)
	if err != nil {
		return AppState{}, err
	}
	user, err := sub.User(ctx)
	if err != nil {
		return AppState{}, err
	}
	out := stateBase(sub, user, h.now())
	if out.Devices, err = h.stateDevices(ctx, sub, c.hwid); err != nil {
		return AppState{}, err
	}
	if out.PaymentAccess, err = h.statePaymentAccess(ctx, sub, user.State); err != nil {
		return AppState{}, err
	}
	var sc billing.Config // nothing on sale without a shop
	if h.shop != nil {
		sc = h.shop.Config(ctx)
	}
	if out.Balance, err = h.stateBalance(ctx, c.u.ID, sc.Balance); err != nil {
		return AppState{}, err
	}
	if out.Renew, err = h.renewLink(r, sub, sc); err != nil {
		return AppState{}, err
	}
	return out, nil
}

// stateBase is what the subscription itself holds: its name, term, traffic and plan.
func stateBase(sub *subscription, user serve.User, now time.Time) AppState {
	u, cfg := sub.u, sub.cfg
	out := AppState{Name: u.Name, Brand: cfg.Brand, SupportURL: cfg.SupportURL, State: string(user.State), ExpiresAt: store.TimePtr(u.ExpiresAt),
		Traffic: AppTraffic{Up: u.UsedUp, Down: u.UsedDown, Limit: user.Limit, Left: user.Left}, Reports: cfg.ReportDays > 0}
	if u.TrafficLimit.Valid {
		out.Traffic.Extra = user.Grants
	}
	if t, ok := domain.NextReset(u, now); ok {
		out.ResetsAt = &t
	}
	if u.SpeedLimit.Valid {
		out.Speed = u.SpeedLimit.Int64
	}
	if u.TariffID.Valid {
		out.Plan = &AppPlan{ID: u.TariffID.Int64, Name: cfg.Tariffs[u.TariffID.Int64]}
	}
	return out
}

// stateDevices are the subscription's devices and the subscriber's rules of unbinding them. With
// binding off neither means anything: no device is listed, and only the admin unbinds.
func (h *Handler) stateDevices(ctx context.Context, sub *subscription, hwid string) (AppDevices, error) {
	u := sub.u
	out := AppDevices{Binding: sub.cfg.Binding, Mode: u.DeviceMode, List: []AppDevice{}, Unbind: AppUnbind{Off: true}}
	if u.DeviceLimit.Valid {
		out.Limit = int(u.DeviceLimit.Int64)
	}
	if !sub.cfg.Binding {
		return out, nil
	}
	list, err := h.stateBound(ctx, u.ID, hwid)
	if err != nil {
		return AppDevices{}, err
	}
	st := h.unbindStateOf(ctx, u.ID)
	out.List, out.Unbind = list, AppUnbind{Off: st.Rules.Off, Limit: st.Rules.Limit, Days: st.Rules.Days, Left: st.Left(), ReturnHours: st.Rules.ReturnHours}
	if !st.Next.IsZero() {
		out.Unbind.After = &st.Next
	}
	return out, nil
}

// stateBound are the devices bound to the subscription of userID as the subscription page and
// the apps list them, each with the bytes it used since it was bound. This marks the one bound by
// hwid, the asking app's X-Hwid; "" marks none, as on the page, which shows no device ids.
func (h *Handler) stateBound(ctx context.Context, userID int64, hwid string) ([]AppDevice, error) {
	devs, err := h.st.Q.ListBoundDevices(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(devs) == 0 {
		return []AppDevice{}, nil
	}
	rows, err := h.st.Q.ListBoundDeviceTraffic(ctx, userID)
	if err != nil {
		// The devices are listed without their bytes rather than not at all.
		h.warn("device-traffic", "subscription: the bound devices' traffic was not read", "err", err)
	}
	used := make(map[int64]int64, len(rows))
	for _, r := range rows {
		used[r.DeviceID] = r.Up + r.Down
	}
	out := make([]AppDevice, 0, len(devs))
	for _, d := range devs {
		item := DeviceItem{ID: d.ID, Name: d.Name, OS: d.Os, OSVersion: d.OsVersion, Model: d.Model, App: d.App, Shared: d.Hwid == "",
			CreatedAt: store.Time(d.CreatedAt), LastSeen: store.Time(d.LastSeen), Used: used[d.ID]}
		out = append(out, AppDevice{DeviceItem: item, This: d.Hwid != "" && d.Hwid == hwid})
	}
	return out, nil
}

// statePaymentAccess is what is left of an expired subscription's renewal access, on the
// conditions PaymentProfile serves its server on, but for the server's hosts; nil while there is
// none.
func (h *Handler) statePaymentAccess(ctx context.Context, sub *subscription, state serve.State) (*AppPaymentAccess, error) {
	u, pa := sub.u, sub.cfg.PaymentAccess
	if state != serve.StateExpired || !pa.Matches(sub.cfg.PaymentInbound) || !u.SlotID.Valid {
		return nil, nil
	}
	until, ok := pa.Window(u, h.now())
	if !ok {
		return nil, nil
	}
	used, err := h.st.Q.PaymentAccessTraffic(ctx, db.PaymentAccessTrafficParams{UserID: u.ID, ExpiredAt: u.ExpiresAt.Int64})
	if err != nil {
		return nil, err
	}
	left := pa.Remaining(used)
	if left == 0 {
		return nil, nil
	}
	return &AppPaymentAccess{Until: store.Time(until), Left: left}, nil
}

// stateBalance is the balance of the Telegram account the subscription of userID is linked to,
// while the panel keeps balances (bc); nil otherwise.
func (h *Handler) stateBalance(ctx context.Context, userID int64, bc billing.BalanceConfig) (*AppBalance, error) {
	if h.shop == nil || !bc.On() {
		return nil, nil
	}
	link, err := h.st.Q.GetTgLink(ctx, userID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, nil
	case err != nil:
		return nil, err
	}
	amount, err := h.shop.BalanceOf(ctx, link.TgID)
	if err != nil {
		return nil, err
	}
	return &AppBalance{Amount: amount, Currency: bc.Currency}, nil
}

// renewFacts is what decides where a subscriber renews (renewOf).
type renewFacts struct {
	selling   bool   // the panel sells (billing.Config.Enabled)
	website   bool   // and on the subscription page too (Config.Website): the web checkout
	shopBlock bool   // the subscriber's page shows its shop block, where the web checkout is
	webOffers bool   // the web checkout has a tariff the subscription renews with
	botOffers bool   // the bot has a tariff on sale
	botLink   string // the bot with this subscription; "" while the bot is off
	support   string // the admin's support link; "" without one
	root      string // the subscriptions' address, their secret path included (renewRoot)
	token     string // the subscription's
}

// renewOf is where the subscriber renews: the first there is of the web checkout on their
// subscription page, the bot with this subscription and the admin's support link; nil: none.
func renewOf(f renewFacts) *AppRenew {
	switch {
	case f.selling && f.website && f.shopBlock && f.webOffers:
		return &AppRenew{Via: RenewWeb, URL: f.root + "/" + f.token + "#shop"}
	case f.selling && f.botOffers && f.botLink != "":
		return &AppRenew{Via: RenewTelegram, URL: f.botLink}
	case f.support != "":
		return &AppRenew{Via: RenewSupport, URL: f.support}
	}
	return nil
}

// renewLink is where the subscriber of sub renews (renewOf), sc being what the panel sells by.
// What a choice needs is read only while no earlier one is made: the web checkout's offers while
// the page shows its shop, the bot's (and a link to it) while the web checkout does not take the
// subscriber.
func (h *Handler) renewLink(r *http.Request, sub *subscription, sc billing.Config) (*AppRenew, error) {
	ctx, u := r.Context(), sub.u
	f := renewFacts{selling: sc.Enabled, website: sc.Website, support: sub.cfg.SupportURL, root: renewRoot(r, sub.cfg.Config, u.SubToken), token: u.SubToken}
	if h.shop == nil || !f.selling {
		return renewOf(f), nil
	}
	if f.website {
		f.shopBlock = h.renewShopBlock(ctx, sub.cfg.Page)
	}
	if f.website && f.shopBlock {
		offers, _, err := h.shop.WebOffers(ctx, u)
		if err != nil {
			return nil, err
		}
		if f.webOffers = len(offers) > 0; f.webOffers {
			return renewOf(f), nil
		}
	}
	offers, _, err := h.shop.Offers(ctx)
	if err != nil {
		return nil, err
	}
	if f.botOffers = len(offers) > 0; f.botOffers {
		f.botLink = sub.Bot(ctx)
	}
	return renewOf(f), nil
}

// renewShopBlock: the page the subscriber sees, their group's own or the panel's, shows its shop
// block, where the web checkout is. A page whose settings do not read shows as the default one,
// shop and all (publicOf).
func (h *Handler) renewShopBlock(ctx context.Context, group int64) bool {
	page := subpage.Default()
	if h.pages != nil {
		var err error
		if page, err = h.pages.PageOf(ctx, group); err != nil {
			h.warn("renew-page", "subscription page: its settings were not read, the apps renew on the default page", "err", err)
		}
	}
	return slices.ContainsFunc(page.Blocks, func(b subpage.PageBlock) bool { return b.Type == "shop" && b.On })
}

// renewRoot is the subscriptions' address the renew link is on: the panel's own when it has one,
// otherwise the address the app asked at, without "/<token>/app/<name>" (subRootURL takes off
// one part only, the page's token).
func renewRoot(r *http.Request, cfg serve.Config, token string) string {
	if cfg.SubBase != "" {
		return subRootURL(r, cfg)
	}
	page := serve.PageURL(r)
	if i := strings.LastIndex(page, "/"+token+"/"); i > len("https://") {
		return page[:i]
	}
	return subRootURL(r, cfg)
}
