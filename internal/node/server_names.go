package node

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"

	"mikan/internal/proto"
)

// strictNames puts server-names on listener l of a VLESS, Trojan or AnyTLS inbound on a
// certificate whose clients' names the panel sent (nodeapi.Inbound.ServerNames): those and
// the names of the certificate l serves. A template's own server-names stays, and REALITY
// keeps its names in reality-config. A certificate the node cannot read gives no names: the
// core refuses to start such a listener and says why.
func strictNames(l map[string]any, names []string, cert proto.Cert) {
	if len(names) == 0 {
		return
	}
	switch l["type"] {
	case "vless", "trojan", "anytls":
	default:
		return
	}
	_, reality := l["reality-config"]
	_, own := l["server-names"]
	if path, _ := l["certificate"].(string); reality || own || path == "" {
		return
	}
	certNames, _ := certDNSNames(cert.CertPath)
	if all := proto.ServerNames(names, certNames); len(all) > 0 {
		l["server-names"] = all
	}
}

// certDNSNames are the DNS names of the first certificate in the PEM file at path.
func certDNSNames(path string) ([]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	for block, rest := pem.Decode(raw); block != nil; block, rest = pem.Decode(rest) {
		if block.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		return c.DNSNames, nil
	}
	return nil, errors.New("no certificate in " + path)
}
