package api

import (
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// A key may be bound to the networks it is used from (spec §10.5): from any other address it opens
// nothing, so one that leaked is worth nothing elsewhere. A key without networks is taken from
// everywhere, as the keys made before there were any.

// errKeyAddress is the code a key is refused with away from its networks.
const errKeyAddress = "key_address_denied"

type updateAPIKeyInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		AllowedCIDRs []string `json:"allowed_cidrs" doc:"Сети и адреса, с которых действует ключ, до 16; список заменяет прежний, пустой — отовсюду"`
		Password     string   `json:"password" minLength:"1" maxLength:"256" doc:"Пароль админа: одной украденной сессии мало, чтобы открыть ключ другим адресам"`
		TOTP         string   `json:"totp,omitempty" maxLength:"16" doc:"Код из приложения, если включена 2FA"`
	}
}

type apiKeyOutput struct{ Body APIKeyView }

func (h *handlers) updateAPIKey(ctx context.Context, in *updateAPIKeyInput) (*apiKeyOutput, error) {
	networks, err := keyNetworks(in.Body.AllowedCIDRs)
	if err != nil {
		return nil, err
	}
	admin, err := h.d.Store.Q.GetAdmin(ctx, sessionOf(ctx).AdminID)
	if err != nil {
		return nil, err
	}
	if err := h.reauth(ctx, admin, in.Body.Password, strings.TrimSpace(in.Body.TOTP)); err != nil {
		return nil, err
	}
	key, err := h.d.Store.Q.SetAPIKeyNetworks(ctx, db.SetAPIKeyNetworksParams{AllowedCidrs: networks, ID: in.ID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, huma.Error404NotFound("not_found")
	}
	if err != nil {
		return nil, err
	}
	h.audit(ctx, admin.ID, "api_key.update", "api_key", key.Prefix, map[string]any{"name": key.Name, "allowed_cidrs": networks})
	return &apiKeyOutput{Body: viewAPIKey(key)}, nil
}

// keyNetworks are the networks of a request as a key keeps them, written as those of a node's API
// lock are. Entries that say nothing are no empty list: that one opens the key to everybody, and
// the admin says so by [] alone.
func keyNetworks(in []string) ([]string, error) {
	const field = "body.allowed_cidrs"
	out, err := domain.NormalizeAPIAllow(in)
	if err == nil && len(out) == 0 && len(in) > 0 {
		err = &domain.APIAllowError{Value: in[0]}
	}
	var bad *domain.APIAllowError
	switch {
	case errors.As(err, &bad):
		return nil, fieldErrValue(field, "api_allow_invalid", bad.Value)
	case errors.Is(err, domain.ErrManyAPIAllow):
		return nil, fieldErr(field, "api_allow_many")
	}
	return out, err
}

// keyTakenFrom says whether a key of networks is taken from ip, the address of server.ClientIP. A
// local socket has none, and no network holds it.
func keyTakenFrom(networks []string, ip string) bool {
	if len(networks) == 0 {
		return true
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap().WithZone("") // no Prefix holds an address with a zone
	for _, n := range networks {
		if p, err := netip.ParsePrefix(n); err == nil && p.Contains(addr) {
			return true
		}
	}
	return false
}
