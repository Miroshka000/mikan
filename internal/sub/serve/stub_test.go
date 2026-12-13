package serve

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"mikan/internal/sub/apps"
)

func TestStubText(t *testing.T) {
	d := apps.Decision{Install: []string{"Happ", "INCY", "Koala Clash"}}
	for _, c := range []struct {
		lang string
		d    apps.Decision
		want string
	}{
		{"en", d, "⛔ This app is not supported —\ninstall Happ, INCY or Koala Clash"},
		{"ru", d, "⛔ Это приложение не поддерживается —\nустановите Happ, INCY или Koala Clash"},
		{"en", apps.Decision{Install: []string{"Happ", "INCY"}}, "⛔ This app is not supported —\ninstall Happ or INCY"},
		{"en", apps.Decision{Install: []string{"Happ"}}, "⛔ This app is not supported —\ninstall Happ"},
		{"en", apps.Decision{}, "⛔ This app is not supported —\nopen the subscription link in a browser"},
		{"ru", apps.Decision{}, "⛔ Это приложение не поддерживается —\nоткройте ссылку подписки в браузере"},
		{"en", apps.Decision{Action: apps.Action{Text: " Use Happ,\r\nit is free "}, Install: d.Install}, "Use Happ,\nit is free"},
	} {
		if got := StubText(c.lang, c.d); got != c.want {
			t.Errorf("%s: %q, want %q", c.lang, got, c.want)
		}
	}
}

// A stub's words are entries of at most StubLineMax letters: the admin's lines each, a long
// one broken after a dash or a sentence first, else at spaces into entries about as long as
// each other; never a dash to start one, never more than StubEntriesMax.
func TestStubLines(t *testing.T) {
	long := strings.Repeat("a", StubLineMax+5)
	for _, c := range []struct {
		text string
		want []string
	}{
		{"⛔ Подписка закончилась — продлите её в боте", []string{"⛔ Подписка закончилась —", "продлите её в боте"}},
		{"⛔ Устройство заблокировано", []string{"⛔ Устройство заблокировано"}},
		// Two parts that fit together stay one entry; the part after them does not fit.
		{"Срок вышел. Тариф {tariff} — продлите в боте @our_shop_bot", []string{"Срок вышел. Тариф {tariff} —", "продлите в боте @our_shop_bot"}},
		// A part too long for one entry is wrapped evenly: no word alone on the last one.
		{"⏸ This device was unbound — only the administrator can let it connect again",
			[]string{"⏸ This device was unbound —", "only the administrator", "can let it connect again"}},
		// The admin's line breaks, blank lines left out, tabs and runs of spaces as one.
		{" Line one\r\n\r\n\tLine   two \rLine three\n", []string{"Line one", "Line two", "Line three"}},
		// A dash on its own stays with the word before it, wherever the break falls.
		{"Ваш тариф закончился сегодня утром - продлите", []string{"Ваш тариф закончился сегодня утром -", "продлите"}},
		{long + " end", []string{long[:StubLineMax], long[StubLineMax:] + " end"}},
		{"\n \n", nil},
	} {
		if got := StubLines(c.text); !slices.Equal(got, c.want) {
			t.Errorf("%q:\n got %q\nwant %q", c.text, got, c.want)
		}
	}
	var many []string
	for i := range StubEntriesMax + 3 {
		many = append(many, "line "+strconv.Itoa(i))
	}
	if got := StubLines(strings.Join(many, "\n")); !slices.Equal(got, many[:StubEntriesMax]) {
		t.Errorf("cut to %d: %q", StubEntriesMax, got)
	}
	// What StubLines made it makes again: the tester's text is the entries the app gets.
	text := "Ваша подписка закончилась. Чтобы продлить, напишите @support_bot или откройте бот @shop_bot"
	once := StubLines(text)
	if again := StubLines(strings.Join(once, "\n")); !slices.Equal(once, again) || len(once) != 3 {
		t.Errorf("%q, again %q", once, again)
	}
	for _, l := range once {
		if utf8.RuneCountInString(l) > StubLineMax {
			t.Errorf("%q is longer than %d", l, StubLineMax)
		}
	}
}

// Two entries of one name, or one named as the main group, would make Clash and sing-box
// refuse the stub: a repeat gets an invisible mark per time it was taken.
func TestStubNames(t *testing.T) {
	got := stubNames([]string{"———", "Renew in the bot", "———", "VPN", "———"}, "VPN")
	want := []string{"———", "Renew in the bot", "———\u200b", "VPN\u200b", "———\u200b\u200b"}
	if !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}
