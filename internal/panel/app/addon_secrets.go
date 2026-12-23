package app

import (
	"context"
	"log/slog"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/config"
	"mikan/internal/panel/settings"
)

// masterKeyEnv is the master key of the addons' secrets (spec §9.3), as config.Secret reads it: the
// installer names its file in MIKAN_ADDON_MASTER_KEY_FILE.
const masterKeyEnv = "MIKAN_ADDON_MASTER_KEY"

const (
	// keyAddonSecretsTold is the setting that keeps what the admin was told of the addons'
	// secrets last: the id of the master key that does not fit them, noMasterKey, or "" once
	// they are in order.
	keyAddonSecretsTold = "addon_secrets_told"
	noMasterKey         = "none"
)

// loadAddonKeys is the keyring of the panel's master key. A panel without one, or with one that is
// no key, runs without the addons' secrets rather than not at all: nil, and the log says why.
func loadAddonKeys(log *slog.Logger) *v3secrets.Keyring {
	masterKey, err := config.Secret(masterKeyEnv)
	if err == nil && masterKey == "" {
		err = v3secrets.ErrUnavailable
	}
	var keys *v3secrets.Keyring
	if err == nil {
		keys, err = v3secrets.NewKeyring(masterKey)
	}
	if err != nil {
		log.Error("the addons' secrets can be neither kept nor read", "variable", masterKeyEnv, "err", err)
		return nil
	}
	return keys
}

// addonSecrets wires the secrets of the addons (spec §9.3) and, while addons v3 are on, the look at
// them as the panel starts.
func (w *wiring) addonSecrets() {
	w.p.AddonSecrets = v3secrets.NewService(w.o.AddonKeys, v3store.NewSecrets(w.st.Q, w.o.Now))
	if w.o.AddonsV3 {
		w.p.addonV3Workers = append(w.p.addonV3Workers, w.p.checkAddonSecrets)
	}
}

// checkAddonSecrets looks once, as the panel starts, whether its master key fits the addons'
// secrets: it does not after a restore of the copy in Telegram, or a move without the secrets
// directory. The admin is told once of a key, not at every restart until the secrets are entered
// again; the addons' settings show which.
func (p *Panel) checkAddonSecrets(ctx context.Context) {
	unreadable, err := p.AddonSecrets.Unreadable(ctx)
	if err != nil {
		p.log.Error("the addons' secrets were not checked", "err", err)
		return
	}
	told, err := p.Settings.String(ctx, keyAddonSecretsTold)
	if err != nil {
		p.log.Error("the addons' secrets were not checked", "err", err)
		return
	}
	keyID, trouble := p.AddonSecrets.KeyID(), ""
	switch {
	case keyID == "":
		trouble = noMasterKey
	case len(unreadable) > 0:
		trouble = keyID
	}
	if len(unreadable) > 0 {
		p.log.Warn("there are addons' secrets the panel cannot read: they are to be entered again", "addons", len(unreadable), "key_id", trouble)
	}
	if trouble == told {
		return
	}
	if trouble != "" {
		p.tellAdminOfAddonSecrets(ctx, trouble, unreadable)
	}
	if err := settings.Set(ctx, p.Settings, keyAddonSecretsTold, trouble); err != nil {
		p.log.Error("the admin may be told again of the addons' secrets", "err", err)
	}
}
