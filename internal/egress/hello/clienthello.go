package hello

import (
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"golang.org/x/crypto/cryptobyte"

	"mikan/internal/egress"
)

// The extensions of a ClientHello the proxy reads. The rest passes as it is.
const (
	extServerName = 0x0000
	// extECH hides the name behind a public one (RFC 9849). A browser sends it filled with noise
	// (GREASE) where it has no key, and the two cannot be told apart. extESNI is its first draft.
	extECH  = 0xfe0d
	extESNI = 0xffce
)

// hostNameType is the type of the only names a server_name extension has ever had (RFC 6066, 3).
const hostNameType = 0

// asked is what a ClientHello says of the name it asks for.
type asked struct {
	name   string // as it came; "" when there is no server_name
	hidden bool   // it may ask for another one that only the server can read
}

// judge refuses a ClientHello, given as a handshake message, that does not ask for host in the
// clear.
func judge(message []byte, host string) error {
	a, ok := parse(message)
	switch {
	case !ok:
		return refuse(egress.CodeHelloInvalid)
	case a.hidden:
		return refuse(egress.CodeECH)
	case a.name == "":
		return refuse(egress.CodeSNIMissing)
	}
	if name, err := manifest.NormalizeHost(a.name); err != nil || name != host {
		return refuse(egress.CodeSNIMismatch)
	}
	return nil
}

// parse reads a ClientHello (RFC 8446, 4.1.2) as strictly as the name needs: every length fits,
// and nothing passes that two servers could read as two names. What the other extensions say is
// the server's to judge.
func parse(message []byte) (a asked, ok bool) {
	s := cryptobyte.String(message)
	var sessionID, suites, compression, exts cryptobyte.String
	if !s.Skip(messageHeader+2+32) || // the version and the random
		!s.ReadUint8LengthPrefixed(&sessionID) || !s.ReadUint16LengthPrefixed(&suites) ||
		!s.ReadUint8LengthPrefixed(&compression) {
		return a, false
	}
	if s.Empty() {
		return a, true // a client from before extensions
	}
	if !s.ReadUint16LengthPrefixed(&exts) || !s.Empty() {
		return a, false
	}
	seen := make(map[uint16]bool)
	for !exts.Empty() {
		var id uint16
		var body cryptobyte.String
		if !exts.ReadUint16(&id) || !exts.ReadUint16LengthPrefixed(&body) || seen[id] {
			return a, false
		}
		seen[id] = true
		switch id {
		case extServerName:
			if a.name, ok = hostName(body); !ok {
				return a, false
			}
		case extECH, extESNI:
			a.hidden = true
		}
	}
	return a, true
}

// hostName is the one name of a server_name extension. A second name or one of another type ends
// it: servers differ in which of them they take.
func hostName(body cryptobyte.String) (string, bool) {
	var list, name cryptobyte.String
	var nameType uint8
	if !body.ReadUint16LengthPrefixed(&list) || !body.Empty() ||
		!list.ReadUint8(&nameType) || nameType != hostNameType ||
		!list.ReadUint16LengthPrefixed(&name) || !list.Empty() || name.Empty() {
		return "", false
	}
	return string(name), true
}
