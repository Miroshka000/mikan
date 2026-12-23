package main

import (
	"strconv"
	"strings"

	addonspec "mikan/spec/addons"
)

var trustSigners = map[string]string{
	"publisher": "ключ издателя",
	"catalog":   "ключ каталога",
	"timestamp": "онлайн-ключ свежести",
	"registry":  "ключ реестра",
	"source":    "ключ источника",
	"":          "нет: держит хэш",
}

func trustPage(c *addonspec.Contract) string {
	t := c.Trust
	p := newPage("Справочник: подписи и доверие",
		"Подписи v3: ключ и отпечаток, строгий разбор, документы каталога, реестра, источников и ротации ключа с их файлами, контекстами, пределами и сроками.")
	p.para("Аддон подписывает свой манифест ключом издателя. Каталог, реестр и сторонние источники подписывают свои индексы, а панель и хост проверяют всю цепочку от индекса до манифеста и digest образа, прежде чем показать окно согласия. Без подписи ставится только `local/<имя>`.")
	p.heading("Подпись и ключ")
	p.para(sentence(t.Signature.Note["ru"]))
	p.para("Файл подписи — " + code("<файл>"+t.Signature.Suffix) + ". Ключ начинается с " + code(t.Signature.KeyPrefix) + ", отпечаток — с " + code(t.Signature.FingerprintPrefix) + ".")
	p.heading("Строгий разбор")
	p.para(sentence(t.StrictJSON["ru"]))
	p.heading("Документы")
	p.para("Контекст — строка, которую подпись покрывает перед байтами файла; в подписи за ней идёт перевод строки. Имена файлов плоские, как у ассетов релиза: `<ns>`, `<name>` и `<sha256>` заменяются значениями. «Срок» — насколько далеко от текущего момента может стоять `expires`; допуск часов сервера — " + minutes(t.ClockSkewS) + ".")
	rows := make([][]string, 0, len(t.Documents.Keys))
	for _, name := range t.Documents.Keys {
		d := t.Documents.Items[name]
		rows = append(rows, []string{text(d.Title["ru"]), code(d.File), orDash(code(strings.TrimSuffix(d.Context, "\n"))),
			trustSigners[d.Signer], bytesSize(d.MaxBytes), daysText(d.ExpiresMaxDays), ct(d.Note["ru"])})
	}
	p.table([]string{"Документ", "Файл", "Контекст", "Подпись", "Предел", "Срок", "Что это"}, rows)
	p.para("Схемы документов — `trust/*.schema.json` в ассете спецификации `addon-spec`: по ним проверяют индексы маркетплейс и реестр.")
	return p.String()
}

func minutes(s int) string {
	if s%60 != 0 {
		return strconv.Itoa(s) + " с"
	}
	return strconv.Itoa(s/60) + " мин"
}

// bytesSize writes a size in KiB or MiB when it is a whole number of them.
func bytesSize(n int) string {
	switch {
	case n%(1<<20) == 0:
		return strconv.Itoa(n>>20) + " МиБ"
	case n%(1<<10) == 0:
		return strconv.Itoa(n>>10) + " КиБ"
	}
	return strconv.Itoa(n) + " Б"
}

func daysText(d int) string {
	if d == 0 {
		return "—"
	}
	return strconv.Itoa(d) + " дн."
}
