// Texts of the landing page and the footer in both languages. Docs pages live in
// src/content/docs (Russian) and src/content/docs/en (English).
//
// Each section of the landing says one thing, and says it once: the hero the promise, the
// cards what the panel does on its own, the core block what Citrus gives, the table which
// app gets which protocol, the phones what users see. A fact that already has a section is
// not repeated in another one; see site/WRITING.md.

export const links = {
	github: 'https://github.com/Miroshka000/mikan',
	releases: 'https://github.com/Miroshka000/mikan/releases',
	issues: 'https://github.com/Miroshka000/mikan/issues',
	license: 'https://github.com/Miroshka000/mikan/blob/main/LICENSE',
	sponsor: 'https://web.tribute.tg/d/U6e',
	mihomo: 'https://github.com/MetaCubeX/mihomo',
	citrus: 'https://github.com/getmikan/Citrus',
	citrusSite: 'https://getmikan.github.io/Citrus/',
};

// Two lines, so the command fits the hero without wrapping in odd places; bash reads the
// trailing backslash as one command when it is pasted.
export const installCommand =
	'curl -fsSL https://github.com/Miroshka000/mikan/releases/latest/download/install.sh \\\n  | sudo bash';

export type Lang = 'ru' | 'en';
export type Screen = 'dashboard' | 'users' | 'inbounds' | 'telegram' | 'settings';

const docs = (lang: Lang, path: string) => `${import.meta.env.BASE_URL}${lang === 'en' ? 'en/' : ''}${path}`;

export const strings = {
	ru: {
		hero: {
			title: 'VPN-панель, которая не требует присмотра',
			lead: 'Поставьте mikan одной командой\u00a0— дальше она справится сама: подберёт маскировку, уйдёт от блокировок и выдаст каждому приложению настройки, которые у него заработают. Вы занимаетесь людьми, а не конфигами.',
			requirements: 'Нужен сервер с Ubuntu 22.04+ или Debian 12+ (amd64 или arm64) и от 400 МБ памяти.',
			primary: 'Установить',
			secondary: 'Как это устроено',
			art: 'Мандарин, символ mikan',
		},
		screens: {
			title: 'Панель, в которой приятно работать',
			lead: 'Настоящие экраны, а не макеты. Светлая и тёмная тема, русский и английский язык.',
			label: 'Экраны панели',
			items: {
				dashboard: ['Обзор', 'С первого взгляда видно, всё ли в порядке: кто сейчас онлайн, сколько трафика ушло за сутки и как работает каждое подключение.'],
				users: ['Пользователи', 'Срок, трафик и устройства каждого человека на одной строке. Нужных легко найти фильтром и поменять всем сразу.'],
				inbounds: ['Подключения', 'Новый протокол добавляется из пресета, ключи создаются сами. На карточке видно, работает ли он и какие приложения его получают.'],
				telegram: ['Telegram', 'Бот настраивается прямо здесь: меню, тексты, уведомления и рассылки. Предпросмотр сразу показывает, что увидит клиент.'],
				settings: ['Настройки', 'Адрес сервера, оформление подписки и защита входа, а рядом короткие пояснения, что меняет каждая настройка.'],
			} satisfies Record<Screen, [string, string]>,
		},
		features: {
			title: 'Что mikan берёт на себя',
			items: [
				{
					title: 'Ставится без ручной настройки',
					text: 'Установщик сам ставит Docker, получает HTTPS-сертификат, даже если домена нет, находит сайты для маскировки рядом с сервером и поднимает готовые подключения. Админка открывается только по секретной ссылке: посторонний её даже не найдёт.',
					href: docs('ru', 'start/install/'),
				},
				{
					title: 'Переживает блокировки',
					text: 'Если клиенты из разных сетей перестают доходить до протокола, панель сама переносит его на свободный порт или меняет сайт маскировки. Приложения подхватят это при следующем обновлении подписки.',
					href: docs('ru', 'protocols/autotune/'),
				},
				{
					title: 'Обновляется без страха',
					text: 'Перед каждым обновлением панель делает бэкап, а если новая версия не поднялась, откатывается. Упадёт нода или не продлится сертификат\u00a0— сразу напишет вам в Telegram.',
					href: docs('ru', 'operations/updates/'),
				},
				{
					title: 'Клиенты справляются без вас',
					text: 'В Telegram-боте и Mini App клиенты сами покупают и продлевают подписку, видят свои устройства и получают напоминания до конца срока. Пробный период, промокоды и пакеты трафика работают там же.',
					href: docs('ru', 'billing/telegram/'),
				},
				{
					title: 'Растёт вместе с вами',
					text: 'Новый сервер подключается командой с ключом из панели и дальше обновляется прямо из неё. Трафик можно выпускать через другой сервер или через Cloudflare WARP.',
					href: docs('ru', 'nodes/nodes/'),
				},
				{
					title: 'Переезд без новых ссылок',
					text: 'Пользователи из Marzban, PasarGuard, Remnawave и 3x-ui переезжают вместе со сроком и трафиком. Переключите старый домен на mikan, и их прежние ссылки на подписку продолжат работать.',
					href: docs('ru', 'start/migrate/'),
				},
			],
		},
		core: {
			label: 'Под капотом',
			title: 'Своё ядро\u00a0— Citrus',
			lead: 'Большинство панелей строятся вокруг Xray. У mikan своё ядро\u00a0— Citrus, наш форк mihomo, который мы развиваем вместе с панелью. Нода встраивает его как библиотеку, а не запускает отдельной программой. Вот что это даёт:',
			points: [
				['Учёт до байта', 'Трафик считается внутри ядра, по каждому соединению каждого пользователя, включая UDP.'],
				['Лимиты держит сервер', 'Скорость, число соединений и квоты ограничивает сама нода, и клиентский конфиг их не обойдёт.'],
				['Без перезапусков', 'Новый пользователь подключается сразу, у удалённого соединения закрываются сразу, а остальные ничего не замечают.'],
				['Проверено на настоящих клиентах', 'Автотесты гоняют протоколы Citrus против клиентов Xray и mihomo, поэтому подписка работает и в Happ, и в Clash-приложениях.'],
			] as [string, string][],
			more: 'Подробнее о Citrus',
			site: 'Сайт Citrus',
			art: 'Лайм, символ Citrus',
		},
		protocols: {
			title: 'Каждому приложению\u00a0— то, что у\u00a0него заработает',
			lead: 'Подписка узнаёт приложение по запросу и отдаёт только те протоколы, которые оно умеет запускать. Ключа, который «почему-то не работает», у ваших клиентов не будет.',
			headers: ['Протокол', 'Clash-приложения', 'Happ, v2RayTun', 'Hiddify, Karing'],
			yes: 'есть',
			no: 'нет',
			notes: ['¹ Один ключ на всех: учёта и лимитов по пользователям на этих протоколах нет.', '² Hiddify получает AnyTLS с версии 4.'],
			more: 'Все протоколы и их настройки',
			moreHref: docs('ru', 'protocols/presets/'),
		},
		phones: {
			title: 'Удобно и на телефоне',
			text: 'Клиент открывает ссылку на подписку в браузере или прямо в Telegram и видит, сколько дней и трафика у него осталось и какие устройства подключены. Платформа определяется сама, а кнопка «Добавить» открывает подписку сразу в нужном приложении. Панель на телефоне тоже работает, так что проверить, всё ли в порядке, можно откуда угодно.',
			link: 'Про страницу подписки',
			href: docs('ru', 'subscriptions/page/'),
			alts: ['Страница подписки на телефоне', 'Обзор панели на телефоне'],
		},
		cta: {
			title: 'Сделано, чтобы было просто',
			text: 'Мы делаем mikan, чтобы свой VPN было легко поднять и спокойно оставить работать. Панель бесплатная, код открыт. Чтобы попробовать, нужен только чистый сервер.',
			docs: 'Читать про установку',
			github: 'Код на GitHub',
		},
		header: {
			label: 'Проект',
			githubLabel: 'GitHub: исходный код mikan',
			support: 'Поддержать',
			supportLabel: 'Поддержать проект на Tribute',
			otherLanguage: 'English version',
		},
		footer: {
			label: 'Ссылки проекта',
			license: 'mikan\u00a0— свободная программа под GNU GPL v3. Её ядро Citrus\u00a0— форк mihomo, тоже под GPL-3.0.',
			releases: 'Релизы',
			issues: 'Сообщить о проблеме',
			sponsor: 'Поддержать',
		},
	},
	en: {
		hero: {
			title: 'A VPN panel that looks after itself',
			lead: 'Install mikan with one command and it takes it from there: it picks the camouflage, dodges blocking and gives every app settings it can actually run. You look after people, not configs.',
			requirements: 'Needs a server with Ubuntu 22.04+ or Debian 12+ (amd64 or arm64) and at least 400 MB of memory.',
			primary: 'Install',
			secondary: 'How it works',
			art: 'A mandarin, the mikan mascot',
		},
		screens: {
			title: 'A panel that is nice to work in',
			lead: 'Real screens, not mock-ups. Light and dark themes, English and Russian.',
			label: 'Panel screens',
			items: {
				dashboard: ['Overview', 'One look tells you whether all is well: who is online, how much traffic went through today and how every protocol is doing.'],
				users: ['Users', 'Each person’s term, traffic and devices on one line. Find the ones you need with a filter and change them all at once.'],
				inbounds: ['Protocols', 'A new protocol comes from a preset with its keys made for you. Each card shows whether it works and which apps receive it.'],
				telegram: ['Telegram', 'The bot is set up right here: menu, texts, notices and broadcasts. The preview shows exactly what a subscriber will see.'],
				settings: ['Settings', 'Server address, subscription look and sign-in security, with a short note on what each setting changes.'],
			} satisfies Record<Screen, [string, string]>,
		},
		features: {
			title: 'What mikan takes off your hands',
			items: [
				{
					title: 'Installs without the fiddling',
					text: 'The installer sets up Docker, gets an HTTPS certificate even without a domain, finds camouflage sites near the server and brings up ready-made protocols. The admin panel opens only from a secret link, so strangers cannot even find it.',
					href: docs('en', 'start/install/'),
				},
				{
					title: 'Survives blocking',
					text: 'When users from different networks stop reaching a protocol, the panel moves it to a free port or swaps its camouflage site on its own. Apps pick up the change at their next subscription update.',
					href: docs('en', 'protocols/autotune/'),
				},
				{
					title: 'Updates without fear',
					text: 'The panel takes a backup before every update and rolls back if the new version does not come up. If a node goes down or a certificate fails to renew, it messages you in Telegram right away.',
					href: docs('en', 'operations/updates/'),
				},
				{
					title: 'Users manage without you',
					text: 'In the Telegram bot and Mini App users buy and renew their subscription, see their devices and get reminders before the term runs out. Free trials, promo codes and traffic packs work there too.',
					href: docs('en', 'billing/telegram/'),
				},
				{
					title: 'Grows with you',
					text: 'A new server joins with a command and a key from the panel, and from then on it updates from the panel. Traffic can leave through another server or through Cloudflare WARP.',
					href: docs('en', 'nodes/nodes/'),
				},
				{
					title: 'Move in, keep your links',
					text: 'Users from Marzban, PasarGuard, Remnawave and 3x-ui come over with their term and traffic. Point the old domain at mikan and their old subscription links keep working.',
					href: docs('en', 'start/migrate/'),
				},
			],
		},
		core: {
			label: 'Under the hood',
			title: 'Its own core: Citrus',
			lead: 'Most panels are built around Xray. mikan has its own core, Citrus: our fork of mihomo, developed together with the panel. The node embeds it as a library instead of running it as a separate program. Here is what that gives you:',
			points: [
				['Every byte counted', 'Traffic is counted inside the core, per user and per connection, UDP included.'],
				['Limits held by the server', 'Speed, connection count and quotas are enforced by the node itself, and no client config gets around them.'],
				['No restarts', 'A new user connects at once, a removed one is cut off at once, and nobody else notices a thing.'],
				['Tested against real clients', 'Automated tests run Citrus protocols against Xray and mihomo clients, so the subscription works in Happ and in Clash apps alike.'],
			] as [string, string][],
			more: 'More about Citrus',
			site: 'Citrus website',
			art: 'A lime, the Citrus mascot',
		},
		protocols: {
			title: 'Every app gets what it can run',
			lead: 'The subscription recognises the app asking for it and sends only the protocols that app can start. Your users never end up with a key that just will not work.',
			headers: ['Protocol', 'Clash apps', 'Happ, v2RayTun', 'Hiddify, Karing'],
			yes: 'yes',
			no: 'no',
			notes: ['¹ One key for all users: no per-user accounting or limits on these.', '² Hiddify gets AnyTLS from version 4 on.'],
			more: 'All protocols and their settings',
			moreHref: docs('en', 'protocols/presets/'),
		},
		phones: {
			title: 'Made for the phone, too',
			text: 'A user opens the subscription link in a browser or right inside Telegram and sees how many days and how much traffic are left and which devices are connected. The platform is detected, and the Add button opens the subscription straight in the right app. The panel works on a phone as well, so you can check that all is well from anywhere.',
			link: 'About the subscription page',
			href: docs('en', 'subscriptions/page/'),
			alts: ['The subscription page on a phone', 'The panel overview on a phone'],
		},
		cta: {
			title: 'Made to be simple',
			text: 'We build mikan so that your own VPN is easy to set up and safe to leave running. The panel is free and the code is open. All you need to try it is a clean server.',
			docs: 'Read about the install',
			github: 'Code on GitHub',
		},
		header: {
			label: 'Project',
			githubLabel: 'GitHub: the mikan source code',
			support: 'Support',
			supportLabel: 'Support the project on Tribute',
			otherLanguage: 'Русская версия',
		},
		footer: {
			label: 'Project links',
			license: 'mikan is free software under the GNU GPL v3. Its core, Citrus, is a fork of mihomo, also under GPL-3.0.',
			releases: 'Releases',
			issues: 'Report a problem',
			sponsor: 'Sponsor',
		},
	},
} as const;

// Which app gets which protocol: the table "Who gets what" in protocols/presets.mdx, the
// columns Clash apps (mihomo core), Xray apps, sing-box apps. The fifth value is the number
// of the row's note under the table (protocols.notes): 1 one key for all users, 2 Hiddify 4+.
export const protocolMatrix: [string, boolean, boolean, boolean, (1 | 2)?][] = [
	['VLESS · REALITY · Vision', true, true, true],
	['VLESS · REALITY · XHTTP', true, true, false],
	['VLESS · REALITY · gRPC', true, true, true],
	['VLESS PQ', true, true, false],
	['Trojan · REALITY', true, true, true],
	['VLESS · TLS · WebSocket', true, true, true],
	['CDN · VLESS · XHTTP', true, true, false],
	['Hysteria2', true, true, true],
	['TUIC v5', true, false, true],
	['AnyTLS', true, false, true, 2],
	['TrustTunnel', true, false, false],
	['ShadowQUIC', true, false, false],
	['Mieru', true, false, false],
	['Shadowsocks-2022', true, true, true],
	['Sudoku', true, false, false, 1],
	['Snell', true, false, false, 1],
];
