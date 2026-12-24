package api

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
)

// The installations of addons v3 in the admin's API (spec §4.8, §4.9, §11.4): what each may do and
// how it does, a change of its grant, and the ways out: a suspension, a stop, a removal. What they may
// do is the admin's own word, so his own session alone changes any of it: neither an API key nor a
// support operator, who sees them by his level.

const (
	addonInstallsPath = "/api/v1/addon-installs"
	addonInstallPath  = addonInstallsPath + "/{iid}"
)

// AddonInstalls is what the admin's API of the installations of addons v3 works with besides their
// grants (AddonGrants). Each part is nil until the panel has it: without the host nothing starts, and
// an installation can still be read, suspended, stopped and removed.
type AddonInstalls struct {
	// Host is asked to run what a start brings back.
	Host v3auth.Host
	// Last tells how the last build the host was asked to run of an installation went.
	Last func(iid string) (v3host.Last, bool)
	// Builds are the images mikan addon build made on this server.
	Builds AddonBuilds
	// Health tells how the installations do.
	Health AddonHealths
	// Control is the panel's word to an addon itself.
	Control AddonControl
}

// AddonBuilds are the images the host has built of the admin's directories (v3host.Reader).
type AddonBuilds interface {
	// Builds are the records of the host, the newest first.
	Builds() []v3host.Build
	// BuiltManifest is the manifest the image of a build is installed by.
	BuiltManifest(imageID string) (string, error)
}

// AddonHealths tells how installations do (inbox.Healths).
type AddonHealths interface {
	// HealthList is how iids do, in one query whatever their number; one the panel knows nothing of is
	// not there.
	HealthList(ctx context.Context, iids []string) (map[string]inbox.Health, error)
}

// AddonControl is the control lane of the inbox (inbox.Control).
type AddonControl interface {
	// Stop asks an addon to finish what it has in hand and exit, for ten seconds at most.
	Stop(ctx context.Context, iid string, reason inbox.StopReason) error
	// Wake has the addons told at once of what changed for them.
	Wake()
}

type addonInstallInput struct {
	IID string `path:"iid" pattern:"^[a-z0-9-]{1,32}$"`
}

type addonInstallsOutput struct {
	Body struct {
		Installs []AddonInstallBrief `json:"installs" doc:"Установки по их id. Удалённых нет: их данные хранятся 30 дней для повторной установки"`
	}
}

type addonInstallOutput struct{ Body AddonInstallView }

func (h *handlers) registerAddonInstalls() {
	op := sessionOps(tagAddonsV3)
	list := op("list-addon-installs", http.MethodGet, addonInstallsPath, "Установленные аддоны", 0)
	list.Description = "Состояние каждой установки, её права кратко, одобренное обновление и здоровье. Аддоны v1 и v2 без версии v3 тоже здесь: `stopped` с причиной `protocol_removed`, а те, что не перешли, — `degraded` с `adoption_failed`."
	huma.Register(h.api, list, h.listAddonInstalls)
	get := op("get-addon-install", http.MethodGet, addonInstallPath, "Карточка установки аддона v3", 0)
	get.Description = "Права работающей версии и, если одобрено обновление, права его версии с разницей между ними: каждая область с текстом окна согласия, уровнем и тем, " +
		"сколько из запрошенного манифестом дано. Здоровье — по опросам и отчётам аддона, пока он сам не прошёл рукопожатие, его нет. У аддона v1 или v2 нет прав, но сказано, сколько данных он хранит. Удалённая установка — 404."
	huma.Register(h.api, get, h.getAddonInstall)
	h.registerAddonGrantEdit()
	h.registerAddonActions()
	h.registerAddonSuccessor()
	h.registerAddonMigration()
}

func (h *handlers) listAddonInstalls(ctx context.Context, _ *struct{}) (*addonInstallsOutput, error) {
	cards, err := h.d.AddonGrants.Cards(ctx, h.d.Store.Q)
	if err != nil {
		return nil, err
	}
	iids := make([]string, len(cards))
	for i, card := range cards {
		iids[i] = card.Install.IID
	}
	healths, err := h.addonHealths(ctx, iids)
	if err != nil {
		return nil, err
	}
	out := &addonInstallsOutput{}
	out.Body.Installs = make([]AddonInstallBrief, 0, len(cards))
	for _, card := range cards {
		terms, err := currentTerms(card, time.Time{})
		if err != nil {
			return nil, err
		}
		out.Body.Installs = append(out.Body.Installs, addonBrief(card, terms, healths[card.Install.IID]))
	}
	unmoved, err := h.unmovedAddons(ctx, "")
	if err != nil {
		return nil, err
	}
	out.Body.Installs = withUnmoved(out.Body.Installs, unmoved)
	return out, nil
}

func (h *handlers) getAddonInstall(ctx context.Context, in *addonInstallInput) (*addonInstallOutput, error) {
	if view, ok, err := h.unmovedAddon(ctx, in.IID); err != nil || ok {
		return &addonInstallOutput{Body: view}, err
	}
	card, err := h.addonCard(ctx, in.IID)
	if err != nil {
		return nil, err
	}
	view, err := h.addonInstallView(ctx, card)
	if err != nil {
		return nil, err
	}
	return &addonInstallOutput{Body: view}, nil
}

// addonCard is the installation iid, 404 for one that is not there or is removed.
func (h *handlers) addonCard(ctx context.Context, iid string) (v3store.InstallCard, error) {
	card, err := h.d.AddonGrants.Card(ctx, h.d.Store.Q, iid)
	return card, answerRefusal(err)
}

// addonHealths is how the installations do, nothing while the inbox does not run.
func (h *handlers) addonHealths(ctx context.Context, iids []string) (map[string]inbox.Health, error) {
	if h.d.AddonInstalls.Health == nil || len(iids) == 0 {
		return nil, nil
	}
	return h.d.AddonInstalls.Health.HealthList(ctx, iids)
}

// currentTerms are the terms of the grant in force of card, nil without one, and until the end of the
// developer mode of the admin who is to change it, zero for whoever only looks.
func currentTerms(card v3store.InstallCard, until time.Time) (*v3auth.GrantTerms, error) {
	if card.Current == nil {
		return nil, nil
	}
	return v3auth.TermsOf(card.Install, card.Current.Manifest, until)
}

// nextTerms are those of the approved update of card, nil without one.
func nextTerms(card v3store.InstallCard, until time.Time) (*v3auth.GrantTerms, error) {
	if card.Next == nil {
		return nil, nil
	}
	inst := card.Install
	inst.Grant = inst.Next
	return v3auth.TermsOf(inst, card.Next.Manifest, until)
}
