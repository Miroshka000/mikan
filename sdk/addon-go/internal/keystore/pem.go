package keystore

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// The types of PEM blocks a private key comes in.
const (
	pemPKCS8     = "PRIVATE KEY"
	pemEncrypted = "ENCRYPTED PRIVATE KEY"
)

// pemMax bounds a file with a key: one of Ed25519 takes some 120 bytes.
const pemMax = 16 << 10

var errEncrypted = errors.New("the key is under a password, which mikan-addon does not take: " +
	"decrypt it with openssl pkey -in <file> and pass it on by a pipe (key import <ns> -)")

// ParsePEM reads a private key of Ed25519 from a PEM of PKCS #8. No error has a part of it.
func ParsePEM(b []byte) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, errors.New("no PEM with a private key: it starts with a line -----BEGIN " + pemPKCS8 + "-----")
	}
	switch {
	case block.Type == pemEncrypted || strings.Contains(block.Headers["Proc-Type"], "ENCRYPTED"):
		return nil, errEncrypted
	case block.Type != pemPKCS8:
		return nil, fmt.Errorf("the PEM has no %q block of PKCS #8, as openssl genpkey -algorithm ed25519 writes it", pemPKCS8)
	}
	return parsePKCS8(block.Bytes)
}

// ReadPEM is ParsePEM of all of r.
func ReadPEM(r io.Reader) (ed25519.PrivateKey, error) {
	b, err := io.ReadAll(io.LimitReader(r, pemMax+1))
	if err != nil {
		return nil, err
	}
	if len(b) > pemMax {
		return nil, fmt.Errorf("longer than %d bytes, which no key is", pemMax)
	}
	return ParsePEM(b)
}

// ReadFile is ReadPEM of a file.
func ReadFile(path string) (ed25519.PrivateKey, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	key, err := ReadPEM(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return key, nil
}

// MarshalPEM writes key as ParsePEM reads it.
func MarshalPEM(key ed25519.PrivateKey) ([]byte, error) {
	der, err := marshalPKCS8(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: pemPKCS8, Bytes: der}), nil
}

func marshalPKCS8(key ed25519.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, errors.New("not a private key of Ed25519")
	}
	return der, nil
}

func parsePKCS8(der []byte) (ed25519.PrivateKey, error) {
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, errors.New("the private key is damaged: it is no PKCS #8")
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("the private key is not of Ed25519, the one kind mikan takes")
	}
	return key, nil
}
