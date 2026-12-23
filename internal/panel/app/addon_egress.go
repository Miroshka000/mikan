package app

import (
	"context"

	"mikan/internal/panel/addons/egresspolicy"
	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/addons/v3settings"
	"mikan/internal/panel/settings"
)

// addonEgress has the panel keep the policy of what the addons may reach outside (spec §10.4), for the
// egress proxy and for net/fetch, while addons v3 are on. A change of a grant drops an installation
// from it (addonHooks), and what else changes it wakes the keeper: the host's report by itself, a save
// of the settings, a handshake, a changed grant and an update taken back through the types below.
func (w *wiring) addonEgress() {
	if !w.o.AddonsV3 || w.o.EgressPolicy == "" {
		return
	}
	w.p.addonEgress = egresspolicy.New(egresspolicy.Options{Store: w.st, Host: w.p.AddonHost, Settings: settings.Cached(w.st.Q, loopSettingsTTL),
		Subnet: w.o.AddonsSubnet, Dir: w.o.EgressPolicy, Spool: w.o.EgressSpool, Log: w.o.Log, Now: w.o.Now})
	w.p.addonV3Workers = append(w.p.addonV3Workers, w.p.addonEgress.Run)
}

// egressWatch is the host of addons v3 with the policy of egress made anew after what the host's report
// does not show: a handshake lifts the suspension an update was approved over, an update taken back may
// run already, and a changed grant opens hosts or closes them.
type egressWatch struct {
	*v3host.Host
	egress *egresspolicy.Keeper
}

func (w egressWatch) Handshaken(inst v3auth.Install) {
	w.egress.Wake()
	w.Host.Handshaken(inst)
}

func (w egressWatch) Retract(ctx context.Context, iid string) error {
	w.egress.Wake()
	return w.Host.Retract(ctx, iid)
}

func (w egressWatch) GrantsChanged() {
	w.egress.Wake()
	w.Host.GrantsChanged()
}

// toldHost is the host of addons v3 as the changes of a grant and the handshakes tell it.
type toldHost interface {
	v3auth.Host
	v3auth.HandshakeObserver
}

// watchedHost is Panel.addonV3Host, which is there, with the policy of egress and the holder of the bot
// following when there are those.
func (p *Panel) watchedHost() toldHost {
	var host toldHost = p.addonV3Host
	if p.addonEgress != nil {
		host = egressWatch{Host: p.addonV3Host, egress: p.addonEgress}
	}
	if p.BotHolder != nil {
		host = botWatch{toldHost: host, holder: p.BotHolder}
	}
	return host
}

// settledAddon is the addon as the settings tell it of a save, with the policy of egress made anew: a
// save opens hosts and closes them.
type settledAddon struct {
	*inbox.Control
	egress *egresspolicy.Keeper
}

func (a settledAddon) Wake() {
	a.egress.Wake()
	a.Control.Wake()
}

func (p *Panel) settledAddon() v3settings.Addon {
	if p.addonEgress == nil {
		return p.AddonControl
	}
	return settledAddon{Control: p.AddonControl, egress: p.addonEgress}
}
