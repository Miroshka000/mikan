package subsrc

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"net/url"
	"strings"
	"sync"
)

// Only SMProxy's public encryption key is distributed. crypt2 wraps an import URL,
// not the subscription response, and provides no provider signature or access control.
const smproxyPublicKeyPEM = `-----BEGIN PUBLIC KEY-----
MIIBojANBgkqhkiG9w0BAQEFAAOCAY8AMIIBigKCAYEA0er4HtHHZXM0LV3XUyoi
26NdshuR/ypxRQpFGpwBXI6l4VWr6Leln+VG16OH1FaHLNhrSX3bPTlEi0ZsLiH1
D3WQsi7pFJsYl3/zBXHo/ExEfbJDcHWL+iW/xw2W5vCfAikKH0Rcikc4UpwE0Isp
v7PiAMHsBEBz6ymFIW8XGeWEJk/m9y3ve+TalimHXukQSiR9TrdRCHaoihi+PvxS
QZt0CVmiaLye3kEeZ0cP6SP8DQVA3FOLmrhv9Q9zoEn9w2bMFsZlpSQ4+sO9ekFJ
yv9lTc5vXATlNqrWw+yPlJFK9x6mRslVwfG8w6KfsEts2ywRgGifX/aWjGYBZ02K
6anJIAnr9EfXe/lzN5+mRfWGeR8cPO8tXB3RGrvpFfsL8v//xGoYAr38m93CIDIT
UQd3LvFgTo9xh1PAaSpQAziZZznPADqhH0SvYNbnWumbpGdk/yZjvxSsZfriavf3
4qIgAxdLrdXVp98f7cXiRR95bhoCPRyS+QaRZAP/pGlbAgMBAAE=
-----END PUBLIC KEY-----`

var errSMProxyLink = errors.New("smproxy_link")

var smproxyKey = sync.OnceValues(func() (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(smproxyPublicKeyPEM))
	if block == nil {
		return nil, errSMProxyLink
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, errSMProxyLink
	}
	key, ok := parsed.(*rsa.PublicKey)
	if !ok || key.N.BitLen() != 3072 || key.E != 65537 {
		return nil, errSMProxyLink
	}
	return key, nil
})

// smproxyCrypt is the published crypt2 wire format: kid8 + OAEP384 + nonce12 +
// AES-GCM ciphertext/tag16, unpadded base64url. OAEP/MGF1 use SHA-256, with no label.
// Every encoding uses fresh randomness, no network service or private app code.
func smproxyCrypt(source string, key *rsa.PublicKey) (string, error) {
	if err := smproxySource(source); err != nil {
		return "", err
	}
	if key == nil || key.N.BitLen() != 3072 {
		return "", errSMProxyLink
	}
	session := make([]byte, 32)
	if _, err := rand.Read(session); err != nil {
		return "", errSMProxyLink
	}
	wrapped, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, key, session, nil)
	if err != nil {
		return "", errSMProxyLink
	}
	block, err := aes.NewCipher(session)
	if err != nil {
		return "", errSMProxyLink
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return "", errSMProxyLink
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", errSMProxyLink
	}
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		return "", errSMProxyLink
	}
	kid := sha256.Sum256(der)
	payload := append(append(append([]byte{}, kid[:8]...), wrapped...), nonce...)
	payload = aead.Seal(payload, nonce, []byte(source), []byte("SMProxy crypt2"))
	return "smproxy://crypt2/" + base64.RawURLEncoding.EncodeToString(payload), nil
}

func smproxySource(source string) error {
	if source == "" || len(source) > 8192 || strings.ContainsFunc(source, func(r rune) bool { return r <= ' ' || r == 127 }) {
		return errSMProxyLink
	}
	u, err := url.Parse(source)
	if err != nil || u.Opaque != "" || u.User != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
		return errSMProxyLink
	}
	return nil
}

// smproxyLink is optional page metadata, enabled explicitly by an administrator.
// Errors hide only SMProxy's import button, never fail the subscription or fall back
// to plaintext after an explicit crypt2 choice. The ordinary subscription URL remains
// available on the page: encryption is convenient import protection, not DRM.
func smproxyLink(cfg Config, token string) (string, error) {
	if cfg.SMProxyCrypt == "" || cfg.SMProxyCrypt == "off" || cfg.SubBase == "" {
		return "", nil
	}
	if cfg.SMProxyCrypt != "crypt2" {
		return "", errSMProxyLink
	}
	key, err := smproxyKey()
	if err != nil {
		return "", err
	}
	return smproxyCrypt(cfg.SubBase+"/"+token, key)
}
