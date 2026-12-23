package keystore

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf16"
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

// keyMarks are what a private key given for something else has in it: the first line of a PEM, that
// line in base64, and the body of a PKCS #8 of Ed25519 without its public key and with it.
var keyMarks = []string{"-----BEGIN", "LS0tLS1CRUdJTi", "MC4CAQAwBQYDK2Vw", "MFECAQEwBQYDK2Vw"}

// ErrKeyInPlace is a private key where the path of its file, or anything else, belongs. The text
// itself is in no error: it would get into a log.
var ErrKeyInPlace = errors.New("a private key stands in the command line itself, where others may read it: " +
	"--key-file and key import take the path of its file, key import <ns> - takes the key from stdin, and in CI " + EnvKey + " holds it")

// IsKeyText says whether text, an argument of a command, has a private key in it.
func IsKeyText(text string) bool {
	return slices.ContainsFunc(keyMarks, func(mark string) bool { return strings.Contains(text, mark) })
}

// HasPrivateKey says whether a file has a PEM of a private key of any kind, in UTF-8 or in UTF-16.
func HasPrivateKey(b []byte) bool {
	return bytes.Contains(bytes.ReplaceAll(b, []byte{0}, nil), []byte(pemPKCS8))
}

// utf8Text is b in UTF-8 without a byte order mark: > of Windows PowerShell 5.1 writes UTF-16.
func utf8Text(b []byte) []byte {
	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		return b[3:]
	case bytes.HasPrefix(b, []byte{0xFF, 0xFE}):
		order = binary.LittleEndian
	case bytes.HasPrefix(b, []byte{0xFE, 0xFF}):
		order = binary.BigEndian
	default:
		return b
	}
	units := make([]uint16, 0, len(b)/2)
	for pair := range slices.Chunk(b[2:], 2) {
		if len(pair) == 2 {
			units = append(units, order.Uint16(pair))
		}
	}
	return []byte(string(utf16.Decode(units)))
}

// ParsePEM reads a private key of Ed25519 from a PEM of PKCS #8. No error has a part of it.
func ParsePEM(b []byte) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode(utf8Text(b))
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
	if IsKeyText(path) || strings.ContainsAny(path, "\r\n") {
		return nil, ErrKeyInPlace
	}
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
