package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
)

// Who holds the bot of the service (spec §8.2): the admin sees the addon that answers in it and hands the
// bot to another one installed here. That gives the addon the chats of every subscriber, so his own session
// alone does it, with his password.

const botHolderPath = "/api/v1/telegram/holder"

// BotHolderAddon is an addon that holds the bot, or held it.
type BotHolderAddon struct {
	IID   string     `json:"iid" doc:"Установка; у аддона протокола 2 — его id"`
	Ref   string     `json:"ref,omitempty" doc:"Издатель и имя; нет — аддон протокола 2 или уже удалён"`
	Name  AddonWords `json:"name" doc:"Название из манифеста, слова автора; пусто, если его не узнать"`
	State string     `json:"state,omitempty" enum:"pending_consent,installing,running,suspended,stopped,crashloop,revoked,outdated"`
}

// BotHolderOffer is an installation that asks to hold the bot, and what it gets with it.
type BotHolderOffer struct {
	BotHolderAddon
	Gives         []AddonWords `json:"gives" doc:"Что аддон сможет делать с ботом, строка на право, как в окне согласия"`
	Refused       string       `json:"refused,omitempty" doc:"Почему отдать бота сейчас нельзя: addon_state — аддон не работает, update_waiting, dev_mode_off, grant_suspended, tier_denied и другие коды прав"`
	ConsentSHA256 string       `json:"consent_sha256,omitempty" doc:"Хэш показанного вместе с нынешним держателем: с ним идёт смена. Нет — см. refused"`
}

// BotHolderView is who answers in the bot and who may.
type BotHolderView struct {
	Holder          *BotHolderAddon  `json:"holder,omitempty" doc:"Нет — бота не держит никто: обновления сутки ждут официального бота"`
	Previous        *BotHolderAddon  `json:"previous,omitempty" doc:"Кто держал бота до него"`
	OfficialReturns bool             `json:"official_returns" doc:"Держателя остановят или удалят — бота сразу возьмёт официальный. false — админ его удалил, бота у него не забирали либо он остановлен или ждёт обновления: тогда возьмёт, как только сможет"`
	Offers          []BotHolderOffer `json:"offers" doc:"Другие установки, которые просят bot:holder"`
}

type botHolderOutput struct{ Body BotHolderView }

type botHolderTakeInput struct {
	IID  string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
	Body struct {
		ConsentSHA256 string `json:"consent_sha256" pattern:"^[0-9a-f]{64}$" doc:"Из offers. Держатель, права аддона или его версия с тех пор другие — 409 permissions_changed"`
		Password      string `json:"password,omitempty" maxLength:"256" doc:"Пароль админа"`
		TOTP          string `json:"totp,omitempty" maxLength:"16" doc:"Код из приложения вместе с паролем, если включена 2FA"`
	}
}

// BotHolderTaken is the bot after a change of its holder.
type BotHolderTaken struct {
	BotHolderView
	Warnings []string `json:"warnings" enum:"bot_face_kept" doc:"bot_face_kept — Telegram не снял команды или кнопку меню прежнего держателя: они останутся, пока новый не поставит свои"`
}

type botHolderTakenOutput struct{ Body BotHolderTaken }

// warnBotFace is a warning of BotHolderTaken.
const warnBotFace = "bot_face_kept"

func (h *handlers) registerAddonHolder() {
	op := sessionOps(tagAddonsV3)
	get := op("get-bot-holder", http.MethodGet, botHolderPath, "Кто держит бота", 0)
	get.Description = "Кто отвечает в боте сервиса, кто держал его раньше и каким ещё установкам его можно отдать."
	huma.Register(h.api, get, h.getBotHolder)
	take := op("take-bot-holder", http.MethodPost, addonInstallPath+"/holder", "Сделать аддон держателем бота", 0)
	take.Description = "Всегда с паролем и кодом 2FA. Прежний держатель теряет `bot:holder`, `bot:notices`, `bot:chats` и выданные чаты, его взаимодействия и вопросы подписчикам закрываются; " +
		"остальные права целы, и он работает дальше, а если без бота он не может — ждёт согласия в `pending_consent`. Новый получает эти права, какие просит его манифест, и только новые обновления. " +
		"Права меняются разом: отказ не меняет ничего. Приостановленному или остановленному аддону бота не отдать — 409 `addon_state`; ждёт одобренное обновление — 409 `update_waiting`."
	huma.Register(h.api, take, h.takeBotHolder)
}

func (h *handlers) getBotHolder(ctx context.Context, _ *struct{}) (*botHolderOutput, error) {
	if err := h.addonsV3Here(); err != nil {
		return nil, err
	}
	looked, err := h.lookAtBot(ctx, h.d.Store.Q)
	return &botHolderOutput{Body: looked.view}, err
}

func (h *handlers) takeBotHolder(ctx context.Context, in *botHolderTakeInput) (*botHolderTakenOutput, error) {
	if err := h.mayRunAddon(ctx, "consent_sha256"); err != nil {
		return nil, err
	}
	if _, err := h.offeredBot(ctx, h.d.Store.Q, in.IID, in.Body.ConsentSHA256); err != nil {
		return nil, answerRefusal(err)
	}
	if err := h.confirmDanger(ctx, spec.DangerCrit, in.Body.Password, in.Body.TOTP); err != nil {
		return nil, err
	}
	var from string
	err := h.d.Store.Tx(ctx, func(q *db.Queries) error {
		if err := q.LockAddonInstalling(ctx); err != nil {
			return err
		}
		change, err := h.offeredBot(ctx, q, in.IID, in.Body.ConsentSHA256)
		if err != nil {
			return err
		}
		change.By = sessionOf(ctx).AdminID
		from, err = h.d.BotHolder.Hand(ctx, q, h.d.AddonGrants, in.IID, change)
		return err
	})
	if err != nil {
		return nil, answerRefusal(err)
	}
	ctx = context.WithoutCancel(ctx)
	out := &botHolderTakenOutput{Body: BotHolderTaken{Warnings: []string{}}}
	if !h.botMoved(ctx, from) {
		out.Body.Warnings = append(out.Body.Warnings, warnBotFace)
	}
	h.grantChanged()
	looked, err := h.lookAtBot(ctx, h.d.Store.Q)
	out.Body.BotHolderView = looked.view
	return out, err
}

// botMoved ends what from, the holder before, still does as the bot; false: its commands or its menu
// button are left there.
func (h *handlers) botMoved(ctx context.Context, from string) bool {
	err := h.d.BotHolder.Moved(ctx, from)
	if err != nil {
		h.d.Log.Warn("addons v3: something of the bot's holder before is left", "addon", from, "err", err)
	}
	return err == nil
}

// botLook is the bot as the panel has it now, with the changes that give it to the installations offered
// and why others cannot have it, by iid.
type botLook struct {
	view    BotHolderView
	changes map[string]v3auth.Change
	refused map[string]error
}

// offeredBot is the change that gives the bot to iid, which the admin saw offered under hash.
func (h *handlers) offeredBot(ctx context.Context, q *db.Queries, iid, hash string) (v3auth.Change, error) {
	look, err := h.lookAtBot(ctx, q)
	if err != nil {
		return v3auth.Change{}, err
	}
	for _, offer := range look.view.Offers {
		switch {
		case offer.IID != iid:
		case look.refused[iid] != nil:
			return v3auth.Change{}, look.refused[iid]
		case offer.ConsentSHA256 != hash:
			return v3auth.Change{}, v3auth.ErrStale
		default:
			return look.changes[iid], nil
		}
	}
	if look.view.Holder != nil && look.view.Holder.IID == iid { // somebody gave it the bot since
		return v3auth.Change{}, v3auth.ErrStale
	}
	if _, err := h.d.AddonGrants.Card(ctx, q, iid); err != nil {
		return v3auth.Change{}, err
	}
	return v3auth.Change{}, v3auth.ErrNotOffered
}

func (h *handlers) lookAtBot(ctx context.Context, q *db.Queries) (botLook, error) {
	look := botLook{view: BotHolderView{Offers: []BotHolderOffer{}}, changes: map[string]v3auth.Change{}, refused: map[string]error{}}
	cards, err := h.d.AddonGrants.Cards(ctx, q)
	if err != nil {
		return look, err
	}
	until, err := h.d.AddonGrants.DevModeUntil(ctx, q, sessionOf(ctx).AdminID)
	if err != nil {
		return look, err
	}
	former, err := h.d.BotHolder.Former(ctx, q)
	if err != nil {
		return look, err
	}
	if look.view.Holder, err = h.botHolder(ctx, q, cards); err != nil {
		return look, err
	}
	holds := ""
	if look.view.Holder != nil {
		holds = look.view.Holder.IID
	}
	if look.view.OfficialReturns, err = h.d.BotHolder.OfficialReturns(ctx, q, h.d.AddonGrants, former, holds); err != nil {
		return look, err
	}
	if former.IID != "" && former.IID != holds {
		look.view.Previous = holderAddon(former.IID, cards)
	}
	for _, card := range cards {
		if card.Install.IID == holds {
			continue
		}
		if err := h.offerBot(&look, card, holds, until); err != nil {
			return look, err
		}
	}
	return look, nil
}

// botHolder is the addon the updates go to: an installation of cards whose grant holds the bot, or an
// addon of protocol 2. nil: nobody.
func (h *handlers) botHolder(ctx context.Context, q *db.Queries, cards []v3store.InstallCard) (*BotHolderAddon, error) {
	slot, err := h.d.BotHolder.HeldNow(ctx, q)
	if err != nil || slot == "" {
		return nil, err
	}
	return holderAddon(slot, cards), nil
}

// holderAddon is the addon iid, with what its card tells when it is one of cards.
func holderAddon(iid string, cards []v3store.InstallCard) *BotHolderAddon {
	for _, card := range cards {
		if card.Install.IID != iid {
			continue
		}
		a := &BotHolderAddon{IID: iid, Ref: card.Install.Ref, State: string(card.Install.State)}
		if terms, err := currentTerms(card, time.Time{}); err == nil && terms != nil {
			a.Name = addonWords(terms.Texts().Name)
		}
		return a
	}
	return &BotHolderAddon{IID: iid}
}

// offerBot adds the installation of card to the offers when its manifest asks to hold the bot. holds is
// who does now: the admin approves that this one loses it.
func (h *handlers) offerBot(look *botLook, card v3store.InstallCard, holds string, until time.Time) error {
	terms, err := currentTerms(card, until)
	if err != nil || terms == nil {
		return err
	}
	inst := card.Install
	edited, refused := terms.TakeHolder(nil)
	if errors.Is(refused, v3auth.ErrNotOffered) || terms.Refused() != nil && !inst.Grant.HoldsBot() {
		return nil // it does not ask, or what it asks is not known
	}
	switch err := h.raisable(inst); {
	case refused != nil:
	case !holder.MayHold(inst.State):
		refused = &v3auth.StateError{State: inst.State}
	case err != nil:
		refused = err
	}
	offer := BotHolderOffer{BotHolderAddon: *holderAddon(inst.IID, []v3store.InstallCard{card})}
	if offer.Gives, err = botWords(terms, edited.Change); err != nil {
		return err
	}
	if refused != nil {
		status, code := giveRefusal(refused)
		if status == 0 {
			return refused
		}
		offer.Refused, look.refused[inst.IID] = code, refused
	} else {
		if offer.ConsentSHA256, err = offerSum(offer, holds, inst.Grant.Rev, edited.Change.Told); err != nil {
			return err
		}
		look.changes[inst.IID] = edited.Change
	}
	look.view.Offers = append(look.view.Offers, offer)
	return nil
}

// botWords are the lines of the window of consent of the scopes of the bot the grant holds, or gets by
// change.
func botWords(terms *v3auth.GrantTerms, change v3auth.Change) ([]AddonWords, error) {
	scopes, err := terms.Scopes()
	if err != nil {
		return nil, err
	}
	words := []AddonWords{}
	for _, s := range scopes {
		_, gets := change.Permissions[s.Permission.Scope]
		if v3auth.OfBot(s.Permission.Scope) && (s.Given || gets) {
			words = append(words, addonWords(s.Text))
		}
	}
	return words, nil
}

// offerSum is the hash of what the admin is shown, for his word to be of that and nothing else: the
// installation by the rev of its grant, what it gets, and who loses the bot.
func offerSum(offer BotHolderOffer, holds string, rev int64, told []string) (string, error) {
	b, err := json.Marshal(struct {
		IID   string
		Rev   int64
		Holds string
		Gives []AddonWords
		Told  []string
	}{offer.IID, rev, holds, offer.Gives, told})
	if err != nil {
		return "", fmt.Errorf("the hash of an offer of the bot: %w", err)
	}
	return secure.SHA256Hex(string(b)), nil
}

// settleBot has the bot go to whom it belongs after an installation came back: the official bot, which could
// not have it while it did not run. What fails here the panel does by itself later (holder.Follow).
func (h *handlers) settleBot(ctx context.Context) {
	if h.d.BotHolder == nil {
		return
	}
	changed, err := h.d.BotHolder.Settle(context.WithoutCancel(ctx), h.d.AddonGrants)
	if err != nil {
		h.d.Log.Warn("addons v3: whose the bot is now is not settled", "err", err)
	}
	if changed {
		h.tellAddons()
	}
}

// giveUpBot follows change, a stop or a removal of iid that ends in q, when the bot was the addon's: the
// official bot gets it back, or nobody has it (holder.GiveUp). from is iid then.
func (h *handlers) giveUpBot(ctx context.Context, q *db.Queries, iid string, removed bool, by int64, change func() error) (from string, err error) {
	if h.d.BotHolder == nil { // addons v3 are off, and no installation holds the bot
		return "", change()
	}
	if err := q.LockAddonInstalling(ctx); err != nil {
		return "", err
	}
	if err := change(); err != nil {
		return "", err
	}
	return h.d.BotHolder.GiveUp(ctx, q, h.d.AddonGrants, iid, removed, by)
}
