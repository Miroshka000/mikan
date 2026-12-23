package app

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"mikan/internal/panel/addons/egresslog"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
	"mikan/internal/textutil"
)

// usedBudget is a window of a budget that addons have used up.
type usedBudget struct {
	iids []string
	// scope counts the budget and has the mark that the admin was told; scopes are all that spend it.
	scope      string
	scopes     []string
	budget     string
	start, end time.Time
}

// addonCallExhausted hears of a call that answered 429 budget_exhausted (api.AddonGate.Exhausted).
func (p *Panel) addonCallExhausted(ctx context.Context, s v3auth.BudgetSpend) {
	p.tellAdminOfUsedBudget(ctx, usedBudget{iids: []string{s.IID}, scope: s.Scope, scopes: []string{s.Scope}, budget: s.Budget,
		start: s.WindowStart, end: s.WindowEnd()})
}

// addonEgressExhausted hears of addons that may send nothing more out today (egresslog.Store.OnExhausted).
func (p *Panel) addonEgressExhausted(ctx context.Context, x egresslog.Exhaustion) {
	p.tellAdminOfUsedBudget(ctx, usedBudget{iids: x.IIDs, scope: egresslog.ExhaustionScope, scopes: egresslog.ExhaustionScopes,
		budget: spec.BudgetEgress, start: x.Day, end: x.Day.AddDate(0, 0, 1)})
}

// tellAdminOfUsedBudget tells the admin, in the chat connected for the panel's alerts, of each addon
// that used up its budget, once a window (spec §4.6): the mark in the database lets one notice through,
// after a restart of the panel too. The caller's request does not wait for the alerts' round.
func (p *Panel) tellAdminOfUsedBudget(ctx context.Context, b usedBudget) {
	if p.Gateway == nil || p.Alerts == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	told, err := p.st.Q.MarkAddonBudgetsTold(ctx, db.MarkAddonBudgetsToldParams{Iids: b.iids, Scope: b.scope, UsedScopes: b.scopes,
		Budget: b.budget, WindowStart: b.start.Unix(), At: p.now().Unix()})
	if err != nil {
		p.log.Error("addons v3: the admin is not told of a used-up budget", "budget", b.budget, "scope", b.scope, "addons", b.iids, "err", err)
		return
	}
	for _, iid := range told {
		text := usedBudgetText(p.Gateway.Lang(ctx), iid, b)
		key, alerts := strings.Join([]string{"addon-budget", iid, b.scope, b.budget, strconv.FormatInt(b.start.Unix(), 10)}, "/"), p.Alerts
		p.Gateway.Go(func() { alerts.Notify(ctx, key, text) })
	}
}

// usedBudgetText is the message in Telegram HTML.
func usedBudgetText(lang, iid string, b usedBudget) string {
	iid, budget, scope := html.EscapeString(iid), html.EscapeString(b.budget), html.EscapeString(b.scope)
	until := b.end.UTC().Format("15:04") + " UTC"
	if textutil.Lang(lang).En() {
		title := "📊 <b>An addon has used up its budget</b>\nAddon: " + iid + "\n"
		if b.budget == spec.BudgetEgress {
			return title + fmt.Sprintf("It has sent out and received its day's traffic (<code>%s</code>). The panel lets nothing more of it out until %s.", budget, until)
		}
		return title + fmt.Sprintf("Budget: <code>%s</code> of the scope <code>%s</code>. The panel refuses such calls until %s.", budget, scope, until)
	}
	title := "📊 <b>Аддон исчерпал бюджет</b>\nАддон: " + iid + "\n"
	if b.budget == spec.BudgetEgress {
		return title + fmt.Sprintf("Он израсходовал суточный трафик наружу (<code>%s</code>). До %s панель его запросы наружу не пропускает.", budget, until)
	}
	return title + fmt.Sprintf("Бюджет: <code>%s</code> у права <code>%s</code>. До %s панель такие вызовы отклоняет.", budget, scope, until)
}
