package api

import (
	"context"
	cryptohmac "crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"sync"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

const relayProofSetting = "sub_relay_proof_key"

// A key which previously authenticated may ask whether it was revoked. The ticket
// grants only that diagnostic, not subscription access, and survives key deletion.
// Random/other-scope tokens cannot obtain it or fingerprint the endpoint with it.
type relayProofSigner struct {
	q   *db.Queries
	mu  sync.Mutex
	key []byte
}

func (s *relayProofSigner) proof(ctx context.Context, token string, create bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.key) == 0 {
		secret, err := s.secret(ctx, create)
		if err != nil || secret == "" {
			return "", err
		}
		s.key = []byte(secret)
	}
	mac := cryptohmac.New(sha256.New, s.key)
	mac.Write([]byte("mikan subscription relay diagnostic v1\x00"))
	hash := sha256.Sum256([]byte(token))
	mac.Write(hash[:])
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// secret is the signing key; "" when none was made yet and create does not make one.
func (s *relayProofSigner) secret(ctx context.Context, create bool) (string, error) {
	set := settings.New(s.q)
	if !create {
		if _, made, err := set.Raw(ctx, relayProofSetting); err != nil || !made {
			return "", err
		}
	}
	return set.Secret(ctx, relayProofSetting)
}
