package bottext

import (
	"fmt"
	"strconv"
	"time"

	"mikan/internal/textutil"
)

// Date is t as a day of the panel's zone (textutil.Zone), as the profile's name says it.
func (w *WordTable) Date(t time.Time) string {
	t = t.In(textutil.Zone)
	if w == &en {
		return fmt.Sprintf("%s %d, %d", w.Months[t.Month()-1], t.Day(), t.Year())
	}
	return fmt.Sprintf("%d %s %d", t.Day(), w.Months[t.Month()-1], t.Year())
}

func (w *WordTable) ShortDate(t time.Time) string {
	t = t.In(textutil.Zone)
	if w == &en {
		return fmt.Sprintf("%s %d", w.Months[t.Month()-1][:3], t.Day())
	}
	return fmt.Sprintf("%d %s", t.Day(), w.Months[t.Month()-1])
}

func (w *WordTable) Days(n int) string {
	if w == &en {
		if n == 1 {
			return "1 day"
		}
		return fmt.Sprintf("%d days", n)
	}
	switch {
	case n%10 == 1 && n%100 != 11:
		return fmt.Sprintf("%d день", n)
	case n%10 >= 2 && n%10 <= 4 && (n%100 < 10 || n%100 >= 20):
		return fmt.Sprintf("%d дня", n)
	}
	return fmt.Sprintf("%d дней", n)
}

func (w *WordTable) Bytes(n int64) string {
	if w == &en {
		return textutil.Size(n, "en")
	}
	return textutil.Size(n, "ru")
}

// Period is the unbind window in words: "сутки", "неделю", "10 дней".
func (w *WordTable) Period(days int) string {
	switch days {
	case 1:
		return w.PerDay
	case 7:
		return w.PerWeek
	case 30:
		return w.PerMonth
	}
	return fmt.Sprintf(w.PerDays, w.Days(days))
}

// Span is a pause in hours, whole days as days.
func (w *WordTable) Span(hours int) string {
	if hours >= 24 && hours%24 == 0 {
		return w.Days(hours / 24)
	}
	return fmt.Sprintf(w.Hours, hours)
}

func (w *WordTable) Ago(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return w.JustNow
	case d < time.Hour:
		return fmt.Sprintf(w.MinAgo, int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf(w.HoursAgo, int(d/time.Hour))
	case d < 48*time.Hour:
		return w.Yesterday
	}
	return fmt.Sprintf(w.DaysAgo, w.Days(int(d/(24*time.Hour))))
}

// When is a moment to wait for, with its time.
func (w *WordTable) When(t time.Time) string {
	if t.IsZero() {
		return w.JustNow
	}
	return w.ShortDate(t) + " " + t.Format("15:04") + " UTC"
}

// In is how long until t, to the next whole hour (days when it is whole days): "5 ч".
func (w *WordTable) In(t, now time.Time) string {
	hours := int((t.Sub(now) + time.Hour - time.Nanosecond) / time.Hour)
	return w.Span(max(hours, 1))
}

// Price: "⭐ 150" or "199 ₽" / "199,50 ₽".
func (w *WordTable) Price(amount int64, currency string) string {
	if currency == "XTR" {
		return "⭐ " + strconv.FormatInt(amount, 10)
	}
	sign, ok := currencySigns[currency]
	if !ok {
		sign = currency
	}
	s := strconv.FormatInt(amount/100, 10)
	if k := amount % 100; k != 0 {
		sep := ","
		if w == &en {
			sep = "."
		}
		s += fmt.Sprintf("%s%02d", sep, k)
	}
	return s + " " + sign
}

// currencySigns: how amounts of a balance's currency show; another shows by its code.
var currencySigns = map[string]string{"RUB": "₽", "USD": "$", "EUR": "€", "UAH": "₴", "BYN": "Br", "KZT": "₸", "UZS": "сўм", "USDT": "USDT"}

// WithPackages is a quota with what is left of its packages: "100 GB + packages 32 GB".
func (w *WordTable) WithPackages(limit, extra int64) string {
	if extra <= 0 {
		return w.Bytes(limit)
	}
	return fmt.Sprintf(w.PlusPackages, w.Bytes(limit), w.Bytes(extra))
}
