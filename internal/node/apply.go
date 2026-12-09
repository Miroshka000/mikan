package node

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/metacubex/mihomo/component/eventbus"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/listener"
	"github.com/metacubex/mihomo/tunnel"

	"mikan/internal/frontpage"
	"mikan/internal/fsutil"
	"mikan/internal/nodeapi"
	"mikan/internal/proto"
)

// rulesKey changes when routing rules need to be reloaded. Outbounds are keyed
// independently so a changed audience cannot close existing WARP connections.
func rulesKey(st nodeapi.DesiredState, rt routing) string {
	rules, sub := routingRules(st, rt.env.allowPrivate, rt.rules)
	// The clients pinned or given UDP sessions per destination are those the scoped
	// rules and the routing's rules name, so the rules cover them too.
	raw, _ := json.Marshal(struct {
		Rules []string
		Sub   map[string][]string
	}{rules, sub})
	return string(raw)
}

// outboundKey covers the outbounds of st: the routing's as the node writes them, with what
// the look at their names decided, not the addresses it got (an answer in another order must
// not close the WARP connections).
func outboundKey(st nodeapi.DesiredState, rt routing) string {
	raw, _ := json.Marshal(struct {
		Warp    *nodeapi.Warp
		Exits   []nodeapi.Exit
		Egress  string
		Proxies []map[string]any
		Groups  []map[string]any
	}{st.Warp, st.Exits, egressVersion(st), rt.proxies, rt.groups})
	return string(raw)
}

// Apply renders the desired state into mihomo listeners. Unchanged listeners keep their
// connections; policies and slots are updated in place.
func (e *Engine) Apply(st nodeapi.DesiredState) (nodeapi.ApplyResult, error) {
	private := e.lookupRouting(st)
	res, closeFilter, err := func() (nodeapi.ApplyResult, cascadeCloseFilter, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.apply(st, private)
	}()
	if err == nil {
		closeFilter.close()
	}
	return res, err
}

// apply is Apply with e.mu held; private are the routing's names that led to a private
// address (lookupRouting).
func (e *Engine) apply(st nodeapi.DesiredState, private map[string]bool) (nodeapi.ApplyResult, cascadeCloseFilter, error) {
	cert, customCerts, err := e.writeCerts(st)
	if err != nil {
		return nodeapi.ApplyResult{}, cascadeCloseFilter{}, err
	}
	front, err := e.writeFrontPage(st)
	if err != nil {
		return nodeapi.ApplyResult{}, cascadeCloseFilter{}, err
	}
	rt := planRouting(st, routeEnv{allowPrivate: e.allowPrivate, geo: e.geo.Load(), private: private})
	cfg, rejected, err := e.coreConfig(st, cert, customCerts, front, rt)
	if err != nil {
		return nodeapi.ApplyResult{}, cascadeCloseFilter{}, err
	}

	// Listeners are patched below; the way out (WARP and the rules that pick it) is
	// swapped only when it changed, so open connections keep their outbound otherwise.
	if key := outboundKey(st, rt); e.proxies == "" || key != e.proxies {
		defer e.replaceProxies(st, cfg, rt)()
		e.proxies = key
	}
	e.applyRules(st, cfg, rt)
	e.private, e.routeNames = private, rt.names
	e.routeShown.Store(&rt.status)
	e.setExitDNS(st, cfg, rt)

	// Before the listeners: a new one takes users under the guard the state asks for.
	e.setGuard(st.OwnPorts)
	e.tun.setPaymentHosts(st.PaymentAccess)
	e.applyAccess(st)
	closeFilter := diffCascadeClose(e.applied, st)
	closeFilter.captureRekeyed()
	statuses, recreated := e.listen(st, cfg, rejected)
	e.serveOwn(st)

	closeFilter.collect()
	e.applied, e.appliedAny = st, true
	e.listeners = map[string]nodeapi.ListenerStatus{}
	for _, s := range statuses {
		e.listeners[s.Name] = s
	}
	e.shown.Store(&shownState{listeners: statuses, revision: st.Revision})
	if err := e.saveState(st); err != nil {
		e.log.Error("save state", "err", err)
	}
	return nodeapi.ApplyResult{Revision: st.Revision, Recreated: recreated, Listeners: statuses}, closeFilter, nil
}

// writeCerts writes the node's certificate of st, for the inbounds that run on it, and the
// inbounds' own certificates.
func (e *Engine) writeCerts(st nodeapi.DesiredState) (proto.Cert, map[string]proto.Cert, error) {
	var cert proto.Cert
	if st.TLS != nil && st.TLS.CertPEM != "" {
		cert = proto.Cert{CertPath: filepath.Join(e.home, "tls", "node.crt"), KeyPath: filepath.Join(e.home, "tls", "node.key")}
		if err := fsutil.WriteFileAtomic(cert.CertPath, []byte(st.TLS.CertPEM), 0o600); err != nil {
			return proto.Cert{}, nil, err
		}
		if err := fsutil.WriteFileAtomic(cert.KeyPath, []byte(st.TLS.KeyPEM), 0o600); err != nil {
			return proto.Cert{}, nil, err
		}
	}
	e.cert = cert
	customCerts, err := e.writeInboundCerts(st.Inbounds)
	if err != nil {
		return proto.Cert{}, nil, err
	}
	return cert, customCerts, nil
}

// writeFrontPage puts the front page of st in place, and gives the file of it for the
// inbounds on an HTTP transport (fallback-page; "" for none); the router's names get it from
// the page held in memory (front.go).
func (e *Engine) writeFrontPage(st nodeapi.DesiredState) (string, error) {
	frontpage.SetSeed(st.FrontSeed)
	frontpage.SetCustom([]byte(st.FrontHTML))
	site := make([]frontpage.SiteFile, 0, len(st.FrontFiles))
	for _, f := range st.FrontFiles {
		site = append(site, frontpage.SiteFile{Path: f.Path, Type: f.Type, Data: f.Data})
	}
	frontpage.SetSite(site)
	page := frontpage.Page(st.FrontPage)
	if page == nil {
		return "", nil
	}
	dir := filepath.Join(e.home, "front")
	front := filepath.Join(dir, frontFile(st.FrontPage, page))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := fsutil.WriteFileAtomic(front, page, 0o644); err != nil {
		return "", err
	}
	// The pages of before: an inbound that still runs with one has read it already.
	if old, err := os.ReadDir(dir); err == nil {
		for _, f := range old {
			if f.Name() != filepath.Base(front) {
				_ = os.Remove(filepath.Join(dir, f.Name()))
			}
		}
	}
	return front, nil
}

// coreConfig is the core's config of st, and the listeners of it left out (rejected); a state
// the core does not take is invalid_state.
func (e *Engine) coreConfig(st nodeapi.DesiredState, cert proto.Cert, customCerts map[string]proto.Cert, front string, rt routing) (*config.Config, []nodeapi.ListenerStatus, error) {
	raw, rejected, err := buildConfigCerts(st, cert, customCerts, front, rt)
	if err != nil {
		return nil, nil, &nodeapi.Error{Code: "invalid_state", Message: err.Error()}
	}
	cfg, err := executor.ParseWithBytes(raw)
	if err == nil {
		err = guardDials(cfg.Proxies, e.allowPrivate)
	}
	if err != nil {
		return nil, nil, &nodeapi.Error{Code: "invalid_state", Message: err.Error()}
	}
	return cfg, rejected, nil
}

// applyRules gives the core the routing rules of cfg when they changed (rulesKey).
func (e *Engine) applyRules(st nodeapi.DesiredState, cfg *config.Config, rt routing) {
	key := rulesKey(st, rt)
	if key == e.routes {
		return
	}
	installDestinationChecks(cfg.Rules, scopedSubjects(st, "network"))
	// A client the new rules decide for gets UDP sessions per destination before the
	// rules apply, and keeps them until no rule does.
	udp := udpSubjects(st, rt)
	if udp != nil {
		e.tun.udpSubjects.Store(udp)
	}
	tunnel.UpdateRules(cfg.Rules, cfg.SubRules, cfg.RuleProviders)
	if udp == nil {
		e.tun.udpSubjects.Store(nil)
	}
	e.routes = key
}

// setExitDNS gives the core the DNS of cfg its exits resolve with, when it changed.
func (e *Engine) setExitDNS(st nodeapi.DesiredState, cfg *config.Config, rt routing) {
	key := exitDNSKey(st.DNS, rt.sniff)
	if key == e.exitDNS {
		return
	}
	if err := applyExitDNS(cfg); err != nil {
		e.log.Error("exit dns", "err", err)
		return
	}
	e.exitDNS = key
}

// applyAccess gives the registry and the node's own locks what st says of who gets in and
// how: the slots and their policies, shaping, torrents, filters, the pools and the listeners
// of users, the redirect of plain HTTP, the API's lock and the detail of the statistics.
func (e *Engine) applyAccess(st nodeapi.DesiredState) {
	slots := st.Slots
	if st.PaymentAccess != nil {
		slots = slices.Concat(slots, st.PaymentAccess.Slots)
	}
	e.Reg.SetSlots(slots)
	e.Reg.SetShaping(st.Shaping)
	e.Reg.SetPolicies(st.Epoch, st.Policies)
	e.Reg.SetShared(sharedListeners(st))
	e.Reg.SetTorrent(st.Torrent)
	e.Reg.SetIngress(st.Filters)
	e.setRedirect(st.HTTPRedirect)
	e.apiLock().set(st.APIAllow)
	e.apiLock().setPanel(st.PanelURL)
	e.Reg.SetDetail(st.Detail)
	pools := map[string]string{}
	for _, in := range st.Inbounds {
		if in.Pool != "" {
			pools[in.Name] = in.Pool
		}
	}
	e.Reg.SetPools(pools)
	e.Reg.SetInbounds(userListeners(st))
}

// listen patches the core's listeners to cfg's, rejected being the ones left out of it: the
// status of each in the order of their names, and the names of those started anew. The core
// gives a listener whose users alone changed the new users in place, so the connections of
// everyone else stay; only what it started anew counts as recreated.
func (e *Engine) listen(st nodeapi.DesiredState, cfg *config.Config, rejected []nodeapi.ListenerStatus) (statuses []nodeapi.ListenerStatus, recreated []string) {
	failed, started := e.patchListeners(cfg.Listeners)
	listening := map[string]C.InboundListener{}
	statuses = make([]nodeapi.ListenerStatus, 0, len(cfg.Listeners))
	for name, l := range cfg.Listeners {
		ls := nodeapi.ListenerStatus{Name: name, OK: true}
		if msg, bad := failed[name]; bad {
			ls = listenFailed(name, msg)
		} else {
			listening[name] = l
		}
		statuses = append(statuses, ls)
	}
	e.closePaymentConnections(st.PaymentAccess)
	statuses = append(statuses, rejected...)
	// A listener that failed to bind stays registered under its old, closed instance in
	// the core and would be skipped as "unchanged" next time; re-patching without it
	// forgets it.
	if len(listening) != len(cfg.Listeners) {
		listener.PatchInboundListeners(listening, e.tun, true)
	}
	sort.Slice(statuses, func(i, j int) bool { return statuses[i].Name < statuses[j].Name })
	recreated = make([]string, 0, len(started))
	for name := range started {
		recreated = append(recreated, name)
	}
	sort.Strings(recreated)
	return statuses, recreated
}

// serveOwn sets what the node serves of its own by st: the front page, its own site and the
// SNI router.
func (e *Engine) serveOwn(st nodeapi.DesiredState) {
	if e.front == nil {
		e.front = newFrontPage()
	}
	e.front.set(st.FrontPage, st.TLS)
	// The certificate is in place: the node's own site may answer with it, also for the names
	// its REALITY inbounds show it under.
	names := siteNames(st)
	e.selfStealNames.Store(&names)
	e.setSelfSteal(st.SelfStealPort, st.SelfStealServe)
	e.setRouter(st.Router, st.Inbounds)
}

// replaceProxies puts the outbounds of cfg (of st, rt) in place of the core's; the kept results
// of the checks through the old ones go. It returns what ends the switch once the apply is
// done: the old groups' health checks stop, WARP's WireGuard device closes (it would keep its
// socket and goroutines), and so does an exit or an external proxy the state dropped or
// changed, with its transport; then the new groups' health checks start. One that stayed the
// same is left to the core, which closes it once its last connection is gone: closing it here
// would cut the connections it still carries.
func (e *Engine) replaceProxies(st nodeapi.DesiredState, cfg *config.Config, rt routing) func() {
	old, oldGroups := tunnel.Proxies(), tunnel.Providers()
	prev, next := e.proxyCfg, proxyConfigs(st, rt)
	tunnel.UpdateProxies(cfg.Proxies, cfg.Providers)
	e.proxyCfg = next
	e.warpMu.Lock()
	e.warp = nodeapi.WarpStatus{}
	e.warpState = ""
	e.probes = nil
	e.warpGen++
	e.warpMu.Unlock()
	return func() {
		for _, pd := range oldGroups {
			if c, ok := pd.(io.Closer); ok {
				_ = c.Close()
			}
		}
		for name, p := range old {
			if name != warpProxy && (prev[name] == "" || prev[name] == next[name]) {
				continue
			}
			if c, ok := p.Adapter().(io.Closer); ok {
				_ = c.Close()
			}
		}
		// Only now: a check dials at once, and its dial reads the core's resolver, which the
		// apply sets after the outbounds (applyExitDNS) without a lock.
		for name, pd := range cfg.Providers {
			if err := pd.Initial(); err != nil {
				e.log.Warn("group health checks", "group", name, "err", err)
			}
		}
	}
}

// proxyConfigs are the configs of the exits and external proxies of st, by name.
func proxyConfigs(st nodeapi.DesiredState, rt routing) map[string]string {
	out := make(map[string]string, len(st.Exits)+len(rt.proxies))
	for _, x := range st.Exits {
		out[x.Name] = string(x.Proxy)
	}
	for _, p := range rt.proxies {
		raw, _ := json.Marshal(p)
		name, _ := p["name"].(string)
		out[name] = string(raw)
	}
	return out
}

func (e *Engine) writeInboundCerts(inbounds []nodeapi.Inbound) (map[string]proto.Cert, error) {
	tlsDir := filepath.Join(e.home, "tls")
	out := map[string]proto.Cert{}
	keep := map[string]bool{"node.crt": true, "node.key": true}
	for _, in := range inbounds {
		if in.TLSCertPEM == "" || in.TLSKeyPEM == "" {
			continue
		}
		sum := sha256.Sum256([]byte(in.Name))
		tag := "in-" + hex.EncodeToString(sum[:8])
		crtName, keyName := tag+".crt", tag+".key"
		keep[crtName], keep[keyName] = true, true
		crtPath, keyPath := filepath.Join(tlsDir, crtName), filepath.Join(tlsDir, keyName)
		if err := fsutil.WriteFileAtomic(crtPath, []byte(in.TLSCertPEM), 0o600); err != nil {
			return nil, err
		}
		if err := fsutil.WriteFileAtomic(keyPath, []byte(in.TLSKeyPEM), 0o600); err != nil {
			return nil, err
		}
		out[in.Name] = proto.Cert{CertPath: crtPath, KeyPath: keyPath}
	}
	if entries, err := os.ReadDir(tlsDir); err == nil {
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), "in-") && !keep[ent.Name()] {
				_ = os.Remove(filepath.Join(tlsDir, ent.Name()))
			}
		}
	}
	return out, nil
}

// inboundStates is the mask of the core's listener events.
var inboundStates = func() eventbus.Mask {
	m, err := eventbus.ParseTypes(eventbus.TypeInboundState)
	if err != nil {
		panic(err)
	}
	return m
}()

// patchListeners puts ls in place of the running listeners and reports what the core did:
// the listeners that failed to listen, with the error, and those it started anew (not the
// ones that kept running, users updated in place). The core publishes the events of a
// patch while it runs, so all of them are in the subscription once it returns.
func (e *Engine) patchListeners(ls map[string]C.InboundListener) (failed map[string]string, started map[string]bool) {
	// Each listener gives at most a stop and a start or failure; old ones dropped, a stop.
	sub := eventbus.Subscribe(inboundStates, 4*len(ls)+64)
	defer sub.Close()
	listener.PatchInboundListeners(ls, e.tun, true)
	failed, started = map[string]string{}, map[string]bool{}
	for {
		select {
		case ev := <-sub.C():
			st, ok := ev.Data.(eventbus.InboundState)
			if !ok {
				continue
			}
			switch st.State {
			case eventbus.InboundFailed:
				failed[st.Inbound] = st.Error
				delete(started, st.Inbound)
			case eventbus.InboundStarted:
				started[st.Inbound] = true
				delete(failed, st.Inbound)
			}
		default:
			if n := sub.TakeDropped(); n > 0 {
				e.log.Warn("listener events lost; listener errors may be missing", "dropped", n)
			}
			return failed, started
		}
	}
}

// listenFailed is the status of a listener that could not bind. A port another program
// holds is named by a code, not left to the OS's wording: the panel moves such an inbound.
func listenFailed(name, msg string) nodeapi.ListenerStatus {
	ls := nodeapi.ListenerStatus{Name: name, Error: msg}
	if nodeapi.AddrInUse(msg) {
		ls.Code = nodeapi.ListenerAddrInUse
	}
	return ls
}

// frontFile is the name of the file of the page kind: the template's name with a mark of
// the page's own bytes. The core reads the file when an inbound starts and not again, so a
// page that changes (another template, the installation's seed arriving after a start with
// the state of before) must be another file: the inbounds' config changes with the name, and
// they start anew with the new page.
func frontFile(kind string, page []byte) string {
	sum := sha256.Sum256(page)
	return strings.TrimSuffix(frontpage.File(kind), ".html") + "-" + hex.EncodeToString(sum[:6]) + ".html"
}
