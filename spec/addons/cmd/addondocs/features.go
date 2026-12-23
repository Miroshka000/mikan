package main

import (
	"strconv"

	addonspec "mikan/spec/addons"
)

var featureSides = map[string]string{
	addonspec.FeatureSidePanel: "панель",
	addonspec.FeatureSideSDK:   "SDK",
}

func featuresPage(c *addonspec.Contract) string {
	f := c.Features
	p := newPage("Справочник: возможности",
		"Версия API аддонов, возможности панели и SDK для рукопожатия и engines.features, возможности хоста.")
	p.heading("Версия API")
	p.para("Панель этого контракта говорит на API аддонов " + code(f.AddonAPI) + ". Она обслуживает и все прежние версии 3.x: в 3.x только добавляют. В рукопожатии SDK перечисляет версии, которые знает, и панель выбирает старшую общую; общей нет — 426 `api_unsupported`. Нижняя граница `engines.addon-api` выше версии панели — 409 `panel_outdated`, верхняя граница бывает только `<4`.")
	p.heading("Возможности панели и SDK")
	p.para("Возможности — то, что умеют панель и SDK сверх самого API. SDK называет свои в запросе рукопожатия, панель отвечает пересечением со своими возможностями открытой фазы. Без чего аддон не работает, он пишет в `engines.features` манифеста: если у панели такой возможности нет, установка получает 409 `panel_outdated` с её именем в `errors[0].value`. Возможности SDK панель только записывает в карточку аддона, в `engines.features` их не пишут.")
	p.para("«Фаза» — когда сторона начинает это уметь: фаза 1 — релиз v3.")
	rows := make([][]string, 0, len(f.Features.Keys))
	for _, name := range f.Features.Keys {
		ft := f.Features.Items[name]
		rows = append(rows, []string{code(name), featureSides[ft.Side], ft.Since, strconv.Itoa(ft.Phase), ct(ft.Summary["ru"])})
	}
	p.table([]string{"Возможность", "Чья", "С версии", "Фаза", "Что даёт"}, rows)
	hostFeatures(p, c.HostFeatures)
	return p.String()
}

func hostFeatures(p *page, f addonspec.HostFeaturesFile) {
	p.heading("Возможности хоста")
	p.para("Хост сообщает панели не версию, а список возможностей. Если вкладу или рантайму аддона нужна возможность, которой у хоста нет, установка получает 409 `host_outdated` с её именем: админу нужно обновить mikan.")
	rows := make([][]string, 0, len(f.Features.Keys))
	for _, name := range f.Features.Keys {
		h := f.Features.Items[name]
		rows = append(rows, []string{code(name), h.Since, strconv.Itoa(h.Phase), ct(h.Summary["ru"]), orDash(codes(h.NeededFor)), orDash(codes(h.Requires))})
	}
	p.table([]string{"Возможность", "С версии", "Фаза", "Что это", "Без неё не работает", "Нужны"}, rows)
}
