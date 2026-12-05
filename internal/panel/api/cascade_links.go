package api

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// How a node reaches the relays of its exits, one link each (relay_users.ip_version): the
// cascade window shows it by exit and sets it with the cascade.

// linkError is a refusal of the link at index i of a patch's exits.
type linkError struct {
	i   int
	err error
}

func (e *linkError) Error() string { return "exits[" + strconv.Itoa(e.i) + "]: " + e.err.Error() }
func (e *linkError) Unwrap() error { return e.err }

// field is the refusal as the UI reads it: the exit that is none of this node's, or the IP
// version the exit cannot take.
func (e *linkError) field() error {
	at := "body.exits[" + strconv.Itoa(e.i) + "]"
	switch {
	case errors.Is(e.err, domain.ErrNoLink), errors.Is(e.err, sql.ErrNoRows):
		return fieldErr(at+".node_id", "exit_not_found")
	case errors.Is(e.err, domain.ErrIPv6Unavailable):
		return fieldErr(at+".transport_ip_version", "ipv6_unavailable")
	case errors.Is(e.err, domain.ErrIPVersion):
		return fieldErr(at+".transport_ip_version", "ip_version_invalid")
	}
	return e.err
}

// setLinks sets how node src reaches each exit named, on the caller's transaction: IPv6
// alone only to an exit with an IPv6 address the panel knows of.
func (h *handlers) setLinks(ctx context.Context, q *db.Queries, src int64, links []CascadeLinkInput) error {
	for i, l := range links {
		x, err := q.GetNode(ctx, l.NodeID)
		if err == nil {
			err = domain.SetLinkTransport(ctx, q, src, l.NodeID, l.TransportIPVersion, h.nodeIPv6(x))
		}
		if err != nil {
			return &linkError{i: i, err: err}
		}
	}
	return nil
}

// exitTransports fills in how node src reaches each of its exits, whether IPv6 is there for
// the link and whether auto tries it first; nodes are all the panel's nodes.
func (h *handlers) exitTransports(ctx context.Context, src int64, nodes []db.Node, exits []CascadeExit) error {
	links, err := h.d.Store.Q.ListRelayLinksFrom(ctx, src)
	if err != nil {
		return err
	}
	version := make(map[int64]string, len(links))
	for _, l := range links {
		version[l.ExitNodeID] = l.IpVersion
	}
	byID := make(map[int64]db.Node, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	from := h.nodeIPv6(byID[src])
	for i := range exits {
		e := &exits[i]
		e.TransportIPVersion = domain.TransportView(version[e.NodeID])
		x, ok := byID[e.NodeID]
		if !ok {
			continue
		}
		host, err := domain.RelayHost(ctx, h.d.Settings, x)
		if err != nil {
			return err
		}
		to := h.nodeIPv6(x)
		e.IPv6Ready, e.AutoIPv6 = domain.IPv6Ready(from, to), domain.AutoIPv6(host, from, to)
	}
	return nil
}
