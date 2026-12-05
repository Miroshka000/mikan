package domain

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"mikan/internal/panel/presets"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// A remote node's own site (self-steal) goes by the node's domain: the node serves it on its
// certificate for that name, and the REALITY inbounds and the relay that show it ask it for
// that name. When the domain changes they follow it, or they would ask the site for a name
// its certificate lacks and their handshakes would fail until the tuner moved them. When the
// domain is gone, so is the site (SelfStealPort): they move off it rather than drop out of
// the node's state as templates that no longer hold.

// FollowNodeDomain moves the own site of remote node off its former domain from; node is the
// row after the change. The REALITY inbounds that show the site under from ask it for the new
// name; with no domain left every inbound on the site shows siteFor's site instead, else the
// stock site. The node's relay on the site follows the same way, and with no domain left the
// panel keeps the relay's site again. It returns the inbounds it changed; one that cannot be
// changed is left as it is, its error joined to the others.
func (s *Inbounds) FollowNodeDomain(ctx context.Context, node db.Node, from string) ([]db.Inbound, error) {
	if node.Address == "" || node.SelfStealPort == 0 {
		return nil, nil
	}
	from, to := siteName(from), OwnName(node)
	if from == "" || from == to {
		return nil, nil
	}
	ins, err := s.st.Q.ListNodeInbounds(ctx, node.ID)
	if err != nil {
		return nil, err
	}
	var changed []db.Inbound
	var errs []error
	for _, in := range ins {
		row, ok, err := s.followSite(ctx, node, in, from, to)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", in.Name, err))
		}
		if ok {
			changed = append(changed, row)
		}
	}
	if err := s.followRelay(ctx, node, from, to); err != nil {
		errs = append(errs, err)
	}
	return changed, errors.Join(errs...)
}

// followSite moves inbound in of node off its own site's former name from: to the site under
// the name to, or with to empty (no domain, no site) to siteFor's site or the stock one. ok
// is false for an inbound that stays as it is; one whose template does not parse does, the
// node's state leaves it out already.
func (s *Inbounds) followSite(ctx context.Context, node db.Node, in db.Inbound, from, to string) (row db.Inbound, ok bool, err error) {
	t, err := proto.Parse(in.Config)
	if err != nil {
		return db.Inbound{}, false, nil
	}
	dest, names := presets.Dest(t)
	if !onServer(dest) || !onPort(dest, int(node.SelfStealPort)) {
		return db.Inbound{}, false, nil
	}
	switch {
	case to == "":
		err = s.leaveOwnSite(ctx, node, t)
	case containsFold(names, from):
		err = presets.SetServerNames(t, renamed(names, from, to))
	default:
		return db.Inbound{}, false, nil
	}
	if err != nil {
		return db.Inbound{}, false, err
	}
	config := proto.Marshal(t)
	_, row, err = s.Update(ctx, in.ID, InboundPatch{Config: &config})
	return row, err == nil, err
}

// followRelay moves node's relay off its own site's former name from as FollowNodeDomain
// does the inbounds: to the name to, the admin's choice of the site kept; with to empty back
// to the panel, which gives it the site of the node's protocols (SetRelayAuto).
func (s *Inbounds) followRelay(ctx context.Context, node db.Node, from, to string) error {
	r, err := s.st.Q.GetNodeRelay(ctx, node.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	dest, sni := RelayTargetOf(r)
	if !onServer(dest) || !onPort(dest, int(node.SelfStealPort)) {
		return nil
	}
	switch {
	case to == "":
		_, err = SetRelayAuto(ctx, s.st.Q, node.ID)
	case strings.EqualFold(sni, from):
		_, err = SetRelayTarget(ctx, s.st.Q, node.ID, dest, to, r.AutoSni != 0)
	}
	return err
}

// renamed is names with from replaced by to, put first: the name subscriptions give clients.
// The former name is not kept: the site's certificate is for the new one.
func renamed(names []string, from, to string) []string {
	rest := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return strings.EqualFold(n, from) || strings.EqualFold(n, to) })
	return append([]string{to}, rest...)
}
