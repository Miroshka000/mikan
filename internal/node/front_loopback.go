package node

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/proto"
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
// program holds is kept for Health and tried again by RetrySelfSteal; the node goes on.
func (e *Engine) setSelfSteal(port int, serve bool) {
	e.selfStealMu.Lock()
	defer e.selfStealMu.Unlock()
	e.selfStealPort, e.selfStealOn = port, serve
	e.startSelfSteal()
}

// RetrySelfSteal starts the node's own site that a state asked for while another program held
// its port: the panel sends a state only when it changes, and the inbounds that show the site
// need it now. The node's ticker calls it.
func (e *Engine) RetrySelfSteal() {
	e.selfStealMu.Lock()
	defer e.selfStealMu.Unlock()
	if e.selfSteal == nil && e.selfStealOn && e.selfStealPort > 0 {
		e.startSelfSteal()
	}
}

// startSelfSteal brings the site in line with the port the state asked for. Call with
// selfStealMu held.
func (e *Engine) startSelfSteal() {
	port := e.selfStealPort
	if !e.selfStealOn || port <= 0 {
		e.stopSelfSteal()
		e.selfStealStatus.Store(nil)
		return
	}
	if e.selfSteal != nil && e.selfSteal.port == port {
		return
	}
	e.stopSelfSteal()
	site, err := listenSite(port, e.front, &e.selfStealNames, e.log)
	if err != nil {
		// The ticker tries every few seconds: a cause is logged once.
		if prev := e.selfStealStatus.Load(); prev == nil || prev.Error != err.Error() {
			e.log.Warn("own site on loopback", "port", port, "err", err)
		}
		e.selfStealStatus.Store(&nodeapi.PortStatus{Error: err.Error()})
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

// siteNames are the names the REALITY inbounds and the relay that show the node's own site
// (127.0.0.1 or localhost on SelfStealPort) send it, as their server-names have them.
func siteNames(st nodeapi.DesiredState) map[string]bool {
	if !st.SelfStealServe || st.SelfStealPort <= 0 {
		return nil
	}
	port := strconv.Itoa(st.SelfStealPort)
	names := map[string]bool{}
	add := func(config json.RawMessage) {
		t, err := proto.FromJSON(config)
		if err != nil {
			return
		}
		dest, serverNames := proto.RealityDest(t)
		host, p, err := net.SplitHostPort(dest)
		if err != nil || p != port || host != "127.0.0.1" && !strings.EqualFold(host, "localhost") {
			return
		}
		for _, n := range serverNames {
			// An empty one ("", ".") would answer a ClientHello with no name, which the
			// site refuses as any site of a domain does.
			if n = sniName(n); n != "" {
				names[n] = true
			}
		}
	}
	for _, in := range st.Inbounds {
		add(in.Config)
	}
	if st.Relay != nil {
		add(st.Relay.Config)
	}
	return names
}

// siteCert is the certificate the node's own site gives hello: certFor's, and for a name its
// REALITY inbounds show it under (names) the node's certificate even when that names other
// domains (an admin's own certificate). REALITY passes their clients' ClientHello on to the
// site and needs an answer to it, and its clients never read the names in the answer. Any
// other name is refused, as certFor refuses it.
func siteCert(f *frontPage, hello *tls.ClientHelloInfo, names *atomic.Pointer[map[string]bool]) (*tls.Certificate, error) {
	c, err := f.certFor(hello)
	if c != nil || err != nil {
		return c, err
	}
	if known := names.Load(); known != nil && (*known)[sniName(hello.ServerName)] {
		return f.cert.Load(), nil
	}
	return nil, nil
}

// listenSite serves f on 127.0.0.1:port over TLS, on the certificate siteCert gives the name a
// client asks for.
func listenSite(port int, f *frontPage, names *atomic.Pointer[map[string]bool], logger *slog.Logger) (*loopbackSite, error) {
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
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"h2", "http/1.1"},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			return siteCert(f, hello, names)
		},
	}
	go func() {
		if err := srv.Serve(tls.NewListener(ln, cfg)); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Warn("own site on loopback stopped", "port", port, "err", err)
		}
	}()
	return &loopbackSite{port: port, ln: ln, srv: srv}, nil
}
