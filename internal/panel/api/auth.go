package api

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/auth"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

type AdminView struct {
	ID          int64      `json:"id"`
	Username    string     `json:"username"`
	TOTPEnabled bool       `json:"totp_enabled"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
}

type MeBody struct {
	Admin     AdminView `json:"admin"`
	CSRFToken string    `json:"csrf_token"`
	// AddonDevModeUntil is his alone: the grants of the mode are his (spec §2.8).
	AddonDevModeUntil *time.Time `json:"addon_dev_mode_until,omitempty" doc:"До какого времени включён режим разработчика аддонов v3 (PUT /api/v1/addon-dev-mode): всё это время в админке висит предупреждение. Нет поля — режим выключен"`
	PanelSetup
}

// PanelSetup is how the panel is installed, which the admin's me and the operator's whoami
// both carry: the UI reads it before any page.
type PanelSetup struct {
	LocalNode bool `json:"local_node" doc:"На сервере панели работает своя нода (установка «Панель и нода»). false: установлена только панель (MIKAN_LOCAL_NODE=off), VPN работает на удалённых нодах. Своей ноды (id 1) тогда нет, а оставшаяся в базе от бэкапа не запускается и не попадает в подписки; то, что ушло бы на неё (подключение без node_id, GET /api/v1/node без id), отклоняется с кодом no_local_node"`
	AddonsV3  bool `json:"addons_v3" doc:"Панель работает с аддонами v3: их слушатель включён (MIKAN_ADDONS_LISTEN). false: настроек и разделов v3 нет, домен аддонов не принимается (409 addons_v3_off)"`
}

// panelSetup is the panel's PanelSetup.
func (h *handlers) panelSetup() PanelSetup {
	return PanelSetup{LocalNode: !h.d.LocalNodeOff, AddonsV3: h.d.AddonsV3}
}

// meBody is what a signed-in admin is told of themselves and of the panel: by me and by
// each way of signing in.
func (h *handlers) meBody(ctx context.Context, admin db.Admin, csrf string) (MeBody, error) {
	me := MeBody{Admin: viewAdmin(admin), CSRFToken: csrf, PanelSetup: h.panelSetup()}
	if !h.d.AddonsV3 || h.d.AddonGrants == nil {
		return me, nil
	}
	until, err := h.d.AddonGrants.DevModeUntil(ctx, h.d.Store.Q, admin.ID)
	if err != nil {
		return MeBody{}, err
	}
	if !until.IsZero() {
		until = until.UTC()
		me.AddonDevModeUntil = &until
	}
	return me, nil
}

func viewAdmin(a db.Admin) AdminView {
	v := AdminView{ID: a.ID, Username: a.Username, TOTPEnabled: a.TotpSecret.Valid}
	v.LastLoginAt = store.TimePtr(a.LastLoginAt)
	return v
}

type loginInput struct {
	Body struct {
		Username string `json:"username" minLength:"1" maxLength:"64"`
		Password string `json:"password" minLength:"1" maxLength:"256"`
		TOTP     string `json:"totp,omitempty" maxLength:"16" doc:"Код из приложения или резервный код"`
	}
}

type meOutput struct {
	Body MeBody
}

type loginOutput struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
	Body      MeBody
}

type logoutOutput struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
}

type passwordInput struct {
	Body struct {
		Current string `json:"current" minLength:"1" maxLength:"256"`
		// A struct tag takes no constant: minLength repeats auth.MinPassword (TestPasswordTagIsMinPassword).
		New        string `json:"new" minLength:"12" maxLength:"256" doc:"Не короче 12 символов"`
		RevokeKeys *bool  `json:"revoke_keys,omitempty" doc:"Отозвать ключи API и ключи доступа (passkey), отвязать аккаунты GitHub и Telegram (по умолчанию да): другие сессии завершаются при смене пароля, а выпущенное или привязанное из угнанной сессии пережило бы это"`
	}
}

type totpSetupInput struct {
	Body struct {
		Password string `json:"password" minLength:"1" maxLength:"256" doc:"Пароль: без него украденная сессия включила бы 2FA на себя и закрыла вход владельцу"`
	}
}

type totpSetupOutput struct {
	Body struct {
		Secret string `json:"secret"`
		URI    string `json:"uri"`
	}
}

type totpCodeInput struct {
	Body struct {
		Code string `json:"code" minLength:"6" maxLength:"16"`
	}
}

type totpDisableInput struct {
	Body struct {
		Password string `json:"password" minLength:"1" maxLength:"256"`
		Code     string `json:"code" minLength:"6" maxLength:"16"`
	}
}

type recoveryOutput struct {
	Body struct {
		RecoveryCodes []string `json:"recovery_codes" doc:"Показываются один раз"`
	}
}

type SessionView struct {
	ID         string    `json:"id"`
	Current    bool      `json:"current"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"user_agent"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
}

type sessionsOutput struct {
	Body []SessionView
}

type sessionIDInput struct {
	ID string `path:"id" minLength:"64" maxLength:"64"`
}

type pendingTOTP struct {
	secret  string
	expires time.Time
}

func (h *handlers) registerAuth() {
	public := map[string]any{"public": true}
	huma.Register(h.api, huma.Operation{OperationID: "login", Method: http.MethodPost, Path: "/api/v1/auth/login", Summary: "Вход", Tags: []string{"auth"}, Metadata: public, Security: []map[string][]string{{}}}, h.login)
	huma.Register(h.api, huma.Operation{OperationID: "logout", Method: http.MethodPost, Path: "/api/v1/auth/logout", Summary: "Выход", Tags: []string{"auth"}, DefaultStatus: http.StatusNoContent}, h.logout)
	huma.Register(h.api, huma.Operation{OperationID: "me", Method: http.MethodGet, Path: "/api/v1/auth/me", Summary: "Текущий админ", Tags: []string{"auth"}}, h.me)
	huma.Register(h.api, huma.Operation{OperationID: "change-password", Method: http.MethodPost, Path: "/api/v1/auth/password", Summary: "Сменить пароль", Tags: []string{"auth"}, DefaultStatus: http.StatusNoContent}, h.changePassword)
	huma.Register(h.api, huma.Operation{OperationID: "totp-setup", Method: http.MethodPost, Path: "/api/v1/auth/totp/setup", Summary: "Начать настройку 2FA", Tags: []string{"auth"}}, h.totpSetup)
	huma.Register(h.api, huma.Operation{OperationID: "totp-enable", Method: http.MethodPost, Path: "/api/v1/auth/totp/enable", Summary: "Включить 2FA", Tags: []string{"auth"}}, h.totpEnable)
	huma.Register(h.api, huma.Operation{OperationID: "totp-disable", Method: http.MethodPost, Path: "/api/v1/auth/totp/disable", Summary: "Выключить 2FA", Tags: []string{"auth"}, DefaultStatus: http.StatusNoContent}, h.totpDisable)
	huma.Register(h.api, huma.Operation{OperationID: "list-sessions", Method: http.MethodGet, Path: "/api/v1/auth/sessions", Summary: "Активные сессии", Tags: []string{"auth"}}, h.listSessions)
	huma.Register(h.api, huma.Operation{OperationID: "revoke-session", Method: http.MethodDelete, Path: "/api/v1/auth/sessions/{id}", Summary: "Завершить сессию", Tags: []string{"auth"}, DefaultStatus: http.StatusNoContent}, h.revokeSession)
}

func sessionCookie(value string, maxAge time.Duration) http.Cookie {
	c := http.Cookie{Name: auth.CookieName, Value: value, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode}
	if maxAge > 0 {
		c.MaxAge = int(maxAge / time.Second)
	} else {
		c.MaxAge = -1
	}
	return c
}

func tooManyAttempts(wait time.Duration) error {
	secs := int(wait.Round(time.Second) / time.Second)
	if secs < 1 {
		secs = 1
	}
	return huma.ErrorWithHeaders(huma.Error429TooManyRequests("rate_limited"), http.Header{"Retry-After": {strconv.Itoa(secs)}})
}

// verifyPassword runs the password hash. Each run takes 64 MiB: only a few at a time, so
// a burst of logins queues instead of exhausting the server's memory.
func (h *handlers) verifyPassword(ctx context.Context, password, hash string) (bool, error) {
	release, err := takeSlot(ctx, h.hashSem)
	if err != nil {
		return false, err
	}
	defer release()
	return auth.VerifyPassword(password, hash)
}

// takeSlot waits for one of the slots of heavy work while ctx lasts; release gives it back.
func takeSlot(ctx context.Context, slots chan struct{}) (release func(), err error) {
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (h *handlers) login(ctx context.Context, in *loginInput) (*loginOutput, error) {
	c := clientOf(ctx)
	now := h.d.Now()
	username := strings.ToLower(strings.TrimSpace(in.Body.Username))
	ipKey, userKey := "ip:"+auth.ClientKey(c.IP), "user:"+username
	// The attempt is counted before the password is hashed: parallel requests all passed a
	// check made first and counted after, each getting its own free guess.
	okIP, waitIP, blockedIP := h.d.IPLimit.Reserve(ipKey, now)
	if !okIP {
		return nil, tooManyAttempts(waitIP)
	}
	okUser, waitUser, blockedUser := h.d.UserLimit.Reserve(userKey, now)
	if !okUser {
		return nil, tooManyAttempts(waitUser)
	}
	blocked := blockedIP || blockedUser

	admin, err := h.d.Store.Q.GetAdminByUsername(ctx, username)
	found := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	hash := h.dummyHash
	if found {
		hash = admin.PasswordHash
	}
	// The dummy hash keeps timing identical for unknown usernames.
	ok, err := h.verifyPassword(ctx, in.Body.Password, hash)
	if err != nil && found {
		return nil, err
	}
	if !found || !ok {
		h.loginFailed(ctx, username, found, "bad_password", blocked)
		return nil, huma.Error401Unauthorized("invalid_credentials")
	}

	if admin.TotpSecret.Valid {
		code := strings.TrimSpace(in.Body.TOTP)
		if code == "" {
			return nil, huma.Error401Unauthorized("totp_required")
		}
		if !h.d.TOTP.Validate(admin.ID, admin.TotpSecret.String, code, now) {
			used, err := h.spendRecoveryCode(ctx, admin, code)
			if err != nil {
				return nil, err
			}
			if !used {
				h.loginFailed(ctx, username, true, "bad_totp", blocked)
				return nil, huma.Error401Unauthorized("invalid_totp")
			}
			h.audit(ctx, admin.ID, "auth.recovery_code_used", "admin", admin.Username, nil)
		}
	}

	h.d.IPLimit.Reset(ipKey)
	h.d.UserLimit.Reset(userKey)
	token, sess, err := h.d.Sessions.Create(ctx, admin.ID, c.IP, c.UserAgent)
	if err != nil {
		return nil, err
	}
	if err := h.d.Store.Q.SetAdminLastLogin(ctx, db.SetAdminLastLoginParams{LastLoginAt: sql.NullInt64{Int64: now.Unix(), Valid: true}, ID: admin.ID}); err != nil {
		return nil, err
	}
	h.audit(ctx, admin.ID, "auth.login", "admin", admin.Username, nil)
	return h.signedIn(ctx, admin, token, sess)
}

// signedIn is the answer of a sign-in, whichever way it came: the session's cookie and what me
// tells of it.
func (h *handlers) signedIn(ctx context.Context, admin db.Admin, token string, sess db.Session) (*loginOutput, error) {
	me, err := h.meBody(ctx, admin, sess.CsrfToken)
	if err != nil {
		return nil, err
	}
	return &loginOutput{SetCookie: sessionCookie(token, auth.MaxTTL), Body: me}, nil
}

// LoginLock is a sign-in locked after failed attempts (#374): the address they came from,
// the admin's name when they named one (never a name nobody has: it is often a password
// typed in the wrong field), what failed last and until when nothing is let in.
type LoginLock struct {
	IP     string
	Admin  string
	Reason string
	Until  time.Time
}

// lockedOut passes a locked sign-in on to LoginLocked. target is the journal's: an admin's
// name, or what stands for an attempt without one ("unknown:…", "passkey", "telegram"). The
// lock lasts while the address's allowance is spent, or the name's.
func (h *handlers) lockedOut(ctx context.Context, target, reason string) {
	if h.d.LoginLocked == nil {
		return
	}
	c, now := clientOf(ctx), h.d.Now()
	lock := LoginLock{IP: c.IP, Reason: reason}
	_, wait := h.d.IPLimit.Allowed("ip:"+auth.ClientKey(c.IP), now)
	if admin, err := h.d.Store.Q.GetAdminByUsername(ctx, target); err == nil {
		lock.Admin = admin.Username
		if _, w := h.d.UserLimit.Allowed("user:"+admin.Username, now); w > wait {
			wait = w
		}
	}
	// A sign-in let in since (another tab, the owner) took the lock off already.
	if wait <= 0 {
		return
	}
	lock.Until = now.Add(wait)
	h.d.LoginLocked(ctx, lock)
}

// loginFailed writes the audit entry of a refused login (the attempt itself was counted
// when it started). A name nobody has is not kept as typed: it is often a password pasted
// into the wrong field, and the log is readable; a short hash tells repeats apart.
func (h *handlers) loginFailed(ctx context.Context, username string, known bool, reason string, blocked bool) {
	target := username
	if !known {
		target = "unknown:" + secure.SHA256Hex(username)[:8]
	}
	h.audit(ctx, 0, "auth.login_failed", "admin", target, map[string]any{"reason": reason, "blocked": blocked})
}

// spendRecoveryCode uses a recovery code of the admin's if code is one. The code leaves the
// stored list only if the list is still the one it was found in: of two logins with the
// same code, one is refused.
func (h *handlers) spendRecoveryCode(ctx context.Context, admin db.Admin, code string) (bool, error) {
	rest, ok := auth.UseRecoveryCode(admin.RecoveryCodes.String, code)
	if !ok {
		return false, nil
	}
	n, err := h.d.Store.Q.SpendAdminRecoveryCodes(ctx, db.SpendAdminRecoveryCodesParams{Rest: sql.NullString{String: rest, Valid: true}, ID: admin.ID, Was: admin.RecoveryCodes})
	return n == 1, err
}

// reauth asks a session for the admin's password, and the TOTP code when 2FA is on, before
// what a stolen session must not do alone: minting an API key, starting 2FA. Wrong answers
// count against the admin's own allowance, so the password cannot be guessed through a
// session.
func (h *handlers) reauth(ctx context.Context, admin db.Admin, password, code string) error {
	return h.guarded(admin, func(now time.Time) error {
		ok, err := h.verifyPassword(ctx, password, admin.PasswordHash)
		if err != nil {
			return err
		}
		if !ok {
			return fieldErr("body.password", "wrong_password")
		}
		if admin.TotpSecret.Valid && !h.d.TOTP.Validate(admin.ID, admin.TotpSecret.String, code, now) {
			return fieldErr("body.totp", "invalid_totp")
		}
		return nil
	})
}

// guarded runs a check of the admin's password (and code) against the admin's own
// allowance: every attempt counts, a right one clears it. Changing the password and
// turning 2FA off ask for the password too, so they go through it as well.
func (h *handlers) guarded(admin db.Admin, check func(now time.Time) error) error {
	now := h.d.Now()
	key := "reauth:" + strconv.FormatInt(admin.ID, 10)
	if ok, wait, _ := h.d.UserLimit.Reserve(key, now); !ok {
		return tooManyAttempts(wait)
	}
	if err := check(now); err != nil {
		return err
	}
	h.d.UserLimit.Reset(key)
	return nil
}

func (h *handlers) logout(ctx context.Context, _ *struct{}) (*logoutOutput, error) {
	sess := sessionOf(ctx)
	if err := h.d.Store.Q.DeleteSession(ctx, sess.IDHash); err != nil {
		return nil, err
	}
	h.audit(ctx, sess.AdminID, "auth.logout", "", "", nil)
	return &logoutOutput{SetCookie: sessionCookie("", 0)}, nil
}

func (h *handlers) me(ctx context.Context, _ *struct{}) (*meOutput, error) {
	sess := sessionOf(ctx)
	admin, err := h.d.Store.Q.GetAdmin(ctx, sess.AdminID)
	if err != nil {
		return nil, err
	}
	me, err := h.meBody(ctx, admin, sess.CsrfToken)
	if err != nil {
		return nil, err
	}
	return &meOutput{Body: me}, nil
}

func (h *handlers) changePassword(ctx context.Context, in *passwordInput) (*struct{}, error) {
	sess := sessionOf(ctx)
	admin, err := h.d.Store.Q.GetAdmin(ctx, sess.AdminID)
	if err != nil {
		return nil, err
	}
	if err := h.guarded(admin, func(time.Time) error {
		ok, err := h.verifyPassword(ctx, in.Body.Current, admin.PasswordHash)
		if err == nil && !ok {
			err = fieldErr("body.current", "wrong_password")
		}
		return err
	}); err != nil {
		return nil, err
	}
	hash, err := auth.HashPassword(in.Body.New)
	if err != nil {
		return nil, err
	}
	var keys, passkeys, identities int64
	err = h.d.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.SetAdminPassword(ctx, db.SetAdminPasswordParams{PasswordHash: hash, ID: admin.ID}); err != nil {
			return err
		}
		if err := q.DeleteAdminSessionsExcept(ctx, db.DeleteAdminSessionsExceptParams{AdminID: admin.ID, IDHash: sess.IDHash}); err != nil {
			return err
		}
		// The other sessions end with the old password; so do the API keys, the passkeys and
		// the linked accounts, unless the admin keeps them: one made from a hijacked session
		// would otherwise outlive the reaction.
		if in.Body.RevokeKeys == nil || *in.Body.RevokeKeys {
			// This session has just given the password: it stays, though the passkey or the
			// account it was opened with goes (and would take the session along).
			if err := q.DetachSession(ctx, sess.IDHash); err != nil {
				return err
			}
			var err error
			if keys, err = q.DeleteAPIKeysOf(ctx, admin.ID); err != nil {
				return err
			}
			if passkeys, err = q.DeleteAdminPasskeysOf(ctx, admin.ID); err != nil {
				return err
			}
			identities, err = q.DeleteAdminIdentitiesOf(ctx, admin.ID)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	h.audit(ctx, admin.ID, "auth.password_changed", "admin", admin.Username, map[string]any{"keys_revoked": keys, "passkeys_revoked": passkeys, "identities_revoked": identities})
	return nil, nil
}

func (h *handlers) totpSetup(ctx context.Context, in *totpSetupInput) (*totpSetupOutput, error) {
	sess := sessionOf(ctx)
	admin, err := h.d.Store.Q.GetAdmin(ctx, sess.AdminID)
	if err != nil {
		return nil, err
	}
	if admin.TotpSecret.Valid {
		return nil, huma.Error409Conflict("totp_already_enabled")
	}
	if err := h.reauth(ctx, admin, in.Body.Password, ""); err != nil {
		return nil, err
	}
	key, err := auth.NewTOTPKey(admin.Username)
	if err != nil {
		return nil, err
	}
	h.pendingMu.Lock()
	h.pending[admin.ID] = pendingTOTP{secret: key.Secret(), expires: h.d.Now().Add(10 * time.Minute)}
	h.pendingMu.Unlock()
	out := &totpSetupOutput{}
	out.Body.Secret = key.Secret()
	out.Body.URI = key.URL()
	return out, nil
}

func (h *handlers) totpEnable(ctx context.Context, in *totpCodeInput) (*recoveryOutput, error) {
	sess := sessionOf(ctx)
	now := h.d.Now()
	h.pendingMu.Lock()
	p, ok := h.pending[sess.AdminID]
	h.pendingMu.Unlock()
	if !ok || now.After(p.expires) {
		return nil, huma.Error409Conflict("totp_setup_expired")
	}
	if !h.d.TOTP.Validate(sess.AdminID, p.secret, in.Body.Code, now) {
		return nil, fieldErr("body.code", "invalid_totp")
	}
	plain, stored := auth.NewRecoveryCodes(10)
	if err := h.d.Store.Q.SetAdminTOTP(ctx, db.SetAdminTOTPParams{
		TotpSecret:    sql.NullString{String: p.secret, Valid: true},
		RecoveryCodes: sql.NullString{String: stored, Valid: true},
		ID:            sess.AdminID,
	}); err != nil {
		return nil, err
	}
	h.pendingMu.Lock()
	delete(h.pending, sess.AdminID)
	h.pendingMu.Unlock()
	h.audit(ctx, sess.AdminID, "auth.totp_enabled", "", "", nil)
	out := &recoveryOutput{}
	out.Body.RecoveryCodes = plain
	return out, nil
}

func (h *handlers) totpDisable(ctx context.Context, in *totpDisableInput) (*struct{}, error) {
	sess := sessionOf(ctx)
	admin, err := h.d.Store.Q.GetAdmin(ctx, sess.AdminID)
	if err != nil {
		return nil, err
	}
	if !admin.TotpSecret.Valid {
		return nil, nil
	}
	if err := h.guarded(admin, func(now time.Time) error {
		ok, err := h.verifyPassword(ctx, in.Body.Password, admin.PasswordHash)
		if err != nil {
			return err
		}
		if !ok || !h.d.TOTP.Validate(admin.ID, admin.TotpSecret.String, in.Body.Code, now) {
			return fieldErr("body", "invalid_password_or_code")
		}
		return nil
	}); err != nil {
		return nil, err
	}
	// The developer mode takes 2FA, so it goes with it, and the grants approved in it (spec §2.8).
	var ended []v3store.EndedDevGrant
	err = h.d.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.SetAdminTOTP(ctx, db.SetAdminTOTPParams{ID: admin.ID}); err != nil {
			return err
		}
		off := devModeChange(ctx, admin)
		off.TOTPOff = true
		var err error
		ended, err = h.d.AddonGrants.TurnOffDevMode(ctx, q, off)
		return err
	})
	if err != nil {
		return nil, err
	}
	h.audit(ctx, admin.ID, "auth.totp_disabled", "", "", nil)
	h.afterDevModeEnd(ctx, ended)
	return nil, nil
}

func (h *handlers) listSessions(ctx context.Context, _ *struct{}) (*sessionsOutput, error) {
	cur := sessionOf(ctx)
	rows, err := h.d.Store.Q.ListAdminSessions(ctx, cur.AdminID)
	if err != nil {
		return nil, err
	}
	out := &sessionsOutput{Body: make([]SessionView, 0, len(rows))}
	for _, s := range rows {
		out.Body = append(out.Body, SessionView{
			ID: s.IDHash, Current: s.IDHash == cur.IDHash, IP: s.Ip, UserAgent: s.UserAgent,
			CreatedAt: store.Time(s.CreatedAt), LastSeenAt: store.Time(s.LastSeenAt),
		})
	}
	return out, nil
}

func (h *handlers) revokeSession(ctx context.Context, in *sessionIDInput) (*struct{}, error) {
	cur := sessionOf(ctx)
	target, err := h.d.Store.Q.GetSession(ctx, in.ID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && target.AdminID != cur.AdminID) {
		return nil, huma.Error404NotFound("session_not_found")
	}
	if err != nil {
		return nil, err
	}
	if err := h.d.Store.Q.DeleteSession(ctx, target.IDHash); err != nil {
		return nil, err
	}
	h.audit(ctx, cur.AdminID, "auth.session_revoked", "session", target.IDHash[:12], nil)
	return nil, nil
}
