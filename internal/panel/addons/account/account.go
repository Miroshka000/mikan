package account

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// The sections of an account (Service.Account). SectionDevices and SectionPools stand inside the
// subscriptions and bring them along.
const (
	SectionSubscriptions = "subscriptions"
	SectionOffers        = "offers"
	SectionBalance       = "balance"
	SectionMembership    = "membership"
	SectionDevices       = "devices"
	SectionPools         = "pools"
)

// Sections are all of them.
var Sections = []string{SectionSubscriptions, SectionOffers, SectionBalance, SectionMembership, SectionDevices, SectionPools}

// stateOff is what the contract calls a subscription that is turned off (bottext.Off).
const stateOff = "off"

// Account is what the screen of a bot shows of the interlocutor. A section nobody asked for is
// absent.
type Account struct {
	Account       string                `json:"account" doc:"Ручка аккаунта acc_… этой установки"`
	Lang          string                `json:"lang" doc:"Язык бота: ru или en"`
	Current       *int64                `json:"current" doc:"Подписка, которую показывает меню; null — подписок нет"`
	MenuMessageID *int64                `json:"menu_message_id" doc:"Сообщение меню; null — его нет"`
	Subscriptions []AccountSubscription `json:"subscriptions,omitzero"`
	Offers        []Offer               `json:"offers,omitzero" doc:"Продление и новые подписки, как в list-account-offers без kind"`
	Balance       *AccountBalance       `json:"balance,omitempty"`
	Membership    *Membership           `json:"membership,omitempty"`
}

// AccountSubscription is a subscription of the account. Its name is for a grant of users:read with
// pii alone (spec.FieldParts).
type AccountSubscription struct {
	User        int64             `json:"user"`
	Name        string            `json:"name"`
	TariffID    *int64            `json:"tariff_id" doc:"null — без тарифа"`
	Tariff      string            `json:"tariff" doc:"Название тарифа; пусто — без тарифа"`
	State       string            `json:"state" enum:"active,expiring,limited,expired,off"`
	ExpiresAt   *time.Time        `json:"expires_at" doc:"null — без срока"`
	Traffic     AccountTraffic    `json:"traffic"`
	DeviceMode  string            `json:"device_mode" enum:"bound,online" doc:"bound — места занимают привязанные устройства, online — предел на подключённые разом"`
	DeviceLimit *int64            `json:"device_limit" doc:"null — без предела"`
	DeviceCount int64             `json:"device_count" doc:"Сколько устройств привязано"`
	Vars        map[string]string `json:"vars" doc:"Переменные текстов на языке бота, кроме name"`
	Devices     []AccountDevice   `json:"devices,omitzero"`
	Pools       []AccountPool     `json:"pools,omitzero" doc:"Группы серверов со своим лимитом"`
}

// AccountTraffic is the main traffic of the period in bytes.
type AccountTraffic struct {
	Used     int64      `json:"used"`
	Limit    *int64     `json:"limit" doc:"null — без лимита"`
	Left     *int64     `json:"left" doc:"Сколько осталось вместе с пакетами; null — без лимита"`
	Packages int64      `json:"packages" doc:"Остаток пакетов"`
	ResetsAt *time.Time `json:"resets_at" doc:"null — трафик не сбрасывается"`
}

// Account is the account tgID with the sections of expand. The number of queries does not go by the
// subscriptions. Whose it is in the addon's words (Account.Account) the caller knows.
func (s *Service) Account(ctx context.Context, tgID int64, expand []string) (Account, error) {
	links, err := s.d.Store.Q.ListTgLinksOf(ctx, tgID)
	if err != nil {
		return Account{}, err
	}
	chat, err := s.d.Store.Q.GetTgChat(ctx, tgID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Account{}, err
	}
	out := Account{Lang: s.d.Lang(ctx), Current: currentOf(links, chat.Current)}
	if chat.MenuMsgID != 0 {
		out.MenuMessageID = &chat.MenuMsgID
	}
	with := func(section string) bool { return slices.Contains(expand, section) }
	if with(SectionSubscriptions) || with(SectionDevices) || with(SectionPools) {
		if out.Subscriptions, err = s.subscriptions(ctx, links, out.Lang, with(SectionDevices), with(SectionPools)); err != nil {
			return Account{}, err
		}
		out.Current = currentAmong(out.Subscriptions, chat.Current)
	}
	if with(SectionOffers) {
		c := sale{s: s, tgID: tgID, lang: out.Lang, links: len(links), users: links}
		if out.Offers, err = c.offers(ctx, nil); err != nil {
			return Account{}, err
		}
	}
	if with(SectionBalance) {
		b, err := s.Balance(ctx, tgID)
		if err != nil {
			return Account{}, err
		}
		out.Balance = &b
	}
	if with(SectionMembership) {
		m := s.Member(ctx, tgID, false)
		out.Membership = &m
	}
	return out, nil
}

// currentOf is the subscription the menu shows: the chosen one while it is among links, else the
// first linked; nil without any.
func currentOf(links []db.User, chosen int64) *int64 {
	if len(links) == 0 {
		return nil
	}
	if slices.ContainsFunc(links, func(u db.User) bool { return u.ID == chosen }) {
		return &chosen
	}
	return &links[0].ID
}

// currentAmong is currentOf by the subscriptions told: one deleted a moment ago is not among them.
func currentAmong(told []AccountSubscription, chosen int64) *int64 {
	links := make([]db.User, len(told))
	for i, s := range told {
		links[i].ID = s.User
	}
	return currentOf(links, chosen)
}

// subscriptions are links in their order as the account shows them; one deleted a moment ago is left
// out.
func (s *Service) subscriptions(ctx context.Context, links []db.User, lang string, devices, pools bool) ([]AccountSubscription, error) {
	q, now := s.d.Store.Q, s.d.Now()
	ids := idsOf(links)
	told, err := Load(ctx, q, ids, now)
	if err != nil {
		return nil, err
	}
	var bound map[int64][]AccountDevice
	if devices {
		if bound, err = Devices(ctx, q, ids); err != nil {
			return nil, err
		}
	}
	var own map[int64][]AccountPool
	if pools {
		if own, err = Pools(ctx, q, links, now); err != nil {
			return nil, err
		}
	}
	words := bottext.Words(lang)
	out := make([]AccountSubscription, 0, len(links))
	for _, u := range links {
		t, there := told[u.ID]
		if !there {
			continue
		}
		v := shown(u, t)
		v.Vars = words.Vars(t, now)
		delete(v.Vars, "name")
		if devices {
			v.Devices = orEmpty(bound[u.ID])
		}
		if pools {
			v.Pools = orEmpty(own[u.ID])
		}
		out = append(out, v)
	}
	return out, nil
}

// shown is subscription u, told of as t, without its words, devices and pools.
func shown(u db.User, t bottext.Subscription) AccountSubscription {
	v := AccountSubscription{User: u.ID, Name: t.Name, Tariff: t.Tariff, State: string(t.State), DeviceMode: model.DeviceModeBound,
		DeviceLimit: t.DeviceLimit, DeviceCount: t.Devices, ExpiresAt: timeOrNil(t.ExpiresAt),
		Traffic: AccountTraffic{Used: t.Used, Limit: t.Limit, Packages: t.Packages, ResetsAt: timeOrNil(t.ResetsAt)}}
	if u.TariffID.Valid {
		v.TariffID = &u.TariffID.Int64
	}
	if t.State == bottext.Off {
		v.State = stateOff
	}
	if t.OnlineLimit {
		v.DeviceMode = model.DeviceModeOnline
	}
	if t.Limit != nil {
		v.Traffic.Left = &t.Left
	}
	return v
}

func idsOf(users []db.User) []int64 {
	return model.Each(users, func(u db.User) int64 { return u.ID })
}

// timeOrNil is t, nil for the zero time.
func timeOrNil(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

// orEmpty is list, one without items for nil: a section asked for is there.
func orEmpty[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}
