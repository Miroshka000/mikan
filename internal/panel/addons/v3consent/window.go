package v3consent

import (
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
)

// WindowInput is all a window of consent is built from. The rights come from the version's
// manifest and the installation's grant alone: a request names a version and what the admin chose.
type WindowInput struct {
	// Version is the version the admin looks at: its chain of trust holds (v3trust.Link,
	// v3trust.LinkLocal) and no document speaks against it (v3trust.InstallVerdict).
	Version v3trust.Verified
	// DevUntil is the end of the developer mode of the admin who looks, zero while it is off (§2.8).
	DevUntil time.Time
	// Build is the host's record of the image of the version, nil for one mikan addon build did not
	// make on this server. The developer mode covers no other image.
	Build *ConsentBuild
	// HostFeatures are the capabilities the host reports, and PanelHosts the panel's own names
	// (spec.CheckEnv).
	HostFeatures, PanelHosts []string
	// KVLimitMiB is the quota of an addon's own storage, 0 for none (addonkv.LimitMiB).
	KVLimitMiB int64
	// Tariffs are those a subscription can be created on now.
	Tariffs []ConsentOption
	// Installed is the installation the version updates or rolls back, nil for a new one.
	Installed *Installed
	// Previous are the installations whose data a new one may get in their place.
	Previous []Previous
	// Choices are what the admin chose in the window; without any it is what he sees first.
	Choices ConsentChoices
}

// Installed is an installation by the build it runs: its version and the slot current of its grant.
type Installed struct {
	Version string
	Grant   v3auth.GrantRecord
	// Next is the slot of an update approved before, nil without one.
	Next *v3auth.GrantRecord
	// Manifest are the bytes of the manifest Grant was approved with (addon_manifests).
	Manifest []byte
	// Settings are the values of its form, nil while nobody has filled it in.
	Settings map[string]any
	// PublicChats is v3auth.Install.PublicChats: the chats stay granted under the version.
	PublicChats bool
}

// ConsentWindow is the window of consent of a version (§4.8) in one language. Everything in it is
// plain text: whoever puts it into a page escapes it.
type ConsentWindow struct {
	Ref              string `json:"ref"`
	Version          string `json:"version"`
	InstalledVersion string `json:"installed_version,omitempty" doc:"Версия, которая работает сейчас; нет — новая установка"`
	// Suspended is nil unless the build in force is suspended.
	Suspended   *ConsentSuspension `json:"suspended,omitempty" doc:"Установка приостановлена: одобрение снимет приостановку, и аддон снова заработает, если его не остановили"`
	Name        string             `json:"name" doc:"Название из манифеста, слова автора"`
	Description string             `json:"description,omitempty" doc:"Описание из манифеста, слова автора"`
	Homepage    string             `json:"homepage,omitempty"`
	Tier        string             `json:"tier" enum:"official,verified,community,local"`
	// Publisher is nil for the admin's own unsigned addon.
	Publisher *ConsentPublisher `json:"publisher,omitempty" doc:"Нет — свой аддон без подписи"`
	Source    *ConsentSource    `json:"source,omitempty" doc:"Репозиторий и коммит, из которых собрана версия, по слову автора"`
	Digest    string            `json:"digest"`
	Runtime   ConsentRuntime    `json:"runtime"`
	Build     *ConsentBuild     `json:"build,omitempty" doc:"Из чего собран образ, по записи сервера; нет — образ собран не командой mikan addon build на этом сервере"`

	Danger         string     `json:"danger" enum:"low,sens,crit"`
	RequiresReauth bool       `json:"requires_reauth" doc:"Одобрение идёт с паролем и кодом 2FA, если она включена"`
	RequiresAck    bool       `json:"requires_ack" doc:"Одобрение идёт с отметкой ack: код не проверен mikan"`
	Ready          bool       `json:"ready" doc:"false — одобрить нельзя: у права с сегментом не заданы условия (needs)"`
	DevUntil       *time.Time `json:"dev_until,omitempty" doc:"Среди прав есть права режима разработчика: до этого времени работает грант"`

	Scopes        []ConsentScope        `json:"scopes"`
	Contacts      *ConsentContacts      `json:"contacts,omitempty" doc:"Окно контактов; нет — ни одно право к контактам не относится"`
	Pairs         []ConsentPair         `json:"pairs" doc:"Что аддон читает и куда может это отправить"`
	Contributions []ConsentContribution `json:"contributions" doc:"Что аддон добавляет в панель"`
	Inactive      []ConsentInactive     `json:"inactive" doc:"Что есть в манифесте, но пока не работает"`
	Egress        []string              `json:"egress" doc:"Куда аддон подключается, строка на хост"`
	Links         []string              `json:"links" doc:"Куда ведут ссылки, которые получат подписчики, строка на хост"`
	Secrets       []ConsentSecret       `json:"secrets"`
	KVLimitMiB    int64                 `json:"kv_limit_mib" doc:"Сколько МиБ аддон может хранить в панели; 0 — без предела"`
	Diff          ConsentDiff           `json:"diff"`
	Unfilled      *ConsentUnfilled      `json:"unfilled,omitempty" doc:"Что новая версия платёжного адаптера просит заполнить"`
	Previous      []ConsentPrevious     `json:"previous" doc:"Чьи данные может получить новая установка: остановленные аддоны прежних протоколов, этот же аддон с другим ключом издателя и он же, удалённый недавно. Первым — с тем же именем"`

	ConsentSHA256 string `json:"consent_sha256" doc:"Хэш показанного вместе с выбором: с ним идёт одобрение, другой — 409 permissions_changed"`

	// decision is what the window approves, of a window Build made alone.
	decision *decision
}

// ConsentSuspension is what keeps an installation from running.
type ConsentSuspension struct {
	Reason string    `json:"reason" enum:"admin,emergency_stop,revoked,key_revoked,outdated,dev_mode"`
	At     time.Time `json:"at"`
}

// ConsentPublisher is the publisher of a version.
type ConsentPublisher struct {
	NS        string `json:"ns"`
	FP        string `json:"fp" doc:"Отпечаток ключа, которым подписана версия"`
	FormerKey bool   `json:"former_key,omitempty" doc:"Версию подписал прежний ключ издателя: с тех пор он его сменил"`
}

// ConsentSource is where a version was built from, by the word of its author.
type ConsentSource struct {
	Repo   string `json:"repo"`
	Commit string `json:"commit"`
}

// ConsentRuntime is how a version runs.
type ConsentRuntime struct {
	Type  string  `json:"type" enum:"container,external,wasm"`
	Image string  `json:"image,omitempty"`
	MemMB int     `json:"mem_mb,omitempty"`
	CPUs  float64 `json:"cpus,omitempty"`
}

// ConsentBuild is what an image mikan addon build made on this server was made of (§2.8), by the
// record of the host.
type ConsentBuild struct {
	ImageID       string    `json:"image_id" doc:"ID образа, он же digest версии"`
	ContextSHA256 string    `json:"context_sha256" doc:"sha256 архива каталога, из которого собран образ"`
	From          []string  `json:"from" doc:"Строки FROM из Dockerfile"`
	External      []string  `json:"external" doc:"Другие строки Dockerfile, которые берут что-то не из каталога: COPY --from, ADD с адреса и подобные"`
	BuiltAt       time.Time `json:"built_at"`
}

// ConsentScope is a scope of the window: what the addon asks, what the admin gives of it and what
// else he may choose.
type ConsentScope struct {
	Scope    string `json:"scope"`
	Title    string `json:"title"`
	Text     string `json:"text" doc:"Что право даёт аддону при нынешнем выборе"`
	Why      string `json:"why,omitempty" doc:"Зачем право аддону, слова автора"`
	Danger   string `json:"danger" enum:"low,sens,crit"`
	Optional bool   `json:"optional" doc:"Право можно не дать: аддон работает и без него"`
	Given    bool   `json:"given" doc:"false — админ не даёт право; text и danger тогда говорят, каким оно было бы"`

	Objects   string            `json:"objects,omitempty" doc:"Чьи объекты открывает право; нет — у области объектов нет"`
	CountsAs  string            `json:"counts_as,omitempty" doc:"Как право считается на деле: сегмент по полю, которое аддон меняет сам, — это all"`
	Selectors []ConsentSelector `json:"selectors,omitempty" doc:"Из чего выбирает админ, если есть выбор"`
	Segment   *spec.Segment     `json:"segment,omitempty" doc:"Условия сегмента"`
	Fields    []ConsentField    `json:"fields,omitempty" doc:"Классы полей, которые просит аддон"`
	Limits    []ConsentLimit    `json:"limits,omitempty"`
	Lists     []ConsentList     `json:"lists,omitempty"`
	Ranges    []ConsentRange    `json:"ranges,omitempty"`

	Needs []string `json:"needs,omitempty" doc:"Чего не хватает праву: segment — без условий его не одобрить; имя списка или диапазона — без выбора не заработает; область — без неё право не выдаётся"`
	Note  string   `json:"note,omitempty" doc:"То же словами"`
}

// ConsentSelector is a selector the admin may give a scope with.
type ConsentSelector struct {
	Objects string `json:"objects"`
	Title   string `json:"title"`
}

// ConsentField is a class of fields a scope asks above its own.
type ConsentField struct {
	Class string `json:"class" enum:"pii,credential"`
	Title string `json:"title"`
	Given bool   `json:"given"`
}

// ConsentLimit is a budget of a scope with a number.
type ConsentLimit struct {
	Name   string `json:"name"`
	Title  string `json:"title"`
	Value  int64  `json:"value"`
	Max    int64  `json:"max" doc:"Сколько просит аддон: больше не дать"`
	Unit   string `json:"unit" doc:"Единица из справочника бюджетов: bytes — байты, minor_currency — сотые валюты баланса"`
	Window string `json:"window,omitempty" enum:"1s,1m,1h,1d" doc:"За какое время считается; нет — предел одного действия"`
}

// ConsentList is a budget of a scope that is a list the admin makes.
type ConsentList struct {
	Name    string          `json:"name"`
	Title   string          `json:"title"`
	Chosen  []int64         `json:"chosen"`
	Options []ConsentOption `json:"options"`
}

// ConsentOption is an object of the panel to choose.
type ConsentOption struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// ConsentRange is a budget of a scope that bounds a price in each currency.
type ConsentRange struct {
	Name       string             `json:"name"`
	Title      string             `json:"title"`
	Chosen     v3auth.PriceRanges `json:"chosen" doc:"Границы по валютам в минимальных единицах; валюты нет — цен в ней аддон не ставит"`
	Currencies []ConsentCurrency  `json:"currencies"`
}

// ConsentCurrency is a currency the panel has prices in.
type ConsentCurrency struct {
	Code string `json:"code"`
	Exp  int    `json:"exp" doc:"Сколько знаков после запятой: у RUB 2, у XTR 0"`
}

// ConsentContacts is the window of contacts of an installation (§4.1).
type ConsentContacts struct {
	WindowDays int    `json:"window_days"`
	MaxDays    int    `json:"max_days" doc:"Сколько просит аддон: больше не дать"`
	Why        string `json:"why,omitempty" doc:"Слова автора"`
}

// ConsentPair is what the addon reads and every way it can leave the panel by (И6).
type ConsentPair struct {
	Reads string   `json:"reads"`
	To    []string `json:"to"`
}

// ConsentContribution is a contribution that works.
type ConsentContribution struct {
	Point string   `json:"point" doc:"Путь в contributes манифеста"`
	Text  string   `json:"text"`
	Items []string `json:"items,omitempty" doc:"Что именно: страницы, события, возможности платёжного адаптера"`
	// Danger is the contribution's own level; one without it has that of its scopes.
	Danger string `json:"danger,omitempty" enum:"low,sens,crit"`
}

// ConsentInactive is a contribution or a scope of the manifest that waits (§3.4).
type ConsentInactive struct {
	Point  string `json:"point,omitempty"`
	Scope  string `json:"scope,omitempty"`
	Title  string `json:"title"`
	Reason string `json:"reason" enum:"phase,unsupported"`
	Note   string `json:"note"`
}

// ConsentSecret is a secret the admin will enter (§9.3).
type ConsentSecret struct {
	Name     string   `json:"name"`
	Title    string   `json:"title" doc:"Слова автора"`
	Text     string   `json:"text" doc:"Что аддон может с секретом"`
	Hosts    []string `json:"hosts" doc:"Хосты манифеста, на которые секрет уходит"`
	Delivery string   `json:"delivery" enum:"ref,value"`
}

// ConsentDiff is how the version differs from the build in force once the admin approves it as the
// window shows it (§4.8). A new installation has nothing in it.
type ConsentDiff struct {
	Widens   bool            `json:"widens" doc:"Версия просит больше прежней или даёт аддону то, чего у него нет: обновление идёт через окно"`
	Added    []ConsentChange `json:"added"`
	Widened  []ConsentChange `json:"widened"`
	Removed  []ConsentChange `json:"removed"`
	Narrowed []ConsentChange `json:"narrowed"`
	Withheld []ConsentChange `json:"withheld" doc:"Чего версия просит сверх прежней, а админ не даёт: остаётся его выбор"`
	// BaseUnknown says that this panel no longer takes the manifest of the build in force, whose
	// rules are stricter by now, so all but the permissions stands here as new.
	BaseUnknown bool `json:"base_unknown,omitempty" doc:"Манифест прежней версии эта панель уже не принимает: всё, кроме прав, показано как новое"`
}

// ConsentChange is one change, told in full by its text.
type ConsentChange struct {
	Axis  string `json:"axis" doc:"Что изменилось: scope, objects, fields, limit, contacts, egress, links, secret, contribution, runtime, publisher и их части"`
	Scope string `json:"scope,omitempty"`
	Item  string `json:"item,omitempty"`
	Text  string `json:"text"`
}

// ConsentUnfilled is what a new version of a payment adapter asks the admin to fill in, which the
// version before did not.
type ConsentUnfilled struct {
	Note  string                `json:"note"`
	Items []ConsentUnfilledItem `json:"items"`
}

// ConsentUnfilledItem is a field of the form or a secret without a value.
type ConsentUnfilledItem struct {
	Kind  string `json:"kind" enum:"setting,secret"`
	Name  string `json:"name"`
	Title string `json:"title" doc:"Слова автора"`
}
