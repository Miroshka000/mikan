package domain

import (
	"context"
	"testing"
	"time"

	"mikan/internal/panel/presets"
	"mikan/internal/proto"
)

// ownSiteNode adds a remote node with domain a.example.com and its own site, an inbound that
// shows the site, another on a site of the internet, and the node's relay on the own site.
func ownSiteNode(t *testing.T, s *Inbounds, now time.Time) (id int64, site string) {
	t.Helper()
	ctx := context.Background()
	id = remoteWithDomain(t, s.st, now, "B", "198.51.100.20", "a.example.com")
	port, err := ClaimSelfStealPort(ctx, s.st, id, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, NewInbound{NodeID: id, Preset: "trojan_reality", Dest: "a.example.com:443"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create(ctx, NewInbound{NodeID: id, Preset: "vless_reality_grpc", Dest: "shop.example.net:443"}); err != nil {
		t.Fatal(err)
	}
	n, err := s.st.Q.GetNode(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EnsureRelay(ctx, s.st.Q, n, now, nil); err != nil {
		t.Fatal(err)
	}
	return id, SelfStealDest(port)
}

// setDomain changes node id's domain as the API does and lets its own site follow.
func setDomain(t *testing.T, s *Inbounds, now time.Time, id int64, to string) {
	t.Helper()
	ctx := context.Background()
	prev, err := s.st.Q.GetNode(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	n, err := UpdateNode(ctx, s.st, id, NodePatch{Domain: &to}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FollowNodeDomain(ctx, n, prev.Domain); err != nil {
		t.Fatalf("follow %s: %v", to, err)
	}
}

// keptBy says whether the node's state keeps a template: a site on loopback passes only on
// the port of the node's own site, as desiredPin checks it.
func keptBy(t *testing.T, s *Inbounds, id int64, config string) bool {
	t.Helper()
	n, err := s.st.Q.GetNode(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	port, err := SelfStealPort(context.Background(), s.st.Q, n)
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := proto.Parse(config)
	if err != nil {
		t.Fatal(err)
	}
	return proto.Validate(tpl, proto.Options{SelfStealPort: port}) == nil
}

// A remote node's own site goes by the node's domain: when the domain changes, the inbounds
// and the relay that show the site ask it for the new name, or its certificate would not be
// theirs; when the domain is gone, so is the site, and they move off it rather than drop out
// of the node's state. The relay then takes the site of the node's protocols.
func TestFollowNodeDomain(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	_, s := inbounds(t, &now, nil)
	ctx := context.Background()
	id, site := ownSiteNode(t, s, now)

	setDomain(t, s, now, id, "b.example.com")
	own, other := find(t, s, id, "trojan"), find(t, s, id, "vless-grpc")
	if dest, names := destOf(t, own.Config); dest != site || len(names) != 1 || names[0] != "b.example.com" {
		t.Fatalf("the own site under the new name: %s %v", dest, names)
	}
	if dest, names := destOf(t, other.Config); dest != "shop.example.net:443" || names[0] != "shop.example.net" {
		t.Fatalf("a site of the internet: %s %v", dest, names)
	}
	r, err := s.st.Q.GetNodeRelay(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if dest, sni := RelayTargetOf(r); dest != site || sni != "b.example.com" || r.AutoSni == 0 {
		t.Fatalf("the relay: %s %s auto %d", dest, sni, r.AutoSni)
	}

	setDomain(t, s, now, id, "")
	own = find(t, s, id, "trojan")
	if dest, _ := destOf(t, own.Config); dest != presets.DefaultDest || !keptBy(t, s, id, own.Config) {
		t.Fatalf("no domain, no own site: %s, kept %v", dest, keptBy(t, s, id, own.Config))
	}
	if r, err = s.st.Q.GetNodeRelay(ctx, id); err != nil {
		t.Fatal(err)
	}
	if dest, _ := RelayTargetOf(r); dest != "shop.example.net:443" || !keptBy(t, s, id, r.Config) {
		t.Fatalf("the relay without the own site: %s", dest)
	}
}

// A relay the admin pointed at the node's own site keeps the admin's site under the new name;
// with the domain gone the site is no more, and the panel keeps the relay's site again.
func TestFollowNodeDomainAdminsRelay(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	_, s := inbounds(t, &now, nil)
	ctx := context.Background()
	id, site := ownSiteNode(t, s, now)
	if _, err := SetRelayTarget(ctx, s.st.Q, id, site, "a.example.com", false); err != nil {
		t.Fatal(err)
	}
	setDomain(t, s, now, id, "b.example.com")
	r, err := s.st.Q.GetNodeRelay(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if dest, sni := RelayTargetOf(r); dest != site || sni != "b.example.com" || r.AutoSni != 0 {
		t.Fatalf("the admin's relay: %s %s auto %d", dest, sni, r.AutoSni)
	}
	setDomain(t, s, now, id, "")
	if r, err = s.st.Q.GetNodeRelay(ctx, id); err != nil {
		t.Fatal(err)
	}
	if dest, _ := RelayTargetOf(r); dest == site || r.AutoSni == 0 {
		t.Fatalf("the admin's relay without the own site: %s auto %d", dest, r.AutoSni)
	}
}

// A node without a site of its own, a name that did not change, a node that had no name and
// the panel's own node leave everything as it is.
func TestFollowNodeDomainNothingToDo(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	_, s := inbounds(t, &now, nil)
	ctx := context.Background()
	id, _ := ownSiteNode(t, s, now)
	bare := remoteWithDomain(t, s.st, now, "C", "198.51.100.21", "c.example.com")
	check := func(name string, id int64, to, from string) {
		t.Helper()
		n, err := s.st.Q.GetNode(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		n.Domain = to
		if changed, err := s.FollowNodeDomain(ctx, n, from); err != nil || len(changed) != 0 {
			t.Errorf("%s: %d changed, %v", name, len(changed), err)
		}
	}
	check("no own site", bare, "d.example.com", "c.example.com")
	check("the same name", id, "A.example.com", "a.example.com")
	check("no former name", id, "b.example.com", "")
	check("the panel's node", 1, "", "panel.example.com")
}
