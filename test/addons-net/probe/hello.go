//go:build linux

package main

import (
	"crypto/ecdh"
	"crypto/rand"
	"errors"

	"golang.org/x/crypto/cryptobyte"
)

// The extensions that hide the name a client asks for: Encrypted ClientHello, which a browser
// sends with noise in it (GREASE) where it has no key for the server, and ESNI, its draft.
const (
	extensionECH  uint16 = 0xfe0d
	extensionESNI uint16 = 0xffce
)

const (
	recordHeader          = 5
	recordHandshake uint8 = 22
	messageHello    uint8 = 1
	// recordMax is the most a TLS record may carry.
	recordMax = 1 << 14
)

var errNotHello = errors.New("not one TLS record with a ClientHello")

// withExtension is record, the first one of a TLS client, with one more extension at the end of
// its ClientHello. The handshake that began with the record cannot come to its end: the
// server goes by the bytes it got, the client by the ones it wrote.
func withExtension(record []byte, typ uint16, body []byte) ([]byte, error) {
	in := cryptobyte.String(record)
	var contentType, messageType uint8
	var version uint16
	var message, hello cryptobyte.String
	if !in.ReadUint8(&contentType) || contentType != recordHandshake || !in.ReadUint16(&version) ||
		!in.ReadUint16LengthPrefixed(&message) || !in.Empty() ||
		!message.ReadUint8(&messageType) || messageType != messageHello ||
		!message.ReadUint24LengthPrefixed(&hello) || !message.Empty() {
		return nil, errNotHello
	}
	// The version and the random, then the session id, the cipher suites and the compression
	// methods, each behind its length.
	rest := hello
	var sessionID, suites, compression, extensions cryptobyte.String
	if !rest.Skip(2+32) || !rest.ReadUint8LengthPrefixed(&sessionID) || !rest.ReadUint16LengthPrefixed(&suites) ||
		!rest.ReadUint8LengthPrefixed(&compression) {
		return nil, errNotHello
	}
	head := hello[:len(hello)-len(rest)]
	if !rest.ReadUint16LengthPrefixed(&extensions) || !rest.Empty() {
		return nil, errNotHello
	}

	var out cryptobyte.Builder
	out.AddUint8(contentType)
	out.AddUint16(version)
	out.AddUint16LengthPrefixed(func(message *cryptobyte.Builder) {
		message.AddUint8(messageType)
		message.AddUint24LengthPrefixed(func(hello *cryptobyte.Builder) {
			hello.AddBytes(head)
			hello.AddUint16LengthPrefixed(func(list *cryptobyte.Builder) {
				list.AddBytes(extensions)
				list.AddUint16(typ)
				list.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes(body) })
			})
		})
	})
	return out.Bytes()
}

// inRecords is the message of record cut into records of at most size bytes, 1 to recordMax.
func inRecords(record []byte, size int) []byte {
	head, message := record[:recordHeader-2], record[recordHeader:]
	out := make([]byte, 0, len(message)+recordHeader*(len(message)/size+1))
	for len(message) > 0 {
		n := min(size, len(message))
		out = append(out, head...)
		out = append(out, byte(n>>8), byte(n))
		out = append(out, message[:n]...)
		message = message[n:]
	}
	return out
}

// greaseECH is the body of an ECH extension as a browser fills it with noise: an outer hello
// under HKDF-SHA256 and AES-128-GCM for a config, a key and a payload that are no one's.
func greaseECH() ([]byte, error) {
	noise := make([]byte, 1+32+144)
	_, _ = rand.Read(noise) // it does not fail, it ends the program
	var b cryptobyte.Builder
	b.AddUint8(0) // an outer ClientHello
	b.AddUint16(hpkeHKDFSHA256)
	b.AddUint16(hpkeAES128GCM)
	b.AddUint8(noise[0]) // the config's id
	b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes(noise[1:33]) })
	b.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes(noise[33:]) })
	return b.Bytes()
}

// What an ECH config is made of (RFC 9849, RFC 9180).
const (
	hpkeX25519     uint16 = 0x0020
	hpkeHKDFSHA256 uint16 = 0x0001
	hpkeAES128GCM  uint16 = 0x0001
	// echMaxName is what the hidden name is padded to.
	echMaxName uint8 = 32
)

// echConfigList is what a client hides a name with, as a server of publicName would publish it:
// crypto/tls then asks for publicName in the clear and for its own ServerName under the key
// here. No server has the key, and the one that answers answers as publicName.
func echConfigList(publicName string) ([]byte, error) {
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	var out cryptobyte.Builder
	out.AddUint16LengthPrefixed(func(list *cryptobyte.Builder) {
		list.AddUint16(extensionECH)
		list.AddUint16LengthPrefixed(func(config *cryptobyte.Builder) {
			config.AddUint8(1) // the config's id
			config.AddUint16(hpkeX25519)
			config.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes(key.PublicKey().Bytes()) })
			config.AddUint16LengthPrefixed(func(b *cryptobyte.Builder) {
				b.AddUint16(hpkeHKDFSHA256)
				b.AddUint16(hpkeAES128GCM)
			})
			config.AddUint8(echMaxName)
			config.AddUint8LengthPrefixed(func(b *cryptobyte.Builder) { b.AddBytes([]byte(publicName)) })
			config.AddUint16(0) // no extensions
		})
	})
	return out.Bytes()
}
