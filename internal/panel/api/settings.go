package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/acme"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/selfaddr"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/sub/routing"
)

type SettingsView struct {
	Brand        string `json:"brand"`
	PanelAppName string `json:"panel_app_name" doc:"Название панели, установленной как приложение (ярлык на рабочем столе, в меню, на главном экране); пусто — бренд, без бренда — mikan"`
	SupportURL   string `json:"support_url"`
	SubTitle     string `json:"sub_title" doc:"Название подписки в приложениях (заголовок profile-title); пусто — бренд. Переменные: {brand} — бренд, {name} — имя пользователя, {date} — дата окончания (ДД.ММ.ГГГГ, МСК), {days} — дней осталось, {used} — израсходовано, {left} — осталось трафика, {total} — всего, {devices} — привязанные устройства (2/3); без срока или лимита — ∞"`
	Announce     string `json:"sub_announce" doc:"Объявление над профилем в приложениях (заголовок announce): Happ и v2RayTun показывают его под названием подписки; пусто — нет. Те же переменные, что в sub_title"`
	AnnounceURL  string `json:"sub_announce_url" doc:"Куда ведёт нажатие на объявление"`
	AppBranding  bool   `json:"app_branding" doc:"Брендинг в приложениях, читающих операторские заголовки (ClashFest, SlothClash): название, логотип, цвет, ссылки"`
	// Where the subscriptions moved (settings.KeySubMoveHost, KeySubFallbackHost).
	SubMoveHost     string `json:"sub_move_host" doc:"Новый адрес подписок: домен или публичный IP, через двоеточие порт, если не порт ссылок. Mikan, Kabosu и ClashFest получают ссылку пользователя на нём (заголовок X-Subscription-Url) и переходят на неё, когда она отдаёт подписку; пусто — нет"`
	SubFallbackHost string `json:"sub_fallback_host" doc:"Запасной адрес подписок, в той же форме: эти приложения запоминают ссылку на нём (X-Subscription-Fallback-Url) и переходят на неё, когда их адрес перестал отвечать, например его заблокировали; пусто — нет"`

	PaymentAccess domain.PaymentAccess `json:"sub_payment_access"`

	InactiveServer bool   `json:"sub_inactive_server" doc:"Подписка, которая не может подключиться (кончился срок или трафик, отключена), получает вместо серверов записи с объяснением"`
	InactiveText   string `json:"sub_inactive_text" doc:"Свой текст этих записей: каждая строка — запись, строка длиннее 40 символов продолжается в следующей, до 10 записей; пусто — свой по причине. Переменные как в названии подписки"`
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
	// AddonsDomain is the name the addons' pages are served from (settings.KeyAddonsDomain).
	AddonsDomain string `json:"addons_domain" doc:"Домен страниц аддонов: отдельный от доменов панели и подписки, чтобы код аддона не работал на адресе админки; пусто — страницы открываются на адресе панели"`
	// AddonsDomainReady: the addons' pages open on the addons' domain now (Deps.AddonsDomainReady).
	AddonsDomainReady bool `json:"addons_domain_ready" doc:"Страницы аддонов открываются с домена аддонов: браузеры доверяют его сертификату (или сертификату панели, если тот подходит и этому домену), и у панели есть свой домен. false — страницы открываются на адресе панели"`
	// AddonsCertificate is the addons' domain's own certificate; absent in development.
	AddonsCertificate *acme.Status `json:"addons_certificate,omitempty" doc:"Сертификат домена аддонов: kind off — домен не задан. Открываются ли страницы с домена — addons_domain_ready"`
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
	Announce     *string `json:"sub_announce,omitempty" maxLength:"1000" doc:"До 10 строк: страница подписки и Mini App показывают их с переносами; INCY, Mikan, Kabosu и SMProxy получают до 5 строк, другие приложения одну строку; в приложения уходит до 200 символов"`
	AnnounceURL  *string `json:"sub_announce_url,omitempty" maxLength:"200" doc:"https://… или tg://…"`
	AppBranding  *bool   `json:"app_branding,omitempty"`

	SubMoveHost     *string `json:"sub_move_host,omitempty" maxLength:"260" doc:"Домен или публичный IP, через двоеточие порт: sub.example.com, sub.example.com:8443; пусто — убрать"`
	SubFallbackHost *string `json:"sub_fallback_host,omitempty" maxLength:"260" doc:"Как sub_move_host, другой адрес; пусто — убрать"`

	PaymentAccess *domain.PaymentAccess `json:"sub_payment_access,omitempty"`

	InactiveServer  *bool                `json:"sub_inactive_server,omitempty"`
	InactiveText    *string              `json:"sub_inactive_text,omitempty" maxLength:"400"`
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
	AddonsDomain    *string              `json:"addons_domain,omitempty" maxLength:"253" doc:"Домен страниц аддонов, например addons.<домен панели>: ведёт на этот сервер, не домен панели, не её адрес (у панели без домена), не домен подписки и не прежнее имя панели; пусто — убрать, страницы откроются на адресе панели. Панель без аддонов v3 (MIKAN_ADDONS_LISTEN) новый домен не принимает (409 addons_v3_off), убрать прежний можно"`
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
	if err := h.mayGiveAddonsDomain(b); err != nil {
		return nil, err
	}
	// The address before the change: the names it leaves behind keep working (former names),
	// the names it brings are checked against it.
	prev, err := h.d.Settings.Address(ctx)
	if err != nil {
		return nil, err
	}
	details, err := h.checkSettings(ctx, prev, b)
	if err != nil {
		return nil, err
	}
	address := b.SubPort != nil || b.SubExternal != nil || b.SubDomain != nil || b.AddonsDomain != nil || b.PublicHost != nil || b.Domain != nil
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
	if b.AddonsDomain != nil && !strings.EqualFold(prev.AddonsDomain, settings.FormerName(*b.AddonsDomain)) {
		details["addons_domain"] = map[string]string{"from": prev.AddonsDomain, "to": settings.FormerName(*b.AddonsDomain)}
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
