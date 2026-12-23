package app

import (
	"context"
	"fmt"
	"html"
	"strconv"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/egresslog"
	"mikan/internal/panel/addons/netfetch"
	"mikan/internal/textutil"
)

// addonNetFetch wires the requests the panel makes for the addons (spec §9.3). They go by the policy the
// egress proxy goes by, in memory: without one (addonEgress) nobody goes out. The names of the panel and
// of the hosts are resolved here a second time, as the proxy is another process.
func (w *wiring) addonNetFetch() {
	p := w.p
	policy := func(context.Context, string) *egress.Policy { return nil }
	panelNames := func() []string { return nil }
	if p.addonEgress != nil {
		policy = p.addonEgress.For
		panelNames = func() []string { return p.addonEgress.Policy().PanelNames() }
	}
	local := egress.NewLocal(egress.Options{Subnet: w.o.AddonsSubnet, Names: panelNames, Log: w.o.Log, Allowed: w.o.fetchAllowed})
	journal := egresslog.NewStore(w.st, w.o.Now)
	journal.OnExhausted(p.addonEgressExhausted)
	names := egress.NewNames(egress.NamesOptions{Closed: func(c egress.ClosedName) {
		p.tellAdminOfClosedNames(context.Background(), []egress.ClosedName{c}) // the request may end before the notice is out
	}})
	p.addonFetches = netfetch.NewRunner(netfetch.Options{Policy: policy, Local: local, Names: names, Journal: journal,
		Client: netfetch.Client{Roots: w.o.fetchRoots, Agent: "mikan-addons/" + w.o.Version}, Log: w.o.Log, Now: w.o.Now})
	if w.o.AddonsV3 {
		p.addonV3Workers = append(p.addonV3Workers, local.Run)
	}
}

// tellAdminOfFailedChecks tells the admin, in the chat connected for the panel's alerts, that the checks
// by the secret name of iid failed too often and are refused for now: somebody guesses the secret or
// sends the addon forged webhooks, or the secret is wrong (v3secrets.Uses.Verify). The addon's request
// does not wait for the alerts' round.
func (p *Panel) tellAdminOfFailedChecks(ctx context.Context, iid, name string) {
	if p.Gateway == nil || p.Alerts == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	key := "addon-verify/" + iid + "/" + name + "/" + strconv.FormatInt(p.now().Unix(), 10)
	p.Gateway.Go(func() { p.Alerts.Notify(ctx, key, failedChecksText(p.Gateway.Lang(ctx), iid, name)) })
}

// failedChecksText is the message in Telegram HTML.
func failedChecksText(lang, iid, name string) string {
	iid, name = html.EscapeString(iid), html.EscapeString(name)
	if textutil.Lang(lang).En() {
		return fmt.Sprintf("🔑 <b>Signatures sent to an addon do not match</b>\nAddon: %s\n"+
			"%d checks by its secret <code>%s</code> have failed within an hour. The panel refuses further checks until the hour is over.\n"+
			"Either the secret in the addon's settings is wrong, or somebody sends it forged requests.", iid, egress.VerifyFailuresMax, name)
	}
	return fmt.Sprintf("🔑 <b>Подписи запросов к аддону не сходятся</b>\nАддон: %s\n"+
		"За час не сошлось проверок по секрету <code>%s</code>: %d. Пока час не пройдёт, панель новые проверки отклоняет.\n"+
		"Либо в настройках аддона неверный секрет, либо кто-то шлёт ему поддельные запросы.", iid, name, egress.VerifyFailuresMax)
}
