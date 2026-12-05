package nodesync

import (
	"context"
	"errors"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/release"
)

// selfStealSince is the first node version that serves its own site on loopback
// (nodeapi.DesiredState.SelfStealServe).
const selfStealSince = "0.5.2.1-rc.16"

// ServesSelfSteal says whether a node that reported version v serves its own site on
// loopback: a build with no release number (a developer's) does, a node that has not
// reported yet is not counted on.
func ServesSelfSteal(v string) bool {
	return v != "" && (!release.Valid(v) || release.AtLeast(v, selfStealSince))
}

// selfSteal is the REALITY target on the node's own domain in its state: the loopback port
// its inbounds may show (SelfStealPort) and whether the node serves it itself
// (SelfStealServe). The panel's own node shows the panel's HTTPS, which the panel serves.
// A remote node serves a site of its own once it is new enough and has a domain on a
// public certificate: the panel picks its port then, once (domain.ClaimSelfStealPort).
//
// The port is the database's, not anything the node says: right after the panel starts the
// node's version is not known yet, and a node that was given a port keeps it, or the
// inbounds that name it would drop out of the state the panel sends first. Only a node that
// reports an older version (put back by hand) is sent none.
func (s *Syncer) selfSteal(ctx context.Context, n db.Node) (port int, serve bool, err error) {
	if s.local {
		port, _, err = settings.Get[int](ctx, s.m.set, settings.KeyPanelPort)
		return port, false, err
	}
	version := s.version()
	if n.Domain == "" || version != "" && !ServesSelfSteal(version) {
		return 0, false, nil
	}
	if n.SelfStealPort > 0 {
		return int(n.SelfStealPort), true, nil
	}
	if version == "" || !s.publicCert() {
		return 0, false, nil
	}
	port, err = domain.ClaimSelfStealPort(ctx, s.m.st, n.ID, s.Health().HostPorts())
	if errors.Is(err, domain.ErrNoSelfStealPort) {
		s.log.Warn("the node's own site gets no port", "err", err)
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return port, true, nil
}

// version is what the node last reported of its version; "" until it did.
func (s *Syncer) version() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.nodeVersion
}

// publicCert says whether the node's certificate is one clients trust (no pin): its own
// site then shows what a site of its domain shows, where a self-signed one would stand out.
// A certificate that cannot be read is none: the state's own read of it, which follows in
// the same desiredPin, fails with the error.
func (s *Syncer) publicCert() bool {
	files, pin, err := s.tls()
	return err == nil && files != nil && pin == ""
}
