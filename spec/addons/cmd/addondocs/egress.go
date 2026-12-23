package main

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	addonspec "mikan/spec/addons"
)

func egressPage(c *addonspec.Contract) string {
	e := c.Egress
	p := newPage("Справочник: выход в сеть и секреты",
		"Выход аддонов v3 в сеть: маска хоста, закрытые имена и адреса, пределы и коды отказа прокси, запросы net/fetch, вымарывание секретов, проверка подписей и журнал.")
	p.para("Наружу аддон ходит двумя путями: через прокси панели и запросами `net/fetch`, в которые панель сама подставляет секреты. Список хостов, запреты, бюджет и журнал у них общие. Как настроить клиент в Go, Node и Python — на странице [исходящих запросов](/mikan/addons-v3/proxy/), формы запросов и ответов `net/fetch` — в [справочнике операций](/mikan/addons-v3/reference/operations/).")
	egressHosts(p, e)
	egressProxy(p, e)
	egressFetch(p, e)
	egressSecrets(p, e)
	egressJournal(p, e)
	return p.String()
}

func egressHosts(p *page, e addonspec.EgressFile) {
	p.heading("Хосты")
	p.para(sentence(e.Hosts.Note["ru"]))
	limits := make([]string, 0, len(e.Hosts.Max))
	for _, tier := range slices.Sorted(maps.Keys(e.Hosts.Max)) {
		limits = append(limits, fmt.Sprintf("%s — до %d", tierName(tier), e.Hosts.Max[tier]))
	}
	p.para(fmt.Sprintf("Маски — только у уровней: %s. Хостов в `egress` одного манифеста: %s. Порт, если `ports` не задан, — %d.",
		tiersText(e.Hosts.MaskTiers, false), strings.Join(limits, ", "), e.Hosts.DefaultPort))
	ports := make([]string, len(e.Hosts.ClosedPorts))
	for i, port := range e.Hosts.ClosedPorts {
		ports[i] = strconv.Itoa(port)
	}
	p.para("Порты, на которых хост не открыть ни в `ports`, ни в `x-mikan-egress-ports`: " + codes(ports) + ". Там слушают службы, которые читают открытый текст построчно: почта без TLS с первого байта, FTP, syslog, Redis, memcached. Манифест с таким портом — 422 `manifest_invalid`.")
	p.heading("Что закрыто всегда")
	p.para("Ни `egress` манифеста, ни поле настроек этого не открывают:")
	p.para("- частные сети, loopback, link-local, адреса метаданных облаков, подсеть аддонов;\n- адреса самого сервера и имена панели: админка, подписки, сайт, домен аддонов, прежние домены;\n- имена и адреса нод;\n- Telegram: имена " + codes(e.Telegram.Suffixes) + " и всё под ними, а также адреса сетей, которые [публикует Telegram](" + e.Telegram.NetworksSource + "), какое бы имя на них ни вело.")
	p.para("Имя проверяется по списку установки до запроса в DNS, адрес — при самом соединении.")
	p.para(fmt.Sprintf("Ответ DNS на имя хоста действует %s, каким бы ни был его TTL, и берутся из него не больше %d адресов. Ответ, который привёл на этот сервер, панель или ноду, остаётся у имени до конца суток UTC, а админ получает уведомление. С %d-го такого ответа за сутки имена установки, которые туда привели, закрыты до конца суток целиком: прокси и `net/fetch` отвечают `address`.",
		minutes(e.DNS.HoldMS/1000), e.DNS.AddrsMax, e.DNS.RefusalsMax))
}

func egressProxy(p *page, e addonspec.EgressFile) {
	x := e.Proxy
	p.heading("Пределы прокси")
	p.table([]string{"Предел", "Значение"}, [][]string{
		{"Соединений установки одновременно, в том числе тех, где ещё нет `CONNECT`", strconv.Itoa(x.Conns)},
		{"Новых `CONNECT` установки в секунду", strconv.Itoa(x.ConnectsPerS)},
		{"Скорость установки, в каждую сторону", strconv.Itoa(x.MiBPerS) + " МиБ/с"},
		{"Запрос `CONNECT` с заголовками", "до " + sizeText(x.Connect.Max) + " за " + seconds(x.Connect.TimeoutMS)},
		{"ClientHello", "до " + sizeText(x.Hello.Max) + " за " + seconds(x.Hello.TimeoutMS)},
		{"Соединение с хостом", seconds(x.DialTimeoutMS)},
		{"Туннель без единого байта", minutes(x.IdleTimeoutMS / 1000)},
		{"Трафик в сутки", "бюджет `egress_mib_per_day`, [справочник бюджетов](/mikan/addons-v3/reference/budgets/)"},
	})
	p.para(fmt.Sprintf("С одного адреса — не больше %d одновременных соединений к `MIKAN_API` и столько же к прокси; новых соединений к `MIKAN_API` — не больше %d в секунду, разом до %d.",
		e.Gateway.ConnsPerAddress, e.Gateway.ListenerNewPerS, e.Gateway.ListenerNewBurst))
	p.heading("Отказ в CONNECT")
	p.para("Причина отказа — в заголовке ответа " + code(x.RefusedHeader) + ". Прокси проверяет запрос в порядке таблицы и отвечает первой причиной. Имя вне списка установки всегда получает `host`: по ответу нельзя узнать, что за имя закрыто.")
	p.table([]string{"Код", "HTTP", "Что значит"}, egressCodeRows(x.Refusals))
	p.para("Если хост разрешён, но соединения с ним нет, ответ приходит без этого заголовка:")
	p.table([]string{"Причина", "HTTP", "Что значит"}, egressCodeRows(e.Failures))
	p.para("После ответа 200 прокси ждёт ClientHello и только потом соединяет стороны. Если ClientHello не подходит, соединение закрывается, а причина остаётся в журнале:")
	rows := make([][]string, 0, len(x.HelloRefusals.Keys))
	for _, name := range x.HelloRefusals.Keys {
		rows = append(rows, []string{code(name), ct(x.HelloRefusals.Items[name]["ru"])})
	}
	p.table([]string{"Причина", "Что значит"}, rows)
}

// egressCodeRows are the reasons the proxy answers with a status of its own.
func egressCodeRows(codes addonspec.Ordered[addonspec.EgressCode]) [][]string {
	rows := make([][]string, 0, len(codes.Keys))
	for _, name := range codes.Keys {
		if r := codes.Items[name]; r.Status != 0 {
			rows = append(rows, []string{code(name), strconv.Itoa(r.Status), ct(r.Ru)})
		}
	}
	return rows
}

func egressFetch(p *page, e addonspec.EgressFile) {
	f := e.Fetch
	p.heading("Запросы net/fetch")
	p.table([]string{"Правило", "Значение"}, [][]string{
		{"Методы", codes(f.Methods)},
		{"Адрес", "только `https`, иначе 403 `egress_denied` со значением " + code(f.SchemeRefusal) + "; хост и порт из списка установки"},
		{"`timeout_ms`", fmt.Sprintf("от %d до %d, по умолчанию %d", f.TimeoutMS.Min, f.TimeoutMS.Max, f.TimeoutMS.Default)},
		{"Тело ответа", "до " + sizeText(f.ResponseMax) + " после распаковки; панель распаковывает " + codes(f.Unpacks)},
		{"Секретов в запросе", fmt.Sprintf("до %d, из них с `sigv4` — %d", f.SecretsMax, f.Sigv4Max)},
		{"Запросов одновременно", fmt.Sprintf("%d у установки, %d у панели; больше — 429 `rate_limited` со значением %s", f.Concurrent.Install, f.Concurrent.Panel, code(f.LimitName))},
		{"Заголовки, которые ставит панель", codes(f.DeniedHeaders) + " и все " + code(f.DeniedHeaderPrefixes[0]+"*") + ": в запросе аддона — 422 `inject_invalid`, в `inject.header` манифеста — 422 `manifest_invalid`"},
		{"Заголовки, которые панель убирает", codes(f.DroppedHeaders) + ": в запросе аддона — без отказа, в `inject.header` манифеста — 422 `manifest_invalid`"},
		{"Заголовки, закрытые в запросе с секретом", codes(f.RangeHeaders) + ": 422 `inject_invalid`, если секрет идёт по ссылке и не подписью `sigv4`. С ними аддон прочитал бы значение по частям. В `inject.header` манифеста — 422 `manifest_invalid`"},
	})
	p.para(sentence(f.Note["ru"]))
}

func egressSecrets(p *page, e addonspec.EgressFile) {
	p.heading("Что вымарывается из ответа")
	p.para("Значения секретов, ушедших с запросом, панель вырезает из заголовков и тела ответа в таких формах:")
	p.para(egressList(e.Redaction.Forms))
	p.para(fmt.Sprintf("Значение секрета — от 1 до %d байт. У секрета по ссылке, у которого есть `hosts`, — не короче %d знаков без пробелов по краям; из одних цифр — от %d, из одних hex-цифр — от %d. Короткое значение вырезалось бы и там, где это не оно, а аддон подобрал бы его по месту выреза.", e.SecretValue.Max, e.SecretValue.MinWithHosts, e.SecretValue.MinDigits, e.SecretValue.MinHex))
	p.para("У `inject: header` тот же порог у ключа внутри заголовка: `Bearer 40719385` панель не отправит, как и `Basic` со слабым паролем. Частей от 8 знаков в заголовке — не больше 32.")
	p.para("У `inject: url` тот же порог у значений параметров: адрес, где в query стоит, например, пароль из 8–11 цифр, панель не отправит. Более короткое значение из одних цифр или hex-цифр, как в `?pin=4071`, проходит, только если в адресе есть ещё и ключ: сегмент пути или значение параметра от 8 знаков с цифрами или от 20 без них. Остальные короткие значения, например `?k=x7Yb`, панель пропускает. Отдельно она их не вырезает, и аддон может подобрать такое значение, если знает остальной адрес. Число в пути адреса проходит: чаще всего это номер аккаунта. Но аддон может его подобрать, как и короткий код рядом с ним, поэтому на номер в пути как на тайну не полагайтесь.")
	p.para("Пароль, который придумал человек, подбирается так же и при большей длине: аддон отправляет хосту список частых паролей и смотрит, где в ответе `***`. В описании секрета просите ключ или токен, который выдал сервис.")
	p.heading("Проверка подписи")
	v := e.Verify
	p.para("Алгоритмы `POST /api/v1/addon/secrets/{name}/verify`:")
	rows := make([][]string, 0, len(v.Algs.Keys))
	for _, alg := range v.Algs.Keys {
		rows = append(rows, []string{code(alg), ct(v.Algs.Items[alg]["ru"])})
	}
	p.table([]string{"`alg`", "Что сравнивается"}, rows)
	p.para(fmt.Sprintf("`mac_encoding` — %s, без него %s. У `/hmac` те же алгоритмы, кроме %s, и он есть только у секрета с `delivery: value`.", codes(v.MACEncodings), code(v.MACEncodings[0]), code(addonspec.VerifyEqual)))
	p.para(fmt.Sprintf("После %d несошедшихся проверок одного секрета за час `/verify` отвечает 429 `rate_limited` со значением %s и `Retry-After`, а админ получает одно уведомление.", v.Failures.Max, code(v.LimitName)))
}

func egressJournal(p *page, e addonspec.EgressFile) {
	j := e.Journal
	p.heading("Журнал")
	p.para(fmt.Sprintf("Админ видит, куда и сколько ходил аддон: строка на час, хост, порт и результат. Строки хранятся %d дней. Разных хостов за час у установки — до %d, остальные собираются в одну строку.", j.KeepDays, j.HostsPerHour))
	rows := make([][]string, 0, len(j.Fields.Keys))
	for _, field := range j.Fields.Keys {
		rows = append(rows, []string{code(field), ct(j.Fields.Items[field]["ru"])})
	}
	p.table([]string{"Поле", "Что это"}, rows)
}

// egressList writes the texts of a list as bullets, each ended as the list needs.
func egressList(l addonspec.Ordered[addonspec.Text]) string {
	lines := make([]string, len(l.Keys))
	for i, k := range l.Keys {
		end := ";"
		if i == len(l.Keys)-1 {
			end = "."
		}
		lines[i] = "- " + ct(l.Items[k]["ru"]) + end
	}
	return strings.Join(lines, "\n")
}
