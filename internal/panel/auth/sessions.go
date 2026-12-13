package auth

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
	"mikan/internal/textutil"
)

const (
	CookieName = "__Host-mikan"
	IdleTTL    = 12 * time.Hour
	MaxTTL     = 7 * 24 * time.Hour
	// last_seen_at is written at most this often to avoid a DB write on every request.
	touchEvery = time.Minute
)

var ErrNoSession = errors.New("no valid session")

type Sessions struct {
	q   *db.Queries
	now func() time.Time
	log *slog.Logger
}

// NewSessions: log may be nil, it only hears of a last-seen time that could not be saved.
func NewSessions(q *db.Queries, now func() time.Time, log *slog.Logger) *Sessions {
	return &Sessions{q: q, now: now, log: log}
}

// Create returns the raw cookie token; only its SHA-256 is stored.
func (s *Sessions) Create(ctx context.Context, adminID int64, ip, userAgent string) (string, db.Session, error) {
	return s.create(ctx, db.CreateSessionParams{AdminID: adminID, Ip: ip, UserAgent: userAgent}, 0)
}

// CreatePasskey is Create for a sign-in with the passkey of id passkeyID: the session ends
// when the passkey is deleted (sessions.passkey_id).
func (s *Sessions) CreatePasskey(ctx context.Context, adminID, passkeyID int64, ip, userAgent string) (string, db.Session, error) {
	return s.create(ctx, db.CreateSessionParams{AdminID: adminID, PasskeyID: sql.NullInt64{Int64: passkeyID, Valid: true}, Ip: ip, UserAgent: userAgent}, 0)
}

// CreateIdentity is Create for a sign-in with the linked account (GitHub, Telegram) of id
// identityID: the session ends when the account is unlinked (sessions.identity_id).
func (s *Sessions) CreateIdentity(ctx context.Context, adminID, identityID int64, ip, userAgent string) (string, db.Session, error) {
	return s.create(ctx, db.CreateSessionParams{AdminID: adminID, IdentityID: sql.NullInt64{Int64: identityID, Valid: true}, Ip: ip, UserAgent: userAgent}, 0)
}

// CreateSupport makes the session of a support operator for a grant: it acts for the
// admin who opened the grant and ends with the grant, at expires (unix seconds) at the
// latest.
func (s *Sessions) CreateSupport(ctx context.Context, adminID, grantID, expires int64, ip, userAgent string) (string, db.Session, error) {
	return s.create(ctx, db.CreateSessionParams{AdminID: adminID, SupportGrantID: sql.NullInt64{Int64: grantID, Valid: true}, Ip: ip, UserAgent: userAgent}, expires)
}

// create stores the session p is (whose, from where, and what it goes with) under a new
// token, with its times and CSRF token.
func (s *Sessions) create(ctx context.Context, p db.CreateSessionParams, expires int64) (string, db.Session, error) {
	token := secure.Token(43)
	now := s.now().Unix()
	// The header is the client's: a cut character or bytes that are not UTF-8 would make the
	// row unwritable and the sign-in fail.
	p.UserAgent = textutil.Clip(p.UserAgent, 256)
	end := now + int64(MaxTTL/time.Second)
	if expires > 0 {
		end = min(end, expires)
	}
	p.IDHash, p.CsrfToken = secure.SHA256Hex(token), secure.Token(32)
	p.CreatedAt, p.LastSeenAt, p.ExpiresAt = now, now, end
	if err := s.q.CreateSession(ctx, p); err != nil {
		return "", db.Session{}, err
	}
	return token, db.Session(p), nil
}

func (s *Sessions) Lookup(ctx context.Context, token string) (db.Session, error) {
	if token == "" {
		return db.Session{}, ErrNoSession
	}
	sess, err := s.q.GetSession(ctx, secure.SHA256Hex(token))
	if errors.Is(err, sql.ErrNoRows) {
		return db.Session{}, ErrNoSession
	}
	if err != nil {
		return db.Session{}, err
	}
	now := s.now()
	if now.Unix() >= sess.ExpiresAt || now.Sub(time.Unix(sess.LastSeenAt, 0)) > IdleTTL {
		_ = s.q.DeleteSession(ctx, sess.IDHash)
		return db.Session{}, ErrNoSession
	}
	if now.Sub(time.Unix(sess.LastSeenAt, 0)) > touchEvery {
		sess.LastSeenAt = now.Unix()
		// The session is valid; failing to note that it was seen (a busy database) must not
		// fail the request. The next one notes it.
		if err := s.q.TouchSession(ctx, db.TouchSessionParams{LastSeenAt: sess.LastSeenAt, IDHash: sess.IDHash}); err != nil && s.log != nil {
			s.log.Warn("session last seen not saved", "err", err)
		}
	}
	return sess, nil
}

func (s *Sessions) Cleanup(ctx context.Context) error {
	now := s.now()
	return s.q.DeleteStaleSessions(ctx, db.DeleteStaleSessionsParams{
		Now:        now.Unix(),
		IdleBefore: now.Add(-IdleTTL).Unix(),
	})
}
