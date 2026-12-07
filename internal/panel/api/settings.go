package api

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/frontpage"
	"mikan/internal/hostname"
	"mikan/internal/panel/acme"
	"mikan/internal/panel/dnscheck"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/selfaddr"
	"mikan/internal/panel/server"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subsrc"
	"mikan/internal/proto"
	"mikan/internal/release"
	submodel "mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/serve"
	"mikan/internal/sub/xray"
	"mikan/internal/textutil"
)

type SettingsView struct {
	Brand        string `json:"brand"`
	PanelAppName string `json:"panel_app_name" doc:"Название панели, установленной как приложение (ярлык на рабочем столе, в меню, на главном экране); пусто — бренд, без бренда — mikan"`
	SupportURL   string `json:"support_url"`
	SubTitle     string `json:"sub_title" doc:"Название подписки в приложениях (заголовок profile-title); пусто — бренд. Переменные: {brand} — бренд, {name} — имя пользователя, {date} — дата окончания (ДД.ММ.ГГГГ, МСК), {days} — дней осталось, {used} — израсходовано, {left} — осталось трафика, {total} — всего, {devices} — привязанные устройства (2/3); без срока или лимита — ∞"`
	Announce     string `json:"sub_announce" doc:"Объявление над профилем в приложениях (заголовок announce): Happ и v2RayTun показывают его под названием подписки; пусто — нет. Те же переменные, что в sub_title"`
	AnnounceURL  string `json:"sub_announce_url" doc:"Куда ведёт нажатие на объявление"`
	AppBranding  bool   `json:"app_branding" doc:"Брендинг в приложениях, читающих операторские заголовки (ClashFest, SlothClash): название, логотип, цвет, ссылки"`

	PaymentAccess domain.PaymentAccess `json:"sub_payment_access"`

	InactiveServer bool   `json:"sub_inactive_server" doc:"Подписка, которая не может подключиться (кончился срок или трафик, отключена), получает вместо серверов одну запись с объяснением"`
	InactiveText   string `json:"sub_inactive_text" doc:"Свой текст этой записи; пусто — свой по причине. Переменные как в названии подписки"`
	XrayJSON       bool   `json:"sub_xray_json" doc:"Happ и INCY получают полные конфиги Xray (JSON) вместо ссылок: маршрутизация, DNS и «Авто» панели доходят до них; запрос с ?format= получает свой формат в любом случае"`
	SubLogDays     int    `json:"sub_log_days" doc:"Сколько дней хранится журнал запросов подписок: время, адрес, приложение, сработавшее правило, ответ; 0 — журнал выключен"`
	SiteTemplate   string `json:"site_template" enum:",maintenance,cats,custom" doc:"Первая страница по адресу панели для посторонних: пусто — ответ 404, maintenance — технические работы, cats — котики-кликер"`
	SiteOwn        bool   `json:"site_own" doc:"В data/panel/www есть своя страница: шаблон не действует"`
	SitePage       bool   `json:"site_page" doc:"Своя заглушка из конструктора сохранена: её можно выбрать (custom)"`
	BrandAccent    string `json:"brand_accent" doc:"Цвет бренда #RRGGBB; пусто — цвет приложения"`
	BrandLogoURL   string `json:"brand_logo_url" doc:"Логотип: https, PNG, WebP или JPEG до 512 КБ; пусто — значок приложения"`
	PublicHost     string `json:"public_host"`
	Domain         string `json:"domain"`
	SubExternal    bool   `json:"sub_external" doc:"Домен подписки обслуживает внешний mikan-sub"`
	SubDomain      string `json:"sub_domain" doc:"Свой домен для ссылок подписки; пусто — адрес панели"`
	// FormerDomains are the names the panel answered at before (acme.Formers).
	FormerDomains []acme.FormerStatus `json:"former_domains" doc:"Прежние домены панели и подписок (и адрес панели, у которой не было домена): старые ссылки, вебхуки и ключи нод работают через них, пока имя ведёт на сервер"`
	// SubCertificate is the subscription domain's own certificate; absent in development.
	SubCertificate  *acme.Status   `json:"sub_certificate,omitempty" doc:"Сертификат домена подписки: kind off — домен не задан"`
	PanelPort       int            `json:"panel_port"`
	SubPort         int            `json:"sub_port" doc:"Отдельный порт подписок; 0 — порт панели. Порт панели отдаёт подписки в любом случае"`
	SubPortError    string         `json:"sub_port_error,omitempty" doc:"sub_port_busy — сохранённый порт занят на сервере, подписки пока идут через порт панели"`
	QuietHourUTC    int            `json:"quiet_hour_utc" doc:"Час (UTC), когда пополняется пул слотов: переподключение QUIC-клиентов"`
	AdminURL        string         `json:"admin_url"`
	SubBaseURL      string         `json:"sub_base_url"`
	SubGroupMain    string         `json:"sub_group_main" doc:"Главная группа в Clash-приложениях"`
	SubGroupAuto    string         `json:"sub_group_auto" doc:"Группа автовыбора самого быстрого подключения"`
	SubRules        string         `json:"sub_rules" doc:"Свои правила Clash: по строке TYPE,VALUE,TARGET[,no-resolve] или логическое AND/OR/NOT,((TYPE,VALUE),(TYPE,VALUE)),TARGET; TARGET — DIRECT, REJECT, REJECT-DROP, PROXY, группа, node:<id>, inbound:<id> или proto:<тип>; # — комментарий"`
	RuleTargets     []string       `json:"rule_targets" doc:"Куда правило может направить трафик: DIRECT, REJECT, REJECT-DROP, PROXY и группы"`
	SubRouting      string         `json:"sub_routing" enum:"ru_direct,all,blocked" doc:"Маршруты в Clash-приложениях: ru_direct — российские сайты и IP напрямую по геобазам mihomo, all — всё через VPN, blocked — через VPN только заблокированное (списки privWL-clash), остальное напрямую"`
	SubRoutes       routing.Routes `json:"sub_routes" doc:"Куда идут сервисы (services: id → vpn, direct, block, node:<id>, inbound:<id> или proto:<тип>), какие приложения и сайты идут мимо VPN (direct) и свои DNS (dns). Каталог — GET /api/v1/settings/routes/catalog"`
	Fingerprint     string         `json:"client_fingerprint" doc:"Отпечаток TLS (uTLS) у клиентов, если у подключения не задан свой: chrome, firefox, safari, ios, android, edge, 360, qq, random, randomized или своё значение"`
	TLSFragment     string         `json:"tls_fragment" enum:"off,record,tcp" doc:"Дробить TLS ClientHello клиентов по умолчанию, у всех подходящих адресов, где не задано своё: off — не дробить, record — на TLS-записи одним пакетом, tcp — каждую запись отдельным TCP-пакетом с паузой"`
	AutoPort        bool           `json:"auto_port" doc:"Переносить подключение на другой порт, если клиенты перестали до него доходить"`
	AutoAddress     bool           `json:"auto_public_host" doc:"Панель сама сохраняет новый «Адрес сервера» (IP), когда сохранённый перестал вести на неё, а новый проверен: хостер сменил IP, панель переехала"`
	AutoNodeAddress bool           `json:"auto_node_address" doc:"Панель сама переносит удалённую ноду на новый IP, когда не может достучаться до неё по старому, а нода прислала hello с нового и ответила там"`
	// SubInstallCommand installs or updates an external mikan-sub of this panel's release; empty
	// for a development build or without the panel's HTTPS address.
	SubInstallCommand string `json:"sub_install_command,omitempty" doc:"Установка или обновление внешнего mikan-sub. Добавьте --domain с доменом подписок"`
	// AddressCheck is the panel's last look at its address; absent where it does not look.
	AddressCheck  *selfaddr.AddressStatus `json:"address_check,omitempty" doc:"Последняя проверка адреса сервера: ведёт ли он на эту панель"`
	AutoSNI       bool                    `json:"auto_sni" doc:"Менять сайт маскировки REALITY, если он перестал подходить"`
	DeviceReports bool                    `json:"device_reports" doc:"Принимать отчёты приложений mikan (Mikan, Kabosu): какие серверы у них не работают и в какой сети. Их видно по нодам, автоподбор учитывает их рядом с активностью устройств. Выключено: приложения получают 404, автоподбор отчёты не учитывает"`
	WideScan      bool                    `json:"wide_sni_scan" doc:"Искать сайты маскировки REALITY не только в /24 ноды, но и в соседних /24 её /16, до 20 найденных сайтов или 2 минут. Много подключений: хостер может принять это за сканирование сети"`
	AnyPort       bool                    `json:"any_port" doc:"Когда запасные порты (2053, 2083…) заняты, панель сама берёт любой свободный из 20000-32767: для нового подключения без порта и при автопереносе. Эти порты установщик в файрволе не открывает"`
	SupportAccess bool                    `json:"support_access" doc:"Разрешить доступ для поддержки (Настройки → Безопасность). Выключено: новый доступ не выдать, действующий закрывается. MIKAN_SUPPORT_ACCESS=off в .env сервера выключает его независимо от этой настройки"`
	// Devices: see domain.Devices.
	DeviceBinding bool `json:"device_binding" doc:"Привязывать подписку к устройствам: у каждого устройства свои ключи"`
	RequireHWID   bool `json:"device_require_hwid" doc:"Не выдавать подписку приложениям без ID устройства (иначе они вместе занимают одно место)"`
	// DeviceUnbind is how subscribers may unbind devices themselves (the admin is not held by it).
	DeviceUnbind domain.UnbindRules `json:"device_unbind" doc:"Сколько устройств подписчик может отвязать сам и через сколько отвязанное может вернуться"`
	// LinkReissue is how often subscribers may replace their own link (the admin is not held by it).
	LinkReissue     domain.ReissueRules `json:"link_reissue" doc:"Как часто подписчик может сменить свою ссылку подписки сам (бот и Mini App)"`
	DefaultLang     string              `json:"default_lang" enum:"auto,ru,en" doc:"Язык админки и страницы подписки, пока человек не выбрал свой; auto — по языку браузера. На нём же названия по умолчанию: группа автовыбора и меню ненастроенного бота"`
	DefaultNodeMode string              `json:"default_node_mode" enum:"auto,manual,expert" doc:"Режим нод по умолчанию при добавлении новой ноды: auto, manual или expert"`
	ModeWizardDone  bool                `json:"node_mode_wizard_done" doc:"Пройден ли выбор режима после установки"`
	Certificate     acme.Status         `json:"certificate"`
	// The certificate authority of the panel and its nodes.
	ACMECA      string `json:"acme_ca" enum:"letsencrypt,zerossl,google" doc:"Центр сертификации панели и нод: letsencrypt, zerossl (нужен e-mail) или google (нужен ключ EAB). IP-адреса всегда получают сертификат Let's Encrypt"`
	ACMEEmail   string `json:"acme_email" doc:"E-mail для центра сертификации; ZeroSSL привязывает к нему аккаунт"`
	ACMEEABKID  string `json:"acme_eab_kid" doc:"Google Trust Services: keyId ключа EAB"`
	ACMEEABHMAC bool   `json:"acme_eab_hmac_set" doc:"Google Trust Services: ключ HMAC сохранён (сам ключ не показывается)"`

	// Happ: see serve.Happ.
	HappRouting      string `json:"happ_routing" doc:"Профиль маршрутизации Happ: ссылка happ://routing/onadd/… (добавить и включить), happ://routing/add/… или happ://routing/off; auto — панель собирает его сама из маршрутизации Clash-профиля (Настройки → Маршрутизация); уходит только в Happ заголовком routing"`
	HappProviderID   string `json:"happ_provider_id" doc:"Provider ID с happ-proxy.com; без него Happ не принимает hide-settings"`
	HappHideSettings bool   `json:"happ_hide_settings" doc:"Скрыть в Happ настройки серверов подписки (нужен Provider ID)"`
	HappCrypt        string `json:"happ_crypt" enum:"off,api,local" doc:"Шифрованная ссылка для кнопки Happ: off — обычная happ://add/, api — через сервис Happ (адрес подписки уходит на crypto.happ.su), local — панель шифрует сама"`
}

type settingsOutput struct{ Body SettingsView }

// The size limits of the body are the huma tags.
type patchSettingsInput struct {
	Body patchSettingsBody
}

// patchSettingsBody is the body of PATCH /settings; an alias of the struct, so the API's
// schema keeps its name (PatchSettingsInputBody). settingFields says how each is written.
type patchSettingsBody = struct {
	Brand        *string `json:"brand,omitempty" maxLength:"40"`
	PanelAppName *string `json:"panel_app_name,omitempty" maxLength:"30" doc:"Пусто — по бренду"`
	SupportURL   *string `json:"support_url,omitempty" maxLength:"200" doc:"https://… или tg://…"`
	SubTitle     *string `json:"sub_title,omitempty" maxLength:"200" doc:"Переменные — см. SettingsView.sub_title"`
	Announce     *string `json:"sub_announce,omitempty" maxLength:"1000" doc:"До 10 строк: страница подписки и Mini App показывают их с переносами, приложения получают одну строку до 200 символов"`
	AnnounceURL  *string `json:"sub_announce_url,omitempty" maxLength:"200" doc:"https://… или tg://…"`
	AppBranding  *bool   `json:"app_branding,omitempty"`

	PaymentAccess *domain.PaymentAccess `json:"sub_payment_access,omitempty"`

	InactiveServer  *bool                `json:"sub_inactive_server,omitempty"`
	InactiveText    *string              `json:"sub_inactive_text,omitempty" maxLength:"120"`
	XrayJSON        *bool                `json:"sub_xray_json,omitempty"`
	SubLogDays      *int                 `json:"sub_log_days,omitempty" minimum:"0" maximum:"90"`
	SiteTemplate    *string              `json:"site_template,omitempty" enum:",maintenance,cats,custom"`
	BrandAccent     *string              `json:"brand_accent,omitempty" maxLength:"7" doc:"#RRGGBB или пусто"`
	BrandLogoURL    *string              `json:"brand_logo_url,omitempty" maxLength:"500" doc:"https://… или пусто"`
	HappRouting     *string              `json:"happ_routing,omitempty" maxLength:"65536" doc:"happ://routing/…, auto — собрать из маршрутизации; пусто — не отдавать"`
	HappProvider    *string              `json:"happ_provider_id,omitempty" maxLength:"64"`
	HappHide        *bool                `json:"happ_hide_settings,omitempty"`
	HappCrypt       *string              `json:"happ_crypt,omitempty" enum:"off,api,local"`
	PublicHost      *string              `json:"public_host,omitempty" maxLength:"253"`
	Domain          *string              `json:"domain,omitempty" maxLength:"253"`
	SubExternal     *bool                `json:"sub_external,omitempty"`
	SubDomain       *string              `json:"sub_domain,omitempty" maxLength:"253" doc:"Домен для ссылок подписки, отдельный от домена панели; пусто — убрать. Старые ссылки продолжают работать"`
	ForceDomain     *bool                `json:"force_domain,omitempty" doc:"Сохранить новый домен или адрес, не дожидаясь сертификата на него (обычно панель сначала получает сертификат, а старое имя работает дальше)"`
	QuietHourUTC    *int                 `json:"quiet_hour_utc,omitempty" minimum:"0" maximum:"23"`
	SubGroupMain    *string              `json:"sub_group_main,omitempty" maxLength:"200"`
	SubGroupAuto    *string              `json:"sub_group_auto,omitempty" maxLength:"200"`
	SubRouting      *string              `json:"sub_routing,omitempty" enum:"ru_direct,all,blocked"`
	SubRoutes       *routing.Routes      `json:"sub_routes,omitempty"`
	SubRules        *string              `json:"sub_rules,omitempty" maxLength:"65536" doc:"Свои правила Clash, до 500 строк; ошибка указывает номер строки"`
	Fingerprint     *string              `json:"client_fingerprint,omitempty" pattern:"^[a-z0-9_]{1,32}$" doc:"Из списка или своё: латиница в нижнем регистре, цифры и _, до 32 символов"`
	TLSFragment     *string              `json:"tls_fragment,omitempty" enum:"off,record,tcp"`
	AutoPort        *bool                `json:"auto_port,omitempty"`
	AutoAddress     *bool                `json:"auto_public_host,omitempty"`
	AutoNodeAddress *bool                `json:"auto_node_address,omitempty"`
	AutoSNI         *bool                `json:"auto_sni,omitempty"`
	DeviceReports   *bool                `json:"device_reports,omitempty"`
	AnyPort         *bool                `json:"any_port,omitempty"`
	SupportAccess   *bool                `json:"support_access,omitempty"`
	WideScan        *bool                `json:"wide_sni_scan,omitempty"`
	DeviceBinding   *bool                `json:"device_binding,omitempty"`
	RequireHWID     *bool                `json:"device_require_hwid,omitempty"`
	DeviceUnbind    *domain.UnbindRules  `json:"device_unbind,omitempty"`
	LinkReissue     *domain.ReissueRules `json:"link_reissue,omitempty"`
	DefaultLang     *string              `json:"default_lang,omitempty" enum:"auto,ru,en"`
	DefaultNodeMode *string              `json:"default_node_mode,omitempty" enum:"auto,manual,expert"`
	ModeWizardDone  *bool                `json:"node_mode_wizard_done,omitempty"`
	SubPort         *int                 `json:"sub_port,omitempty" minimum:"0" maximum:"65535" doc:"Отдельный порт подписок на сервере панели; 0 — убрать. Ссылки переезжают на него, старые продолжают работать"`
	ACMECA          *string              `json:"acme_ca,omitempty" enum:"letsencrypt,zerossl,google" doc:"Смена центра выпускает сертификаты панели и нод заново"`
	ACMEEmail       *string              `json:"acme_email,omitempty" maxLength:"254"`
	ACMEEABKID      *string              `json:"acme_eab_kid,omitempty" maxLength:"256"`
	ACMEEABHMAC     *string              `json:"acme_eab_hmac,omitempty" maxLength:"512" doc:"Ключ HMAC (base64url); пусто — убрать. Обратно не показывается"`
}

type resetPathOutput struct {
	Body struct {
		AdminURL string `json:"admin_url"`
	}
}

func (h *handlers) registerSettings() {
	huma.Register(h.api, huma.Operation{OperationID: "get-settings", Method: http.MethodGet, Path: "/api/v1/settings", Summary: "Настройки", Tags: []string{"settings"}}, h.getSettings)
	huma.Register(h.api, huma.Operation{OperationID: "update-settings", Method: http.MethodPatch, Path: "/api/v1/settings", Summary: "Изменить настройки", Tags: []string{"settings"}}, h.updateSettings)
	huma.Register(h.api, huma.Operation{OperationID: "reset-admin-path", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodPost, Path: "/api/v1/settings/reset-admin-path", Summary: "Выдать новую секретную ссылку на панель", Tags: []string{"settings"}}, h.resetAdminPath)
	huma.Register(h.api, huma.Operation{OperationID: "renew-certificate", Method: http.MethodPost, Path: "/api/v1/settings/certificate/renew",
		Summary: "Получить сертификат панели сейчас: ждёт до 90 с и отвечает тем, что вышло (ordering — заказ ещё идёт)", Tags: []string{"settings"}}, h.renewCertificate)
	huma.Register(h.api, huma.Operation{OperationID: "remove-former-domain", Metadata: sessionOnly, Extensions: sessionOnlyExt, Method: http.MethodDelete,
		Path: "/api/v1/settings/former-domains/{name}", Summary: "Перестать отвечать по прежнему домену: старые ссылки с ним перестанут работать", Tags: []string{"settings"}}, h.removeFormerDomain)
}

type formerDomainInput struct {
	Name string `path:"name" maxLength:"253"`
}

func (h *handlers) removeFormerDomain(ctx context.Context, in *formerDomainInput) (*settingsOutput, error) {
	list, err := h.d.Settings.Formers(ctx)
	if err != nil {
		return nil, err
	}
	next := settings.WithoutFormer(list, in.Name)
	if len(next) == len(list) {
		return nil, huma.Error404NotFound("not_found")
	}
	if err := settings.Set(ctx, h.d.Settings, settings.KeyFormerDomains, next); err != nil {
		return nil, err
	}
	name := settings.FormerName(in.Name)
	if h.d.FormerRemoved != nil {
		h.d.FormerRemoved(ctx, name)
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "settings.former_domain_remove", "", name, nil)
	v, err := h.readSettings(ctx)
	if err != nil {
		return nil, err
	}
	return &settingsOutput{Body: v}, nil
}

type certificateOutput struct{ Body acme.Status }

func (h *handlers) renewCertificate(ctx context.Context, _ *struct{}) (*certificateOutput, error) {
	if h.d.RenewCertNow == nil {
		return nil, huma.Error409Conflict("acme_disabled")
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "settings.renew_certificate", "", "", nil)
	st, _ := h.d.RenewCertNow(ctx, renewWait)
	return &certificateOutput{Body: st}, nil
}

func (h *handlers) readSettings(ctx context.Context) (SettingsView, error) {
	var v SettingsView
	for _, read := range []func(context.Context, *SettingsView) error{
		h.readTexts, h.readLangAndPorts, h.readSwitches, h.readSubPages, h.readAddresses, h.readCertificates,
	} {
		if err := read(ctx, &v); err != nil {
			return v, err
		}
	}
	return v, nil
}

// readTexts reads the settings kept as text, the subscriptions' routing among them, each
// with the value the page shows when it is not set.
func (h *handlers) readTexts(ctx context.Context, v *SettingsView) error {
	var err error
	get := func(key string, dst *string) {
		if err == nil {
			*dst, _, err = settings.Get[string](ctx, h.d.Settings, key)
		}
	}
	get(settings.KeyBrand, &v.Brand)
	get(settings.KeyPanelAppName, &v.PanelAppName)
	get(settings.KeySupportURL, &v.SupportURL)
	get(settings.KeySubTitle, &v.SubTitle)
	get(settings.KeyAnnounce, &v.Announce)
	get(settings.KeyAnnounceURL, &v.AnnounceURL)
	get(settings.KeyBrandAccent, &v.BrandAccent)
	get(settings.KeyBrandLogo, &v.BrandLogoURL)
	get(settings.KeyHappRouting, &v.HappRouting)
	get(settings.KeyHappProvider, &v.HappProviderID)
	get(settings.KeyHappCrypt, &v.HappCrypt)
	get(settings.KeyPublicHost, &v.PublicHost)
	get(settings.KeyDomain, &v.Domain)
	get(settings.KeySubDomain, &v.SubDomain)
	if err == nil {
		v.SubExternal, _, err = settings.Get[bool](ctx, h.d.Settings, settings.KeySubExternal)
	}
	get(settings.KeyGroupMain, &v.SubGroupMain)
	get(settings.KeyGroupAuto, &v.SubGroupAuto)
	get(settings.KeyRouting, &v.SubRouting)
	get(settings.KeyRules, &v.SubRules)
	v.SubRouting = string(routing.ParseMode(v.SubRouting))
	if err == nil {
		v.SubRoutes, _, err = settings.Get[routing.Routes](ctx, h.d.Settings, settings.KeyRoutes)
	}
	get(settings.KeyFingerprint, &v.Fingerprint)
	if !proto.ValidFingerprint(v.Fingerprint) {
		v.Fingerprint = proto.DefaultFingerprint
	}
	get(settings.KeyTLSFragment, &v.TLSFragment)
	v.TLSFragment = cmp.Or(domain.TLSFragment(v.TLSFragment), "off")
	return err
}

// readLangAndPorts reads the panel's language with the names of the groups it gives, the
// nodes' default mode, and the ports.
func (h *handlers) readLangAndPorts(ctx context.Context, v *SettingsView) error {
	var err error
	if v.DefaultLang, err = h.d.Settings.Lang(ctx); err != nil {
		return err
	}
	g := submodel.GroupNames{Main: v.SubGroupMain, Auto: v.SubGroupAuto}.WithDefaults(v.DefaultLang)
	v.SubGroupMain, v.SubGroupAuto = g.Main, g.Auto
	v.RuleTargets = routing.RuleTargets(g)
	if v.DefaultLang == "" {
		v.DefaultLang = "auto"
	}
	if v.DefaultNodeMode, err = domain.DefaultNodeMode(ctx, h.d.Store.Q); err != nil {
		return err
	}
	if v.ModeWizardDone, _, err = settings.Get[bool](ctx, h.d.Settings, settings.KeyModeWizardDone); err != nil {
		return err
	}
	if v.PanelPort, _, err = settings.Get[int](ctx, h.d.Settings, settings.KeyPanelPort); err != nil {
		return err
	}
	if v.SubPort, _, err = settings.Get[int](ctx, h.d.Settings, settings.KeySubPort); err != nil {
		return err
	}
	if v.SubPort > 0 && h.d.SubPortError != nil {
		v.SubPortError = h.d.SubPortError()
	}
	v.QuietHourUTC, _, err = settings.Get[int](ctx, h.d.Settings, settings.KeyQuietHour)
	return err
}

// readSwitches reads the automatic fixes and the devices' rules, with the panel's last look
// at its address.
func (h *handlers) readSwitches(ctx context.Context, v *SettingsView) error {
	if h.d.AddressCheck != nil {
		st := h.d.AddressCheck()
		v.AddressCheck = &st
	}
	for _, sw := range []struct {
		dst *bool
		sw  settings.Switch
	}{
		{&v.AutoAddress, settings.AutoAddress}, {&v.AutoNodeAddress, settings.AutoNodeAddress}, {&v.AutoPort, settings.AutoPort},
		{&v.AutoSNI, settings.AutoSNI}, {&v.DeviceReports, settings.DeviceReports}, {&v.AnyPort, settings.AnyPort},
		{&v.SupportAccess, settings.SupportAccess}, {&v.WideScan, settings.WideScan}, {&v.DeviceBinding, settings.DeviceBinding},
		{&v.RequireHWID, settings.RequireHWID},
	} {
		on, err := h.d.Settings.On(ctx, sw.sw)
		if err != nil {
			return err
		}
		*sw.dst = on
	}
	var err error
	if v.DeviceUnbind, err = domain.LoadUnbindRules(ctx, h.d.Settings); err != nil {
		return err
	}
	if v.LinkReissue, err = domain.LoadReissueRules(ctx, h.d.Settings); err != nil {
		return err
	}
	v.PaymentAccess, err = domain.LoadPaymentAccess(ctx, h.d.Settings)
	return err
}

// readSubPages reads what the subscriptions give the apps and the pages show: the entry of an
// inactive subscription, the first page for strangers, the branding.
func (h *handlers) readSubPages(ctx context.Context, v *SettingsView) error {
	var err error
	if v.InactiveServer, err = h.d.Settings.On(ctx, settings.InactiveServer); err != nil {
		return err
	}
	if v.XrayJSON, err = h.d.Settings.On(ctx, settings.XrayJSON); err != nil {
		return err
	}
	if v.InactiveText, _, err = settings.Get[string](ctx, h.d.Settings, settings.KeyInactiveText); err != nil {
		return err
	}
	v.SubLogDays = subsrc.LogDays(ctx, h.d.Settings)
	if v.SiteTemplate, _, err = settings.Get[string](ctx, h.d.Settings, settings.KeySiteTemplate); err != nil {
		return err
	}
	v.SitePage = frontpage.Page(frontpage.Custom) != nil
	if h.d.DataDir != "" {
		v.SiteOwn = server.HasOwnSite(filepath.Join(h.d.DataDir, "www"))
	}
	if v.AppBranding, err = h.d.Settings.On(ctx, settings.AppBranding); err != nil {
		return err
	}
	if v.HappHideSettings, err = h.d.Settings.On(ctx, settings.HappHide); err != nil {
		return err
	}
	v.HappCrypt = cmp.Or(v.HappCrypt, "off")
	if v.Brand == "" {
		v.Brand = "VPN"
	}
	return nil
}

// readAddresses reads the panel's and the subscriptions' addresses. They carry the secret path
// segments: not for a key that may only read.
func (h *handlers) readAddresses(ctx context.Context, v *SettingsView) error {
	paths, err := h.d.Settings.Paths(ctx)
	if err != nil {
		return err
	}
	if hidesSecrets(ctx) {
		return nil
	}
	ep, err := h.d.Settings.Endpoint(ctx)
	if err != nil {
		return err
	}
	sub, err := h.d.Settings.SubEndpoint(ctx)
	if err != nil {
		return err
	}
	if u := ep.URL(); u != "" {
		v.AdminURL = u + "/" + paths.Admin + "/"
		v.SubInstallCommand = release.SubCommand(h.d.Version, u, paths.Sub)
	}
	if u := sub.URL(); u != "" {
		v.SubBaseURL = u + "/" + paths.Sub + "/"
	}
	return nil
}

// readCertificates reads the certificates of the panel, its former names and the subscription
// domain, and the certificate authority's account.
func (h *handlers) readCertificates(ctx context.Context, v *SettingsView) error {
	v.Certificate = acme.Status{Kind: "self-signed", WantCA: acme.CALetsEncrypt}
	if h.d.Cert != nil {
		v.Certificate = h.d.Cert()
	}
	if err := h.readFormers(ctx, v); err != nil {
		return err
	}
	if h.d.SubCerts != nil && !v.SubExternal {
		st := h.d.SubCerts.Status()
		v.SubCertificate = &st
	}
	var err error
	if v.ACMECA, err = acme.ChosenCA(ctx, h.d.Settings); err != nil {
		return err
	}
	if v.ACMEEmail, err = h.d.Settings.String(ctx, settings.KeyACMEEmail); err != nil {
		return err
	}
	if v.ACMEEABKID, err = h.d.Settings.String(ctx, settings.KeyACMEEABKID); err != nil {
		return err
	}
	hmac, err := h.d.Settings.String(ctx, settings.KeyACMEEABHMAC)
	if err != nil {
		return err
	}
	v.ACMEEABHMAC = hmac != ""
	return nil
}

// readFormers reads the panel's former names: with their certificates where the panel keeps
// them, else as saved.
func (h *handlers) readFormers(ctx context.Context, v *SettingsView) error {
	v.FormerDomains = []acme.FormerStatus{}
	if h.d.Formers != nil {
		v.FormerDomains = append(v.FormerDomains, h.d.Formers()...)
		return nil
	}
	list, err := h.d.Settings.Formers(ctx)
	if err != nil {
		return err
	}
	for _, f := range list {
		v.FormerDomains = append(v.FormerDomains, acme.FormerStatus{Name: f.Name, Sub: f.Sub, Since: time.Unix(f.Since, 0), Kind: "none"})
	}
	return nil
}

func (h *handlers) getSettings(ctx context.Context, _ *struct{}) (*settingsOutput, error) {
	v, err := h.readSettings(ctx)
	if err != nil {
		return nil, err
	}
	return &settingsOutput{Body: v}, nil
}

func (h *handlers) updateSettings(ctx context.Context, in *patchSettingsInput) (*settingsOutput, error) {
	b := &in.Body
	if err := mayPatchSettings(ctx, b); err != nil {
		return nil, err
	}
	details, err := h.checkSettings(ctx, b)
	if err != nil {
		return nil, err
	}
	// The address before the change: the names it leaves behind keep working (former names).
	address := b.SubPort != nil || b.SubExternal != nil || b.SubDomain != nil || b.PublicHost != nil || b.Domain != nil
	prev, err := h.d.Settings.Address(ctx)
	if err != nil {
		return nil, err
	}
	// A new name gets its certificate before a link points at it, the old one serves
	// meanwhile; the admin may save without waiting.
	if address && len(details) == 0 && (b.ForceDomain == nil || !*b.ForceDomain) {
		details = append(details, h.stageNewNames(ctx, prev, b)...)
	}
	if len(details) > 0 {
		return nil, fieldErrs(details...)
	}
	if err := h.saveSettings(ctx, b, address, prev); err != nil {
		return nil, err
	}
	h.followSettings(ctx, b, address)
	h.audit(ctx, sessionOf(ctx).AdminID, "settings.update", "", "", settingsAudit(b, prev))
	v, err := h.readSettings(ctx)
	if err != nil {
		return nil, err
	}
	return &settingsOutput{Body: v}, nil
}

// mayPatchSettings refuses what the caller may not set: the admin's own page before there
// is one, and the fields only a session changes to a key.
func mayPatchSettings(ctx context.Context, b *patchSettingsBody) error {
	// The admin's own page can be chosen once there is one.
	if t := b.SiteTemplate; t != nil && *t == frontpage.Custom && frontpage.Page(frontpage.Custom) == nil {
		return fieldErr("body.site_template", "bad_front_page")
	}
	for _, f := range settingFields {
		if f.session && f.given(b) {
			if err := requireSession(ctx, f.name); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkSettings checks the body's values: their form, what they mean for the subscriptions,
// then, if all that passed, the names in public DNS. The details are the fields refused.
func (h *handlers) checkSettings(ctx context.Context, b *patchSettingsBody) ([]error, error) {
	details, err := h.checkSettingsForm(ctx, b)
	if err != nil {
		return nil, err
	}
	texts, err := h.checkSettingsTexts(ctx, b)
	if err != nil {
		return nil, err
	}
	details = append(details, texts...)
	sub, err := h.checkSettingsSub(ctx, b)
	if err != nil {
		return nil, err
	}
	return h.checkSettingsNames(ctx, b, append(details, sub...))
}

// checkSettingsForm checks the access to payments, the addresses and the devices' rules.
func (h *handlers) checkSettingsForm(ctx context.Context, b *patchSettingsBody) ([]error, error) {
	var details []error
	if b.PaymentAccess != nil {
		cfg := b.PaymentAccess
		if err := cfg.Validate(); err != nil {
			details = append(details, fieldDetail("body.sub_payment_access", err.Error(), nil))
		} else if cfg.InboundID != 0 {
			in, err := h.d.Store.Q.GetInbound(ctx, cfg.InboundID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			if !cfg.Matches(in) {
				details = append(details, fieldDetail("body.sub_payment_access.inbound_id", "payment_access_inbound", nil))
			}
		}
	}
	if b.PublicHost != nil && !hostname.Valid(*b.PublicHost) {
		details = append(details, fieldDetail("body.public_host", "public_host_invalid", nil))
	}
	if b.DeviceUnbind != nil {
		var fe *domain.FieldError
		if err := b.DeviceUnbind.Validate(); errors.As(err, &fe) {
			details = append(details, fieldDetail("body.device_unbind."+fe.Field, fe.Code, nil))
		}
	}
	if b.LinkReissue != nil {
		var fe *domain.FieldError
		if err := b.LinkReissue.Validate(); errors.As(err, &fe) {
			details = append(details, fieldDetail("body.link_reissue."+fe.Field, fe.Code, nil))
		}
	}
	if b.Domain != nil && *b.Domain != "" && !hostname.Valid(*b.Domain) {
		details = append(details, fieldDetail("body.domain", "domain_invalid", nil))
	}
	// The subscription domain is a name of its own: a CA certifies it apart from the panel's.
	if b.SubDomain != nil {
		if d := strings.TrimSpace(*b.SubDomain); d != "" && (!hostname.Name(d) || hostname.Reserved(d)) {
			details = append(details, fieldDetail("body.sub_domain", "sub_domain_invalid", nil))
		}
	}
	return details, nil
}

// checkSettingsTexts checks the links, the texts and the colors the apps and the pages show,
// and Happ's own settings.
func (h *handlers) checkSettingsTexts(ctx context.Context, b *patchSettingsBody) ([]error, error) {
	var details []error
	if b.SupportURL != nil && strings.TrimSpace(*b.SupportURL) != "" && !textutil.ValidLink(strings.TrimSpace(*b.SupportURL), serve.AppLinks) {
		details = append(details, fieldDetail("body.support_url", "support_url_invalid", nil))
	}
	if b.AnnounceURL != nil && *b.AnnounceURL != "" && !textutil.ValidLink(strings.TrimSpace(*b.AnnounceURL), serve.AppLinks) {
		details = append(details, fieldDetail("body.sub_announce_url", "support_url_invalid", nil))
	}
	// A {word} that is no variable stays as text: an old announcement may hold one.
	if b.SubTitle != nil && strings.ContainsAny(*b.SubTitle, "\r\n") {
		details = append(details, fieldDetail("body.sub_title", "one_line", nil))
	}
	// The announcement keeps its lines on the page and in the Mini App, a few of them.
	if b.Announce != nil && strings.Count(*b.Announce, "\n") >= serve.AnnounceLines {
		details = append(details, fieldDetail("body.sub_announce", "announce_lines", nil))
	}
	if b.BrandAccent != nil && *b.BrandAccent != "" && !serve.ValidAccent(strings.TrimSpace(*b.BrandAccent)) {
		details = append(details, fieldDetail("body.brand_accent", "color_invalid", nil))
	}
	if b.BrandLogoURL != nil && *b.BrandLogoURL != "" && !textutil.ValidLink(strings.TrimSpace(*b.BrandLogoURL), serve.LogoLinks) {
		details = append(details, fieldDetail("body.brand_logo_url", "url_invalid", nil))
	}
	if b.HappRouting != nil && strings.TrimSpace(*b.HappRouting) != "" && !xray.ValidHappRouting(strings.TrimSpace(*b.HappRouting)) {
		details = append(details, fieldDetail("body.happ_routing", "happ_routing", nil))
	}
	if b.HappProvider != nil && strings.TrimSpace(*b.HappProvider) != "" && !serve.ValidHappProviderID(strings.TrimSpace(*b.HappProvider)) {
		details = append(details, fieldDetail("body.happ_provider_id", "happ_provider_id", nil))
	}
	if b.HappHide == nil || !*b.HappHide {
		return details, nil
	}
	provider, _, err := settings.Get[string](ctx, h.d.Settings, settings.KeyHappProvider)
	if err != nil {
		return nil, err
	}
	if b.HappProvider != nil {
		provider = strings.TrimSpace(*b.HappProvider)
	}
	if provider == "" {
		details = append(details, fieldDetail("body.happ_hide_settings", "happ_needs_provider", nil))
	}
	return details, nil
}

// checkSettingsSub checks what the subscriptions are made of: the groups, the rules and the
// routes, the subscriptions' port, and the certificate authority.
func (h *handlers) checkSettingsSub(ctx context.Context, b *patchSettingsBody) ([]error, error) {
	// What the rules' and the routes' targets of a node or an inbound are checked by, read once.
	var have func(routing.Target) bool
	if b.SubRules != nil || b.SubRoutes != nil {
		var err error
		if have, err = h.targetsHave(ctx); err != nil {
			return nil, err
		}
	}
	details, err := h.checkGroupsAndRules(ctx, b, have)
	if err != nil {
		return nil, err
	}
	if b.SubPort != nil {
		if d, err := h.checkSubPort(ctx, *b.SubPort); err != nil {
			return nil, err
		} else if d != nil {
			details = append(details, d)
		}
	}
	if b.SubRoutes != nil {
		if err := b.SubRoutes.Check(have); err != nil {
			details = append(details, fieldDetail("body.sub_routes", err.Error(), nil))
		}
	}
	if b.ACMECA != nil || b.ACMEEmail != nil || b.ACMEEABKID != nil || b.ACMEEABHMAC != nil {
		ds, err := h.checkCA(ctx, b.ACMECA, b.ACMEEmail, b.ACMEEABKID, b.ACMEEABHMAC)
		if err != nil {
			return nil, err
		}
		details = append(details, ds...)
	}
	return details, nil
}

// checkGroupsAndRules checks new group names, the rules of the templates that name them, and
// the rules against the groups they will meet.
func (h *handlers) checkGroupsAndRules(ctx context.Context, b *patchSettingsBody, have func(routing.Target) bool) ([]error, error) {
	if b.SubGroupMain == nil && b.SubGroupAuto == nil && b.SubRules == nil {
		return nil, nil
	}
	cur, err := subsrc.LoadGroups(ctx, h.d.Settings)
	if err != nil {
		return nil, err
	}
	next := cur
	if b.SubGroupMain != nil {
		next.Main = strings.TrimSpace(*b.SubGroupMain)
	}
	if b.SubGroupAuto != nil {
		next.Auto = strings.TrimSpace(*b.SubGroupAuto)
	}
	var details []error
	if b.SubGroupMain != nil || b.SubGroupAuto != nil {
		details = append(details, h.checkGroups(ctx, next)...)
		d, err := h.groupInTemplateRules(ctx, cur, next, b.SubGroupMain != nil)
		if err != nil {
			return nil, err
		}
		if d != nil {
			details = append(details, d)
		}
	}
	d, err := h.checkRules(ctx, b, next, have)
	if err != nil {
		return nil, err
	}
	if d != nil {
		details = append(details, d)
	}
	return details, nil
}

// checkSettingsNames checks that the domains lead to this server, once the cheap checks
// passed (no details yet): it asks public DNS.
func (h *handlers) checkSettingsNames(ctx context.Context, b *patchSettingsBody, details []error) ([]error, error) {
	// The domain must lead to this server: checked when it or the server's address changes.
	if (b.Domain != nil || b.PublicHost != nil) && len(details) == 0 {
		d, err := h.checkDomainHere(ctx, b)
		if err != nil {
			return nil, err
		}
		if d != nil {
			details = append(details, d)
		}
	}
	if (b.SubDomain != nil || b.SubExternal != nil || b.PublicHost != nil || b.Domain != nil) && len(details) == 0 {
		ds, err := h.checkSubDomain(ctx, b)
		if err != nil {
			return nil, err
		}
		for _, d := range ds {
			details = append(details, d)
		}
	}
	return details, nil
}

// checkDomainHere checks the panel's domain, new or on a new address of the server, leads to
// the server.
func (h *handlers) checkDomainHere(ctx context.Context, b *patchSettingsBody) (*huma.ErrorDetail, error) {
	cur, err := h.d.Settings.String(ctx, settings.KeyDomain)
	if err != nil {
		return nil, err
	}
	dom := cur
	if b.Domain != nil {
		dom = strings.TrimSpace(*b.Domain)
	}
	if dom == "" || (dom == cur && b.PublicHost == nil) {
		return nil, nil
	}
	host := ""
	if b.PublicHost != nil {
		host = strings.TrimSpace(*b.PublicHost)
	} else if host, err = h.d.Settings.String(ctx, settings.KeyPublicHost); err != nil {
		return nil, err
	}
	return h.domainHere(ctx, "body.domain", dom, dnscheck.Own(host)), nil
}

// saveSettings writes the body's settings. The port opens first: one that cannot be had
// changes nothing. If the settings then fail to save, the port is put back, so the server
// does not listen on one nobody saved.
func (h *handlers) saveSettings(ctx context.Context, b *patchSettingsBody, address bool, prev settings.Address) error {
	var oldPort int
	if b.SubPort != nil {
		if h.d.SubPort == nil {
			return huma.Error503ServiceUnavailable("sub_port_unavailable")
		}
		var err error
		if oldPort, _, err = settings.Get[int](ctx, h.d.Settings, settings.KeySubPort); err != nil {
			return err
		}
		if err := h.d.SubPort(*b.SubPort); err != nil {
			return fieldErrValue("body.sub_port", "sub_port_busy", *b.SubPort)
		}
	}
	err := h.writeSettings(ctx, b, address, prev)
	if err != nil && b.SubPort != nil {
		if rerr := h.d.SubPort(oldPort); rerr != nil {
			h.d.Log.Warn("sub port not put back", "port", oldPort, "err", rerr)
		}
	}
	return err
}

// writeSettings writes every setting of the body in one transaction: a failure in the middle
// leaves the settings as they were, not half changed. The values are written as given, read
// from nothing: READ COMMITTED. A new address keeps the one before as a former name.
func (h *handlers) writeSettings(ctx context.Context, b *patchSettingsBody, address bool, prev settings.Address) error {
	return h.d.Store.TxRC(ctx, func(q *db.Queries) error {
		set := settings.New(q)
		for _, f := range settingFields {
			if f.given(b) {
				if err := f.write(ctx, set, b); err != nil {
					return err
				}
			}
		}
		if address {
			return settings.UpdateFormers(ctx, set, prev, h.d.Now())
		}
		return nil
	})
}

// followSettings makes what hangs on the settings just saved follow them now.
func (h *handlers) followSettings(ctx context.Context, b *patchSettingsBody, address bool) {
	followCtx, cancelFollow := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelFollow()
	// What hangs on the address follows it now: the names left behind keep their
	// certificates before the panel's own move on.
	if address && h.d.AddressChanged != nil {
		h.d.AddressChanged(followCtx)
	}
	// The domain is served at once: its requests, its certificate, ordered now.
	if (b.SubDomain != nil || b.SubExternal != nil) && h.d.SubDomain != nil {
		h.reloadSubDomain(followCtx)
	}
	// The panel's own node keeps the subscription port open to its users (nodesync.ownPorts).
	if b.SubPort != nil || b.PaymentAccess != nil {
		h.d.Changes.SlotsChanged()
	}
	// The certificate is for the domain, or the address without one: a new name gets its
	// certificate now, not at the next six-hourly check.
	caChanged := b.ACMECA != nil || b.ACMEEmail != nil || b.ACMEEABKID != nil || b.ACMEEABHMAC != nil
	if (b.Domain != nil || b.PublicHost != nil || caChanged) && h.d.RenewCert != nil {
		h.d.RenewCert()
	}
	// Another CA reissues the nodes' certificates too; a new e-mail or key may let a failed
	// order through.
	if caChanged && h.d.WakeNodeCerts != nil {
		h.d.WakeNodeCerts()
	}
	// Support access turned off ends the live grant now, its terminals too, not at the next sweep.
	if b.SupportAccess != nil && !*b.SupportAccess && h.d.Support != nil {
		if err := h.d.Support.Sweep(ctx); err != nil {
			h.d.Log.Warn("support sweep after the switch", "err", err)
		}
	}
}

// reloadSubDomain serves the subscription domain as saved: none while an external mikan-sub
// serves it.
func (h *handlers) reloadSubDomain(ctx context.Context) {
	dom, err := h.d.Settings.String(ctx, settings.KeySubDomain)
	if err != nil {
		h.d.Log.Warn("subscription domain not reloaded", "err", err)
		return
	}
	external, _, err := settings.Get[bool](ctx, h.d.Settings, settings.KeySubExternal)
	if err != nil {
		h.d.Log.Warn("subscription mode not reloaded", "err", err)
		return
	}
	if external {
		dom = ""
	}
	h.d.SubDomain(dom)
}

// settingsAudit is what the audit log keeps of a change of the settings; the HMAC key never
// goes there, only the CA.
func settingsAudit(b *patchSettingsBody, prev settings.Address) map[string]any {
	details := map[string]any{}
	if b.SubPort != nil {
		details["sub_port"] = *b.SubPort
	}
	if b.SubDomain != nil {
		details["sub_domain"] = strings.TrimSpace(*b.SubDomain)
	}
	if b.Domain != nil && !strings.EqualFold(prev.Domain, strings.TrimSpace(*b.Domain)) {
		details["domain"] = map[string]string{"from": prev.Domain, "to": strings.TrimSpace(*b.Domain)}
	}
	if b.PublicHost != nil && !strings.EqualFold(prev.PublicHost, strings.TrimSpace(*b.PublicHost)) {
		details["public_host"] = map[string]string{"from": prev.PublicHost, "to": strings.TrimSpace(*b.PublicHost)}
	}
	if b.SupportAccess != nil {
		details["support_access"] = *b.SupportAccess
	}
	if b.ACMECA != nil {
		details["acme_ca"] = *b.ACMECA
	}
	if len(details) == 0 {
		return nil
	}
	return details
}

// checkRules checks the rules against the groups next they will meet: the body's rules, their
// targets of a node or an inbound by have too (targetsHave), or the saved ones when only a
// group is renamed, which must not leave a rule pointing nowhere (group_in_rules). nil when
// they read.
func (h *handlers) checkRules(ctx context.Context, b *patchSettingsBody, next submodel.GroupNames, have func(routing.Target) bool) (*huma.ErrorDetail, error) {
	var err error
	if b.SubRules != nil {
		_, err = routing.CheckRules(*b.SubRules, next, have)
	} else {
		saved, serr := h.d.Settings.String(ctx, settings.KeyRules)
		if serr != nil {
			return nil, serr
		}
		_, err = routing.ParseRules(saved, next)
	}
	var re *routing.RuleError
	if err == nil || !errors.As(err, &re) {
		return nil, err
	}
	field := "body.sub_rules"
	if b.SubRules == nil {
		field, re.Code = "body.sub_group_main", "group_in_rules"
		if b.SubGroupMain == nil {
			field = "body.sub_group_auto"
		}
	}
	return fieldDetail(field, re.Code, re.Line), nil
}

// subPortReserved can never serve subscriptions: SSH, and 80 that Let's Encrypt needs.
var subPortReserved = map[int]bool{22: true, 80: true}

// checkSubPort says what is wrong with port as the subscription port, or nil: it has to
// differ from the panel's port and stay clear of what the panel's own node listens on
// over TCP (an inbound or the cascade relay), which shares the panel's server.
func (h *handlers) checkSubPort(ctx context.Context, port int) (*huma.ErrorDetail, error) {
	if port == 0 {
		return nil, nil
	}
	if subPortReserved[port] {
		return fieldDetail("body.sub_port", "sub_port_reserved", port), nil
	}
	nodes, err := h.d.Store.Q.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		if n.Address != "" {
			continue
		}
		ports, err := domain.NodePorts(ctx, h.d.Store.Q, n)
		if err != nil {
			return nil, err
		}
		owner, busy := ports.Busy(strconv.Itoa(port), "tcp", domain.PortHolder{Kind: domain.PortSub})
		if !busy {
			continue
		}
		var value any = port
		if owner.Kind == domain.PortInbound {
			value = owner.Name
		}
		return fieldDetail("body.sub_port", owner.SubCode(), value), nil
	}
	return nil, nil
}

// checkGroups: a profile with a group named like a proxy, a built-in policy or the
// other group does not load in any Clash app.
func (h *handlers) checkGroups(ctx context.Context, g submodel.GroupNames) []error {
	var out []error
	if err := submodel.ValidName(g.Main); err != nil {
		out = append(out, fieldDetail("body.sub_group_main", err.Error(), nil))
	}
	if err := submodel.ValidName(g.Auto); err != nil {
		out = append(out, fieldDetail("body.sub_group_auto", err.Error(), nil))
	}
	if strings.EqualFold(g.Auto, submodel.AliasGroup) {
		out = append(out, fieldDetail("body.sub_group_auto", "group_alias_taken", submodel.AliasGroup))
	}
	if strings.EqualFold(g.Main, g.Auto) {
		out = append(out, fieldDetail("body.sub_group_auto", "groups_same", nil))
	}
	if inbounds, err := h.d.Store.Q.ListInbounds(ctx); err == nil {
		for _, in := range inbounds {
			name := domain.ProxyName(in)
			if strings.EqualFold(name, g.Main) {
				out = append(out, fieldDetail("body.sub_group_main", "group_is_proxy", in.Name))
			}
			if strings.EqualFold(name, g.Auto) {
				out = append(out, fieldDetail("body.sub_group_auto", "group_is_proxy", in.Name))
			}
		}
	}
	return out
}

// checkSubName validates an inbound's name in the subscription and returns an error
// code, "" when the name is fine.
func (h *handlers) checkSubName(ctx context.Context, name string) string {
	if err := submodel.ValidName(name); err != nil {
		return err.Error()
	}
	g, err := subsrc.LoadGroups(ctx, h.d.Settings)
	if err != nil {
		return ""
	}
	if err := g.CheckName(name); err != nil {
		return err.Error()
	}
	return ""
}

func (h *handlers) resetAdminPath(ctx context.Context, _ *struct{}) (*resetPathOutput, error) {
	if err := settings.Set(ctx, h.d.Settings, settings.KeyAdminPath, secure.Token(24)); err != nil {
		return nil, err
	}
	h.audit(ctx, sessionOf(ctx).AdminID, "settings.reset_admin_path", "", "", nil)
	v, err := h.readSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := &resetPathOutput{}
	out.Body.AdminURL = v.AdminURL
	return out, nil
}

// checkCA: ZeroSSL needs an e-mail, Google an EAB key; what is given is checked for form.
// What the request leaves out is the saved value.
func (h *handlers) checkCA(ctx context.Context, ca, email, kid, hmac *string) ([]error, error) {
	cur := func(v *string, key string) (string, error) {
		if v != nil {
			return strings.TrimSpace(*v), nil
		}
		return h.d.Settings.String(ctx, key)
	}
	chosen, err := acme.ChosenCA(ctx, h.d.Settings)
	if err != nil {
		return nil, err
	}
	if ca != nil {
		chosen = *ca
	}
	e, err := cur(email, settings.KeyACMEEmail)
	if err != nil {
		return nil, err
	}
	k, err := cur(kid, settings.KeyACMEEABKID)
	if err != nil {
		return nil, err
	}
	m, err := cur(hmac, settings.KeyACMEEABHMAC)
	if err != nil {
		return nil, err
	}
	var out []error
	if e != "" && !acme.ValidEmail(e) {
		out = append(out, fieldDetail("body.acme_email", "email_invalid", nil))
	}
	if k != "" && !acme.ValidEABKID(k) {
		out = append(out, fieldDetail("body.acme_eab_kid", "eab_kid_invalid", nil))
	}
	if m != "" && !acme.ValidEABKey(m) {
		out = append(out, fieldDetail("body.acme_eab_hmac", "eab_hmac_invalid", nil))
	}
	switch chosen {
	case acme.CAZeroSSL:
		if e == "" {
			out = append(out, fieldDetail("body.acme_email", "zerossl_email_required", nil))
		}
	case acme.CAGoogle:
		if k == "" {
			out = append(out, fieldDetail("body.acme_eab_kid", "google_eab_required", nil))
		}
		if m == "" {
			out = append(out, fieldDetail("body.acme_eab_hmac", "google_eab_required", nil))
		}
	}
	return out, nil
}

// stageNewNames gets the certificates of the names a change of the address brings ready
// before it is saved: the panel's new name (its domain, or its address without one) and the
// new subscription domain. A name that cannot have one yet is a field's error, with the
// code of the CA's refusal as its value; cert_ordering when the order is still running.
func (h *handlers) stageNewNames(ctx context.Context, prev settings.Address, b *patchSettingsBody) []error {
	next := prev
	if b.Domain != nil {
		next.Domain = strings.TrimSpace(*b.Domain)
	}
	if b.PublicHost != nil {
		next.PublicHost = strings.TrimSpace(*b.PublicHost)
	}
	if b.SubExternal != nil {
		next.SubExternal = *b.SubExternal
	}
	if b.SubDomain != nil {
		next.SubDomain = strings.TrimSpace(*b.SubDomain)
	}
	var out []error
	field := "body.domain"
	if b.Domain == nil {
		field = "body.public_host"
	}
	if h.d.StageCert != nil && next.Identifier() != "" && !strings.EqualFold(prev.Identifier(), next.Identifier()) {
		if d := stagedDetail(field, h.d.StageCert(ctx, next.Identifier(), renewWait)); d != nil {
			out = append(out, d)
		}
	}
	if h.d.StageSubCert != nil && !next.SubExternal && next.SubDomain != "" && (prev.SubExternal || !strings.EqualFold(prev.SubDomain, next.SubDomain)) {
		if d := stagedDetail("body.sub_domain", h.d.StageSubCert(ctx, next.SubDomain, renewWait)); d != nil {
			out = append(out, d)
		}
	}
	return out
}

func stagedDetail(field string, s acme.Staged) *huma.ErrorDetail {
	switch {
	case s.OK:
		return nil
	case s.Ordering:
		return fieldDetail(field, "cert_ordering", nil)
	}
	return fieldDetail(field, "cert_not_ready", s.Code)
}
