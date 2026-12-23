package app

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/textutil"
)

// revocationNoteMax is how many characters of the reason a document gives a notice shows.
const revocationNoteMax = 300

// addonSuspension is what the scanner of trust suspended of an installation.
type addonSuspension struct {
	iid, ref string
	build    judgedBuild
	// inForce: the build that runs is among them; without it an approved update alone is taken back.
	inForce bool
	at      time.Time
}

// addonRotation is an installation that went over to its publisher's key with the fingerprint to.
type addonRotation struct{ iid, ref, to string }

// tellAdminOfAddonSuspension tells the admin, in the chat connected for the panel's alerts, which addon
// an index took the access from, why and what is left to do (spec §2.7).
func (p *Panel) tellAdminOfAddonSuspension(ctx context.Context, n addonSuspension) {
	if p.Gateway == nil || p.Alerts == nil {
		return
	}
	key := "addon-trust/" + n.iid + "/" + string(n.build.decision.Reason) + "/" + strconv.FormatInt(n.at.Unix(), 10)
	p.Alerts.Notify(ctx, key, addonSuspensionText(p.Gateway.Lang(ctx), n))
}

// tellAdminOfAddonRotation tells the admin that the publisher of an addon changed the key (spec §2.6).
func (p *Panel) tellAdminOfAddonRotation(ctx context.Context, n addonRotation) {
	if p.Gateway == nil || p.Alerts == nil {
		return
	}
	p.Alerts.Notify(ctx, "addon-key/"+n.iid+"/"+n.to, addonRotationText(p.Gateway.Lang(ctx), n))
}

// What brings an addon of mikan's own back once its key is revoked: it outlives the key (Install.ApprovalLifts).
const (
	ownKeyRu = "Вернёт его обновление под новым ключом mikan: он придёт с новой версией панели."
	ownKeyEn = "An update under the new key of mikan brings it back: the key comes with a new version of the panel."
)

// addonTrustWords are the notices' in one language.
type addonTrustWords struct {
	addon, version string // the addon with its ref, and the version after it
	// By the reason: the title, and what the admin can do about a build that ran.
	titles, todo map[v3auth.SuspendReason]string
	// by is whose document revoked it, by its kind.
	by            map[v3auth.SourceKind]string
	note, minSafe string
	cutOff        string
	update        string // the end of a notice of an update alone
	rotated       string // the whole notice after its line of the addon
	rotatedTitle  string
}

var (
	addonTrustRu = addonTrustWords{
		addon: "Аддон: %s (%s)", version: ", версия %s",
		titles: map[v3auth.SuspendReason]string{
			v3auth.SuspendRevoked:    "⛔ <b>Аддон отозван</b>",
			v3auth.SuspendKeyRevoked: "⛔ <b>Отозван ключ издателя аддона</b>",
			v3auth.SuspendOutdated:   "⚠️ <b>Версия аддона небезопасна</b>",
		},
		by: map[v3auth.SourceKind]string{
			v3auth.SourceCatalog: "Так решил каталог mikan.", v3auth.SourceRegistry: "Так решил реестр аддонов сообщества.",
			v3auth.SourceThirdParty: "Так решил источник, из которого аддон поставлен.",
		},
		note: "Причина: %s", minSafe: "Работать могут версии не ниже %s.",
		cutOff: "Панель забрала у аддона доступ и останавливает его. Данные целы.",
		todo: map[v3auth.SuspendReason]string{
			v3auth.SuspendRevoked:    "Вернуть его можно обновлением до версии, которая не отозвана, если она есть.",
			v3auth.SuspendKeyRevoked: "Вернуть его нельзя, только удалить. Под новым ключом издателя аддон ставится заново.",
			v3auth.SuspendOutdated:   "Чтобы вернуть его, обновите аддон.",
		},
		update:       "Это одобренное обновление, панель его отменила. Установленная версия осталась как была.",
		rotatedTitle: "🔑 <b>Издатель аддона сменил ключ</b>",
		rotated:      "Смена подписана прежним ключом, аддон работает дальше.\nНовый ключ: <code>%s</code>",
	}
	addonTrustEn = addonTrustWords{
		addon: "Addon: %s (%s)", version: ", version %s",
		titles: map[v3auth.SuspendReason]string{
			v3auth.SuspendRevoked:    "⛔ <b>An addon is revoked</b>",
			v3auth.SuspendKeyRevoked: "⛔ <b>The key of an addon's publisher is revoked</b>",
			v3auth.SuspendOutdated:   "⚠️ <b>The version of an addon is unsafe</b>",
		},
		by: map[v3auth.SourceKind]string{
			v3auth.SourceCatalog: "The mikan catalog says so.", v3auth.SourceRegistry: "The registry of community addons says so.",
			v3auth.SourceThirdParty: "The source it was installed from says so.",
		},
		note: "Reason: %s", minSafe: "Versions from %s on may run.",
		cutOff: "The panel took the addon's access away and is stopping it. Its data are intact.",
		todo: map[v3auth.SuspendReason]string{
			v3auth.SuspendRevoked:    "An update to a version that is not revoked, if there is one, brings it back.",
			v3auth.SuspendKeyRevoked: "It cannot be brought back, only removed. Under a new key of its publisher it is installed anew.",
			v3auth.SuspendOutdated:   "Update the addon to bring it back.",
		},
		update:       "It is an approved update, and the panel gave it up. The installed version stays as it was.",
		rotatedTitle: "🔑 <b>The publisher of an addon changed the key</b>",
		rotated:      "The key before signed the change, and the addon runs on.\nThe new key: <code>%s</code>",
	}
)

// addonSuspensionText is the message in Telegram HTML. The reason a document gives is another person's
// words: one line of it, escaped.
func addonSuspensionText(lang string, n addonSuspension) string {
	w, d := textutil.ByLang(lang, addonTrustRu, addonTrustEn), n.build.decision
	lines := []string{w.titles[d.Reason], w.addonLine(n.iid, n.ref) + fmt.Sprintf(w.version, html.EscapeString(n.build.version)), w.by[d.By]}
	if note := spec.CleanLine(d.Note, revocationNoteMax); note != "" {
		lines = append(lines, fmt.Sprintf(w.note, html.EscapeString(note)))
	}
	if d.MinSafeVersion != "" {
		lines = append(lines, fmt.Sprintf(w.minSafe, html.EscapeString(d.MinSafeVersion)))
	}
	switch {
	case !n.inForce:
		lines = append(lines, w.update)
	case d.Reason == v3auth.SuspendKeyRevoked && v3auth.OfficialNamespace(n.ref):
		lines = append(lines, w.cutOff, textutil.ByLang(lang, ownKeyRu, ownKeyEn))
	default:
		lines = append(lines, w.cutOff, w.todo[d.Reason])
	}
	return strings.Join(lines, "\n")
}

// addonRotationText is the message in Telegram HTML.
func addonRotationText(lang string, n addonRotation) string {
	w := textutil.ByLang(lang, addonTrustRu, addonTrustEn)
	return strings.Join([]string{w.rotatedTitle, w.addonLine(n.iid, n.ref), fmt.Sprintf(w.rotated, html.EscapeString(n.to))}, "\n")
}

func (w addonTrustWords) addonLine(iid, ref string) string {
	return fmt.Sprintf(w.addon, html.EscapeString(iid), html.EscapeString(ref))
}
