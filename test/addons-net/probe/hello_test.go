//go:build linux

package main

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"slices"
	"testing"
	"time"
)

// helloRecord is the record crypto/tls writes first for cfg.
func helloRecord(t *testing.T, cfg *tls.Config) []byte {
	t.Helper()
	client, server := net.Pipe()
	defer server.Close()
	go func() {
		_ = tls.Client(client, cfg).HandshakeContext(t.Context())
		client.Close()
	}()
	_ = server.SetDeadline(time.Now().Add(5 * time.Second))
	record := make([]byte, 5)
	if _, err := io.ReadFull(server, record); err != nil {
		t.Fatal(err)
	}
	body := make([]byte, binary.BigEndian.Uint16(record[3:]))
	if _, err := io.ReadFull(server, body); err != nil {
		t.Fatal(err)
	}
	return slices.Concat(record, body)
}

var errSeen = errors.New("the hello was seen")

// serverSees is what a TLS server reads out of flight: the independent reader of the bytes
// the probe bends.
func serverSees(t *testing.T, flight []byte) *tls.ClientHelloInfo {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	go func() {
		_, _ = client.Write(flight)
		_, _ = io.Copy(io.Discard, client)
	}()
	var seen *tls.ClientHelloInfo
	cfg := &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		seen = h
		return nil, errSeen
	}}
	_ = server.SetDeadline(time.Now().Add(5 * time.Second))
	if err := tls.Server(server, cfg).HandshakeContext(t.Context()); !errors.Is(err, errSeen) {
		t.Fatalf("the server did not read the hello: %v", err)
	}
	return seen
}

func plainConfig(name string) *tls.Config {
	return &tls.Config{ServerName: name, InsecureSkipVerify: true}
}

func TestWithExtensionAddsOneAtTheEnd(t *testing.T) {
	record := helloRecord(t, plainConfig("allowed.test"))
	before := serverSees(t, record)
	// The server reads an ECH extension to the last byte, so the noise in it must have its form.
	noise, err := greaseECH()
	if err != nil {
		t.Fatal(err)
	}
	for typ, body := range map[uint16][]byte{extensionECH: noise, extensionESNI: {1, 2, 3}} {
		bent, err := withExtension(record, typ, body)
		if err != nil {
			t.Fatal(err)
		}
		if len(bent) != len(record)+4+len(body) {
			t.Errorf("%#x: %d bytes after %d", typ, len(bent), len(record))
		}
		after := serverSees(t, bent)
		if after.ServerName != "allowed.test" {
			t.Errorf("%#x: the name is %q", typ, after.ServerName)
		}
		if want := append(slices.Clone(before.Extensions), typ); !slices.Equal(after.Extensions, want) {
			t.Errorf("extensions %#x, want %#x", after.Extensions, want)
		}
	}
	if again := serverSees(t, record); !slices.Equal(again.Extensions, before.Extensions) {
		t.Error("the record given was changed")
	}
}

func TestWithExtensionTakesAClientHelloAlone(t *testing.T) {
	record := helloRecord(t, plainConfig("allowed.test"))
	serverHello := slices.Clone(record)
	serverHello[5] = 2
	for name, b := range map[string][]byte{
		"nothing":         nil,
		"plain text":      []byte("GET / HTTP/1.1\r\n\r\n"),
		"half a record":   record[:len(record)/2],
		"two records":     append(slices.Clone(record), record...),
		"another message": serverHello,
	} {
		if got, err := withExtension(b, extensionECH, nil); err == nil {
			t.Errorf("%s: bent into %d bytes", name, len(got))
		}
	}
}

func TestInRecordsCutsTheHello(t *testing.T) {
	record := helloRecord(t, plainConfig("allowed.test"))
	for _, size := range []int{1, 7, 100, len(record) - 5, 1 << 14} {
		cut := inRecords(record, size)
		var message []byte
		rest := cut
		for len(rest) > 0 {
			if !bytes.Equal(rest[:3], record[:3]) {
				t.Fatalf("size %d: a record starts with % x", size, rest[:3])
			}
			n := int(binary.BigEndian.Uint16(rest[3:]))
			if n == 0 || n > size {
				t.Fatalf("size %d: a record of %d", size, n)
			}
			message = append(message, rest[5:5+n]...)
			rest = rest[5+n:]
		}
		if !bytes.Equal(message, record[5:]) {
			t.Errorf("size %d: the message is not what it was", size)
		}
		if name := serverSees(t, cut).ServerName; name != "allowed.test" {
			t.Errorf("size %d: the server sees the name %q", size, name)
		}
	}
}

func TestECHConfigListHidesTheNameBehindThePublicOne(t *testing.T) {
	list, err := echConfigList("allowed.test")
	if err != nil {
		t.Fatal(err)
	}
	cfg := plainConfig("hidden.test")
	cfg.MinVersion = tls.VersionTLS13
	cfg.EncryptedClientHelloConfigList = list
	record := helloRecord(t, cfg)
	if bytes.Contains(record, []byte("hidden.test")) {
		t.Error("the hidden name is in the clear")
	}
	seen := serverSees(t, record)
	if seen.ServerName != "allowed.test" || !slices.Contains(seen.Extensions, extensionECH) {
		t.Errorf("the server sees %q with extensions %#x", seen.ServerName, seen.Extensions)
	}
}
