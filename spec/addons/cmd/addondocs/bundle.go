package main

import (
	"fmt"
	"strconv"

	addonspec "mikan/spec/addons"
)

// bundlePoint is the point whose bundle the handshake asks for.
const bundlePoint = "ui.pages"

// inboxBundle writes the rules of the pages' bundle: the handshake asks for it, and the upload
// operation sends authors here for what the file may hold.
func inboxBundle(p *page, b *addonspec.BundleRules) {
	p.heading("Бандл страниц")
	p.para(fmt.Sprintf("Страницы админки — статика аддона. Если рукопожатие ответило `ui_bundle.have: false`, аддон загружает её `PUT /api/v1/addon/ui/bundle`. Тело — архив одного из форматов %s (tar в варианте ustar или PAX, gzip панель узнаёт по первым байтам). sha256 тела, как оно загружено, должен совпасть с `contributes.ui.bundle` манифеста.",
		codes(b.Formats)))
	p.table([]string{"Предел", "Значение"}, [][]string{
		{"Тело запроса", sizeText(b.BodyMax)},
		{"Содержимое файлов после распаковки", sizeText(b.UnpackedMax)},
		{"Поток tar после распаковки, с заголовками", sizeText(b.StreamMax)},
		{"Файлов", strconv.Itoa(b.FilesMax)},
		{"Записей вместе с каталогами", strconv.Itoa(b.EntriesMax)},
		{"Путь", "до " + strconv.Itoa(b.PathMax) + " байт"},
	})
	p.para(fmt.Sprintf("Принимаются только обычные файлы и каталоги. Путь файла или каталога — %s без сегментов %s. Имя каталога проверяется без одного завершающего %s, сам каталог пропускается. Каждый путь встречается один раз: каталог и файл с одним именем — тоже повтор. Вход — %s в корне бандла, его открывает каждая страница. Нарушение правила — 422 `bundle_invalid`, тело больше предела — 413 `body_too_large`.",
		code(b.Name), codes(b.SegmentsDenied), code(b.DirSuffix), code(b.Entry)))
	p.para("Расширение файла берётся после последней точки имени и сравнивается в нижнем регистре. Список закрытый: файл с другим расширением отвергает бандл.")
	rows := make([][]string, 0, len(b.Types.Keys))
	for _, ext := range b.Types.Keys {
		rows = append(rows, []string{code(ext), code(b.Types.Items[ext])})
	}
	p.table([]string{"Расширение", "Content-Type"}, rows)
}
