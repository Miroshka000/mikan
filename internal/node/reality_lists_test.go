package node

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/metacubex/mihomo/listener"

	"mikan/internal/nodeapi"
	"mikan/internal/proto"
)

// A REALITY template that names one server name and one short ID without a list, which the
// panel takes, becomes a listener the core takes too: the node hands it the lists as lists.
func TestRealityValuesAloneListen(t *testing.T) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	priv := base64.RawURLEncoding.EncodeToString(k.Bytes())
	in := nodeapi.Inbound{Name: "vless-reality", Port: "443",
		Config: []byte(`{"type":"vless","reality-config":{"dest":"www.example.com:443","private-key":"` + priv + `","server-names":"www.example.com","short-id":"a1b2"}}`)}
	l, err := listenerFor(in, []nodeapi.Slot{{Name: "s1", UUID: "00000000-0000-4000-8000-000000000001", Secret: "x"}}, proto.Cert{}, proto.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := listener.ParseListener(l); err != nil {
		t.Fatalf("the core refuses it: %v", err)
	}
	if k := realityKeyOf(in.Config); k == nil || len(k.shorts) != 1 {
		t.Fatalf("the router reads no short ID of it: %+v", k)
	}
}
