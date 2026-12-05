package node

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"testing"

	"mikan/internal/nodeapi"
)

// The REALITY targets the panel gives start under the core: the own site on loopback (the
// panel's HTTPS next to its node, a remote node's own site) by address and by name, a public
// site by name, and an address the panel's checks take for public while the core does not.
// That one goes without public-dest (proto.Listener): with it the core would keep the
// listener down.
func TestRealityTargetsStartInTheCore(t *testing.T) {
	e, err := Start(Options{DataDir: t.TempDir(), Version: "test", Log: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.Apply(nodeapi.DesiredState{Revision: 99}) })
	certPEM, keyPEM := testCertPEM(t, "node.example.com")
	self := strconv.Itoa(freePortNumber(t))
	key := base64.RawURLEncoding.EncodeToString(newRealityInbound(t, "a1b2").priv.Bytes())
	dests := map[string]string{
		"own-site":    "127.0.0.1:" + self,
		"own-name":    "localhost:" + self,
		"public-name": "www.example.com:443",
		"test-net":    "203.0.113.5:443",
		"benchmark":   "198.18.0.1:443",
	}
	var ins []nodeapi.Inbound
	for name, dest := range dests {
		cfg := fmt.Sprintf(`{"type":"vless","reality-config":{"dest":%q,"private-key":%q,"short-id":["a1b2"],"server-names":["node.example.com"]}}`, dest, key)
		ins = append(ins, nodeapi.Inbound{Name: name, Listen: "127.0.0.1", Port: freePort(t), Config: []byte(cfg)})
	}
	selfPort, _ := strconv.Atoi(self)
	res, err := e.Apply(nodeapi.DesiredState{Revision: 1, Inbounds: ins, SelfStealPort: selfPort, SelfStealServe: true,
		TLS:   &nodeapi.TLSFiles{CertPEM: certPEM, KeyPEM: keyPEM},
		Slots: []nodeapi.Slot{{Name: "s1", UUID: "00000000-0000-4000-8000-000000000001", Secret: "x"}}})
	if err != nil {
		t.Fatal(err)
	}
	st := statusOf(res.Listeners)
	for name, dest := range dests {
		if !st[name].OK {
			t.Errorf("%s (dest %s) does not start: %+v", name, dest, st[name])
		}
	}
}
