package app

import (
	"context"
	"fmt"
	"html"
	"maps"
	"slices"
	"strings"

	"mikan/internal/textutil"
)

// addonsInNotice is how many addons a notice names; it counts the rest.
const addonsInNotice = 10

// tellAdminOfAddonSecrets tells the admin, in the chat connected for the panel's alerts, of the
// addons' secrets the panel cannot read, unreadable by iid, or that it has no master key to keep
// any with: trouble is which, as keyAddonSecretsTold has it, and one notice of each waits at a
// time.
func (p *Panel) tellAdminOfAddonSecrets(ctx context.Context, trouble string, unreadable map[string]int64) {
	if p.Gateway == nil || p.Alerts == nil {
		return
	}
	p.Alerts.Notify(ctx, "addon-secrets/"+trouble, addonSecretsText(p.Gateway.Lang(ctx), trouble != noMasterKey, unreadable))
}

// addonSecretsWords are the notice's in one language: what is wrong, whose secrets it is about and
// what the admin does.
type addonSecretsWords struct {
	otherKey, noKey                  string
	whose, more                      string // the secrets with their addons, and the addons past the list
	enterAgain, restoreKey, renewKey string
}

var (
	addonSecretsRu = addonSecretsWords{
		otherKey: "🔑 <b>Секреты аддонов нужно ввести заново</b>\n" +
			"Они зашифрованы другим ключом: так бывает после восстановления из копии в Telegram и после переезда без каталога secrets.",
		noKey: "🔑 <b>Секреты аддонов недоступны</b>\n" +
			"У панели нет ключа, которым она их шифрует: файла secrets/addon_master_key на сервере.",
		whose:      "Секретов: %d. Аддоны, которые пока работают без них: %s.",
		more:       " и ещё %d",
		enterAgain: "Введите секреты в настройках этих аддонов.",
		restoreKey: "Верните этот файл из копии сервера. Если копии нет, обновите mikan на сервере и введите секреты заново.",
		renewKey:   "Пока его нет, секрет в настройках аддона не сохранить. Обновите mikan на сервере.",
	}
	addonSecretsEn = addonSecretsWords{
		otherKey: "🔑 <b>Enter the addons' secrets again</b>\n" +
			"Another key encrypted them, as after a restore from the copy in Telegram or a move without the secrets directory.",
		noKey: "🔑 <b>The addons' secrets are unavailable</b>\n" +
			"The panel has no key to encrypt them with: the file secrets/addon_master_key on the server.",
		whose:      "Secrets: %d. Addons that work without them for now: %s.",
		more:       " and %d more",
		enterAgain: "Enter the secrets in the settings of these addons.",
		restoreKey: "Bring the file back from a backup of the server. If there is none, update mikan on the server and enter the secrets again.",
		renewKey:   "Without it no secret of an addon's settings can be saved. Update mikan on the server.",
	}
)

// addonSecretsText is the message in Telegram HTML.
func addonSecretsText(lang string, hasKey bool, unreadable map[string]int64) string {
	w := addonSecretsRu
	if textutil.Lang(lang).En() {
		w = addonSecretsEn
	}
	wrong, todo := w.noKey, w.renewKey
	switch {
	case hasKey:
		wrong, todo = w.otherKey, w.enterAgain
	case len(unreadable) > 0:
		todo = w.restoreKey
	}
	lines := []string{wrong}
	if len(unreadable) > 0 {
		var secrets int64
		for _, n := range unreadable {
			secrets += n
		}
		lines = append(lines, fmt.Sprintf(w.whose, secrets, addonList(slices.Sorted(maps.Keys(unreadable)), w.more)))
	}
	return strings.Join(append(lines, todo), "\n")
}

// addonList names addonsInNotice of iids and tells by more how many others there are.
func addonList(iids []string, more string) string {
	named := iids[:min(len(iids), addonsInNotice)]
	list := html.EscapeString(strings.Join(named, ", "))
	if left := len(iids) - len(named); left > 0 {
		list += fmt.Sprintf(more, left)
	}
	return list
}
