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
	p.para(fmt.Sprintf("Принимаются только обычные файлы и каталоги. Путь файла или каталога — %s без сегментов %s. Сегмент не кончается точкой: Windows её срезает, и `js./app.js` распаковался бы там в `js/app.js`. Имя каталога проверяется без одного завершающего %s, сам каталог пропускается. Каждый путь встречается один раз без учёта регистра: macOS и Windows распаковывают `App.js` и `app.js` в один файл. Каталог и файл с одним именем — тоже повтор. Файл не называется как папка другого пути: `app.js` и `app.js/x.js` отвергают бандл в любом порядке. Запись каталога может идти и после его файлов. Вход — %s в корне бандла, его открывает каждая страница.",
		code(b.Name), codes(b.SegmentsDenied), code(b.DirSuffix), code(b.Entry)))
	p.para("Любой tar должен распаковать архив в те же файлы, что приняла панель, поэтому она принимает только то, что все читают одинаково. Каждый заголовок — ustar или PAX по своей сигнатуре: собственный формат GNU tar (у него он по умолчанию, нужен `--format=pax`), длинные имена GNU, формат star и tar старше ustar отвергают бандл. Тип файла — `0`: старый тип `\\0` Python читает как каталог, если имя в заголовке кончается на `/`. У файла и каталога нет имени ссылки, ни в записи PAX `linkpath`, ни в поле заголовка: такой файл bsdtar распаковывает жёсткой ссылкой. Перед записью не больше одного заголовка PAX, и его запись `path` — имя этой записи. Записи PAX такие, как их пишет POSIX: каждый ключ один раз, длина записи только из цифр, значение не пустое, `size` только из цифр. Глобального заголовка PAX нет: его пишет `git archive` коммита, а `git archive` дерева (`HEAD^{tree}`) не пишет. У каталога нет данных, у файла — записей PAX разреженного файла (`GNU.sparse.*`, `SCHILY.realsize`, `SUN.holesdata`). Архив кончается двумя нулевыми блоками, после них — только нули, после последнего члена gzip — ничего.")
	p.para("Нарушение правила — 422 `bundle_invalid`, тело больше предела — 413 `body_too_large`: с `Content-Length` больше предела панель отвечает сразу и тело не читает. Пока идёт другая загрузка этой установки или две загрузки панели, ответ — 429 `rate_limited` со значением `ui_bundle_uploads` и `Retry-After`. После отказа в бандле (413, 422, оборванное тело) его следующая загрузка ждёт 30 секунд, после каждого следующего отказа подряд вдвое дольше, до 10 минут: тоже 429 с `Retry-After`.")
	p.para("Расширение файла берётся после последней точки имени и сравнивается в нижнем регистре. Список закрытый: файл с другим расширением отвергает бандл.")
	rows := make([][]string, 0, len(b.Types.Keys))
	for _, ext := range b.Types.Keys {
		rows = append(rows, []string{code(ext), code(b.Types.Items[ext])})
	}
	p.table([]string{"Расширение", "Content-Type"}, rows)
}
