package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/panel/store/db"
)

// What came of the addons of v1 and v2 with the update to v3, and what is left for the admin to do about it
// (spec §16.8): the live keys of the API found in their data, the settings of adapters long gone, another
// try at what failed.

const addonMigrationPath = "/api/v1/addon-migration"

// AddonMigrationSummary is the summary of the update for the admin.
type AddonMigrationSummary struct {
	State       string              `json:"state" enum:"none,waiting_host,running,done" doc:"none — переносить было нечего; waiting_host — панель ждёт план перехода от сервера; running — переносит; done — закончила, неудавшееся пробует снова сама"`
	Code        string              `json:"code,omitempty" doc:"Почему не подошёл прежний план; host_outdated — сервер не умеет аддоны v3, нужен mikan update"`
	Text        *AddonWords         `json:"text,omitempty" doc:"Что значит code"`
	FromRelease string              `json:"from_release,omitempty" doc:"Версия панели до обновления, если сервер её назвал"`
	Release     string              `json:"release,omitempty"`
	FinishedAt  *time.Time          `json:"finished_at,omitempty"`
	Dismissed   bool                `json:"dismissed" doc:"Админ закрыл итог, и нового с тех пор нет"`
	Addons      []AddonMoved        `json:"addons"`
	Found       []AddonFoundSecret  `json:"found" doc:"Учётные данные панели, которые были у аддонов. Из данных аддонов они уже убраны"`
	Webhooks    []AddonMovedWebhook `json:"webhooks" doc:"Вебхуки на адреса остановленных аддонов, какими их оставил переход. Нынешнее состояние — в /webhooks"`
	OldBackups  bool                `json:"old_backups" doc:"В резервных копиях до перехода ключи платёжных провайдеров лежат открытым текстом"`
	Hidden      []string            `json:"hidden" enum:"found,webhooks" doc:"Что не показано оператору поддержки: пустой список тогда не значит, что ничего нет"`
}

// AddonMoved is what became of an addon of v1 or v2.
type AddonMoved struct {
	IID         string             `json:"iid"`
	Ref         string             `json:"ref,omitempty" doc:"Издатель и имя; нет — у аддона нет установки"`
	Outcome     string             `json:"outcome" enum:"pending,moved,pending_consent,stopped,failed,leftover,replaced,removed" doc:"pending — ещё не перенесён; moved — перешёл; pending_consent — перешёл и ждёт согласия на права; stopped — остановлен, данные целы; failed — не перешёл, данные целы; leftover — остались настройки адаптера, которого давно нет; replaced — поверх поставлена версия v3; removed — админ удалил"`
	Code        string             `json:"code,omitempty" doc:"Почему не перешёл"`
	Text        *AddonWords        `json:"text,omitempty" doc:"Что значит code"`
	Protocol    int                `json:"protocol" enum:"1,2"`
	Orphan      bool               `json:"orphan" doc:"На сервере аддона не было, данные нашлись только в панели"`
	FromVersion string             `json:"from_version,omitempty"`
	ToVersion   string             `json:"to_version,omitempty" doc:"Версия v3, на которую аддон перешёл или должен был перейти"`
	Warnings    []AddonMoveWarning `json:"warnings"`
}

// AddonMoveWarning is what did not go over with an addon.
type AddonMoveWarning struct {
	Code   string `json:"code" enum:"grant_missing,grant_unreadable,right_unknown,scope_withheld,settings_unreadable,setting_not_moved,secret_not_moved" doc:"grant_missing — панель не знает прав аддона; grant_unreadable — они не читаются; right_unknown — такого права в v2 не было; scope_withheld — обязательная область ждёт согласия; settings_unreadable — настройки не читаются и остались как были; setting_not_moved и secret_not_moved — поле нужно заполнить заново"`
	Field  string `json:"field,omitempty" doc:"Право, область, настройка или секрет. Значений здесь нет"`
	Reason string `json:"reason,omitempty" doc:"Код проверки, которую значение не прошло; credential — это учётные данные панели; in_form — такое выбирает только админ, в форме"`
}

// AddonFoundSecret is a credential of the panel an addon had. The value is nowhere in the panel.
type AddonFoundSecret struct {
	ID      int64          `json:"id"`
	IID     string         `json:"iid,omitempty" doc:"Аддон, в данных которого нашлось; нет у найденного по адресу"`
	Source  string         `json:"source" enum:"kv,settings,address" doc:"kv — в хранилище аддона; settings — в настройках адаптера; address — ключом ходили с этого сервера или из сети аддонов: может быть, и ваш скрипт"`
	Kind    string         `json:"kind" doc:"Что это: api_key — ключ API, остальное — другие учётные данные панели"`
	Count   int            `json:"count" doc:"Сколько раз встретилось"`
	FoundAt time.Time      `json:"found_at"`
	Key     *AddonFoundKey `json:"key,omitempty" doc:"Ключ API, если это он"`
}

// AddonFoundKey is a key of the API as the list of keys shows it.
type AddonFoundKey struct {
	Name     string `json:"name"`
	Prefix   string `json:"prefix"`
	Scope    string `json:"scope"`
	Live     bool   `json:"live" doc:"false — ключа уже нет, решать нечего; name и prefix тогда бывают пустыми"`
	Decision string `json:"decision,omitempty" enum:"pending,revoked,kept" doc:"pending — ждёт решения, до него итог не закрыть; нет — решение не обязательно"`
}

// AddonMovedWebhook is an endpoint of the panel that went to a stopped addon.
type AddonMovedWebhook struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Host       string `json:"host" doc:"Без пути: в нём бывает токен"`
	IID        string `json:"iid,omitempty" doc:"Чей это был адрес, если известно"`
	Unresolved bool   `json:"unresolved" doc:"true — имя не ответило, и вебхук остался включён: проверьте, куда он ведёт"`
}

type addonMigrationOutput struct{ Body AddonMigrationSummary }

type addonMigrationKeysInput struct {
	Body struct {
		Revoke []int64 `json:"revoke,omitempty" maxItems:"1000" doc:"id находок из found, а не ключей: эти ключи удаляются"`
		Keep   []int64 `json:"keep,omitempty" maxItems:"1000" doc:"id находок, чьи ключи остаются"`
	}
}

type addonMigrationRetryInput struct {
	Body struct {
		IID string `json:"iid,omitempty" pattern:"^[a-z0-9-]{1,32}$" doc:"Какой аддон; пусто — все, что не перешли"`
	}
}

func (h *handlers) registerAddonMigration() {
	op := sessionOps(tagAddonsV3)
	get := op("get-addon-migration", http.MethodGet, addonMigrationPath, "Итог перехода аддонов на v3", 0)
	get.Description = "Что стало с аддонами v1 и v2: кто перешёл, остановлен или не перешёл и почему, какие учётные данные панели нашлись в их данных, какие вебхуки выключены. " +
		"Значений, имён ключей хранилища и путей вебхуков здесь нет."
	huma.Register(h.api, get, h.getAddonMigration)
	keys := op("decide-addon-migration-keys", http.MethodPost, addonMigrationPath+"/keys", "Отозвать или оставить найденные ключи API", http.StatusNoContent)
	keys.Description = "Решение принимается сразу по всем местам, где нашёлся ключ. Чужой id — 404, и ни один ключ не меняется. Ключ и в `revoke`, и в `keep` — 422."
	huma.Register(h.api, keys, h.decideAddonMigrationKeys)
	leftover := op("delete-addon-leftover", http.MethodDelete, addonMigrationPath+"/leftovers/{iid}", "Удалить настройки адаптера, которого давно нет", http.StatusNoContent)
	leftover.Description = "Только для исхода `leftover`: у любого другого аддона — 404. Вместе с настройками уходят ключи провайдера."
	huma.Register(h.api, leftover, h.deleteAddonLeftover)
	dismiss := op("dismiss-addon-migration", http.MethodPost, addonMigrationPath+"/dismiss", "Закрыть итог перехода", http.StatusNoContent)
	dismiss.Description = "Найденный ключ API без решения — 409 `addon_keys_undecided`, переход не закончен — 409 `migration_pending` с `Retry-After`. Появится новое — итог откроется снова."
	huma.Register(h.api, dismiss, h.dismissAddonMigration)
	retry := op("retry-addon-migration", http.MethodPost, addonMigrationPath+"/retry", "Повторить перенос того, что не перешло", http.StatusAccepted)
	retry.Description = "Панель пробует снова в фоне. Если дело в самом плане, она просит у сервера новый, с нынешними версиями каталога. Аддон, который не числится неудавшимся, — 404, сервер без аддонов v3 — 409 `host_outdated`."
	huma.Register(h.api, retry, h.retryAddonMigration)
}

func (h *handlers) getAddonMigration(ctx context.Context, _ *struct{}) (*addonMigrationOutput, error) {
	if h.d.AddonMove == nil {
		return &addonMigrationOutput{Body: migrationView(v3migrate.Summary{Progress: v3migrate.ProgressNone})}, nil
	}
	s, err := h.d.AddonMove.Summary(ctx)
	if err != nil {
		return nil, err
	}
	view := migrationView(s)
	if g, operator := supportGrantOf(ctx); operator {
		view.hide(g)
	}
	return &addonMigrationOutput{Body: view}, nil
}

// hide takes out what the admin alone reads: his keys, and from an operator without the extended mode the
// webhooks, whose list is closed to him too.
func (v *AddonMigrationSummary) hide(g db.SupportGrant) {
	v.Found, v.Hidden = []AddonFoundSecret{}, []string{"found"}
	if !g.Extended {
		v.Webhooks, v.Hidden = []AddonMovedWebhook{}, append(v.Hidden, "webhooks")
	}
}

func migrationView(s v3migrate.Summary) AddonMigrationSummary {
	v := AddonMigrationSummary{State: string(s.Progress), Code: s.Code, Text: moveCodeText(s.Code), FromRelease: s.FromRelease, Release: s.Release,
		FinishedAt: timeOrNil(s.FinishedAt), Dismissed: s.Dismissed, Addons: make([]AddonMoved, 0, len(s.Addons)), Found: make([]AddonFoundSecret, 0, len(s.Found)),
		Webhooks: make([]AddonMovedWebhook, 0, len(s.Webhooks)), OldBackups: s.OldBackups, Hidden: []string{}}
	for _, a := range s.Addons {
		moved := AddonMoved{IID: a.IID, Ref: a.Ref, Outcome: a.Outcome, Code: a.Code, Text: moveCodeText(a.Code), Protocol: a.Protocol, Orphan: a.Orphan,
			FromVersion: a.From, ToVersion: a.To, Warnings: make([]AddonMoveWarning, 0, len(a.Warnings))}
		for _, w := range a.Warnings {
			moved.Warnings = append(moved.Warnings, AddonMoveWarning(w))
		}
		v.Addons = append(v.Addons, moved)
	}
	for _, f := range s.Found {
		found := AddonFoundSecret{ID: f.ID, IID: f.IID, Source: f.Source, Kind: f.Kind, Count: f.Count, FoundAt: f.FoundAt.UTC()}
		if f.Kind == string(credscan.KindAPIKey) {
			key := AddonFoundKey(f.Key)
			found.Key = &key
		}
		v.Found = append(v.Found, found)
	}
	for _, w := range s.Webhooks {
		v.Webhooks = append(v.Webhooks, AddonMovedWebhook{ID: w.ID, Name: w.Name, Host: w.Host, IID: w.IID, Unresolved: w.Unresolved})
	}
	return v
}

// moveCodeText says what a code of the move means, nil for "".
func moveCodeText(code string) *AddonWords {
	if code == "" {
		return nil
	}
	text, own := v3migrate.CodeTexts[code]
	if !own {
		text = spec.Errors[code].Text
	}
	return &AddonWords{Ru: text.Ru, En: text.En}
}

// mayDecideMove refuses whoever is not the admin himself, and any change where no move is ever made.
func (h *handlers) mayDecideMove(ctx context.Context, field string) error {
	if err := requireOwner(ctx, field); err != nil {
		return err
	}
	if h.d.AddonMove == nil {
		return huma.Error409Conflict("addons_v3_off")
	}
	return nil
}

func (h *handlers) decideAddonMigrationKeys(ctx context.Context, in *addonMigrationKeysInput) (*struct{}, error) {
	if err := h.mayDecideMove(ctx, "revoke"); err != nil {
		return nil, err
	}
	err := h.d.AddonMove.Decide(ctx, v3migrate.Decision{Revoke: in.Body.Revoke, Keep: in.Body.Keep}, sessionOf(ctx).AdminID)
	if errors.Is(err, v3migrate.ErrDecidedTwice) {
		return nil, fieldErr("body.keep", "addon_key_both")
	}
	return nil, answerRefusal(err)
}

func (h *handlers) deleteAddonLeftover(ctx context.Context, in *addonInstallInput) (*struct{}, error) {
	if err := h.mayDecideMove(ctx, "iid"); err != nil {
		return nil, err
	}
	return nil, answerRefusal(h.d.AddonMove.DropLeftover(ctx, in.IID, sessionOf(ctx).AdminID))
}

func (h *handlers) dismissAddonMigration(ctx context.Context, _ *struct{}) (*struct{}, error) {
	if err := h.mayDecideMove(ctx, "id"); err != nil {
		return nil, err
	}
	err := h.d.AddonMove.Dismiss(ctx)
	if errors.Is(err, v3migrate.ErrKeysUndecided) {
		return nil, huma.Error409Conflict("addon_keys_undecided")
	}
	return nil, answerRefusal(err)
}

func (h *handlers) retryAddonMigration(ctx context.Context, in *addonMigrationRetryInput) (*struct{}, error) {
	if err := h.mayDecideMove(ctx, "iid"); err != nil {
		return nil, err
	}
	return nil, answerRefusal(h.d.AddonMove.Retry(ctx, in.Body.IID))
}
