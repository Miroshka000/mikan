package node

import (
	"crypto/tls"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"mikan/internal/nodeapi"
)

// The node's own site on loopback (nodeapi.DesiredState.SelfStealServe): the REALITY target
// of the inbounds that show the node's own domain. Whoever opens that domain without being a
// client is passed on here by REALITY and gets what a site of the domain gives: the node's
// certificate for the name, TLS 1.3 and HTTP/2, the front page or a plain 404. It listens on
// 127.0.0.1 alone: the inbounds dial it from inside the node, and nothing outside does.

// loopbackSite is the running listener of the node's own site.
type loopbackSite struct {
	port int
	ln   net.Listener // where it listens: 127.0.0.1 and the port
	srv  *http.Server
}

// setSelfSteal starts, moves or stops the node's own site as the state says. A port another
// program holds is kept for Health and tried again at the next Apply; the node goes on.
func (e *Engine) setSelfSteal(port int, serve bool) {
	e.selfStealMu.Lock()
	defer e.selfStealMu.Unlock()
	if !serve || port <= 0 {
		e.stopSelfSteal()
		e.selfStealStatus.Store(nil)
		return
	}
	if e.selfSteal != nil && e.selfSteal.port == port {
		return
	}
	e.stopSelfSteal()
	site, err := listenSite(port, e.front, e.log)
	if err != nil {
		e.selfStealStatus.Store(&nodeapi.PortStatus{Error: err.Error()})
		e.log.Warn("own site on loopback", "port", port, "err", err)
		return
	}
	e.selfSteal = site
	e.selfStealStatus.Store(&nodeapi.PortStatus{OK: true})
}

// stopSelfSteal closes the running site, its open connections with it. Call with
// selfStealMu held.
func (e *Engine) stopSelfSteal() {
	if e.selfSteal == nil {
		return
	}
	if err := e.selfSteal.srv.Close(); err != nil {
		e.log.Warn("own site on loopback: close", "err", err)
	}
	e.selfSteal = nil
}

// Close stops what the node serves beside its core: its own site on loopback.
func (e *Engine) Close() {
	e.setSelfSteal(0, false)
}

// listenSite serves f on 127.0.0.1:port over TLS, on the certificate f holds for the name a
// client asks for.
func listenSite(port int, f *frontPage, logger *slog.Logger) (*loopbackSite, error) {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	srv := &http.Server{
		Handler:           http.HandlerFunc(f.serve),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(io.Discard, "", 0), // a stranger's broken handshake is no news
	}
	cfg := &tls.Config{
		MinVersion:     tls.VersionTLS12,
		NextProtos:     []string{"h2", "http/1.1"},
		GetCertificate: f.certFor,
	}
	go func() {
		if err := srv.Serve(tls.NewListener(ln, cfg)); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Warn("own site on loopback stopped", "port", port, "err", err)
		}
	}()
	return &loopbackSite{port: port, ln: ln, srv: srv}, nil
}
