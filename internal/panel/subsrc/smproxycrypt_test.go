package subsrc

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mikan/internal/sub/serve"
)

func TestSMProxyCrypt2RoundTrip(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 3072)
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"https://vpn.example/sub/abc", "https://пример.рф:2096/sub/ABC?a=b+c&d=%2F#фрагмент"} {
		first, err := smproxyCrypt(source, &key.PublicKey)
		if err != nil {
			t.Fatal(err)
		}
		second, err := smproxyCrypt(source, &key.PublicKey)
		if err != nil || first == second {
			t.Fatal("fresh randomness required")
		}
		frame, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(first, "smproxy://crypt2/"))
		if err != nil || len(frame) != 8+384+12+len([]byte(source))+16 {
			t.Fatal("invalid frame")
		}
		der, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
		kid := sha256.Sum256(der)
		if !bytes.Equal(frame[:8], kid[:8]) {
			t.Fatal("key id")
		}
		session, err := rsa.DecryptOAEP(sha256.New(), rand.Reader, key, frame[8:392], nil)
		if err != nil {
			t.Fatal(err)
		}
		block, err := aes.NewCipher(session)
		if err != nil {
			t.Fatal(err)
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := gcm.Open(nil, frame[392:404], frame[404:], []byte("SMProxy crypt2"))
		if err != nil || string(plain) != source {
			t.Fatalf("round trip: %v", err)
		}
		frame[len(frame)-1] ^= 1
		if _, err = gcm.Open(nil, frame[392:404], frame[404:], []byte("SMProxy crypt2")); err == nil {
			t.Fatal("tampering accepted")
		}
	}
}

func TestSMProxyCrypt2BoundsAndPublicKey(t *testing.T) {
	key, err := smproxyKey()
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	if hex.EncodeToString(sum[:8]) != "b9e3c20a4eaedb4d" {
		t.Fatal("published key id changed")
	}
	for _, source := range []string{"", "javascript:alert(1)", "https://u:p@example.com/x", "https:///x", "https://example.com/a b", "https://example.com/a\nb", "https://example.com/" + strings.Repeat("a", 8192)} {
		if _, err := smproxyCrypt(source, key); err == nil {
			t.Errorf("invalid source accepted: %.40q", source)
		}
	}
	cfg := Config{Config: serve.Config{SubBase: "https://vpn.example/sub"}}
	for _, mode := range []string{"", "off", "crypt2", "unsupported"} {
		cfg.SMProxyCrypt = mode
		link, err := smproxyLink(cfg, "synthetic")
		switch mode {
		case "", "off":
			if err != nil || link != "" {
				t.Fatal("plain default changed")
			}
		case "crypt2":
			if err != nil || !strings.HasPrefix(link, "smproxy://crypt2/") {
				t.Fatal("missing crypt2")
			}
		default:
			if err == nil || link != "" {
				t.Fatal("unknown mode accepted")
			}
		}
	}
}

// The full Info route remains usable and omits the optional field when encryption is off.
func TestSMProxyCrypt2Info(t *testing.T) {
	st := openStore(t)
	u := newUser(t, st, 1)
	cfg := Config{Config: serve.Config{SubBase: "https://vpn.example/sub"}}
	h := NewHandler(st, func(context.Context) (Config, error) { return cfg, nil }, nil, time.Now, nil, false)
	for _, mode := range []string{"", "crypt2", "off"} {
		cfg.SMProxyCrypt = mode
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/"+u.SubToken+"/info", nil))
		var info Info
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &info) != nil {
			t.Fatalf("Info status %d", w.Code)
		}
		if mode == "crypt2" {
			if info.SMProxyLink == nil || !strings.HasPrefix(*info.SMProxyLink, "smproxy://crypt2/") || strings.Contains(*info.SMProxyLink, u.SubToken) {
				t.Fatal("encrypted field missing")
			}
		} else if info.SMProxyLink != nil {
			t.Fatal("off must preserve ordinary links")
		}
	}
	cfg.SMProxyCrypt = "crypt2"
	cfg.SubBase = "https://u:p@example.com"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/"+u.SubToken+"/info", nil))
	var info Info
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &info) != nil || info.SMProxyLink == nil || *info.SMProxyLink != "" {
		t.Fatal("optional failure must disable only encrypted import")
	}
}
