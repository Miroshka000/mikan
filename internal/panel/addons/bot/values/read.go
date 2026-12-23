package values

import (
	"strings"

	"mikan/internal/tgtext"
)

// Parse is tgtext.Parse for a text with placeholders. An author writes one the same way in every
// markup, though MarkdownV2 keeps its braces for itself and an underscore opens an italic in
// both Markdowns; one he did escape is read as well.
func Parse(mode tgtext.Mode, src string) (tgtext.Text, error) {
	if len(src) > tgtext.MaxSource {
		return tgtext.Text{}, tgtext.ErrTooLong
	}
	guarded, underscore, err := guard(mode, src)
	if err != nil {
		return tgtext.Text{}, err
	}
	t, err := tgtext.Parse(mode, guarded)
	if err != nil {
		return tgtext.Text{}, err
	}
	if underscore != "" {
		// One unit of UTF-16 for another: the entities stay where they are.
		t.Plain = strings.ReplaceAll(t.Plain, underscore, "_")
	}
	// A link to what is no address goes without a trace, and the placeholder in it would too.
	if strings.Count(t.Plain, opening) < strings.Count(src, opening) {
		return tgtext.Text{}, denied(opening, whyAddress)
	}
	return t, nil
}

// FromEntities is tgtext.FromEntities for a text with placeholders.
func FromEntities(plain string, entities []tgtext.Entity) (tgtext.Text, error) {
	if err := noneInAddresses(entities); err != nil {
		return tgtext.Text{}, err
	}
	return tgtext.FromEntities(plain, entities)
}

func noneInAddresses(entities []tgtext.Entity) error {
	for _, e := range entities {
		if i := strings.Index(e.URL, opening); i >= 0 {
			_, end, _ := cut(e.URL[i:])
			return denied(e.URL[i:i+end], whyAddress)
		}
	}
	return nil
}

// guard writes the placeholders of src so that the markup reads them as a text. In the older
// Markdown nothing inside an entity is escaped, so there a character src does not have stands
// for each underscore of a placeholder; it is given back, "" in the other modes.
func guard(mode tgtext.Mode, src string) (guarded, underscore string, err error) {
	var write func(placeholder string) string
	switch mode {
	case tgtext.MarkdownV2:
		write = escaped
	case tgtext.Markdown:
		underscore = unused(src)
		write = func(p string) string { return strings.ReplaceAll(p, "_", underscore) }
	default:
		return src, "", nil
	}
	var out strings.Builder
	for {
		i := strings.Index(src, opening)
		if i < 0 {
			break
		}
		body, end, closed := cut(src[i:])
		p, known := parse(strings.ReplaceAll(body, `\`, ""))
		if !closed || !known {
			return "", "", denied(src[i:i+end], whyUnknown)
		}
		out.WriteString(src[:i])
		out.WriteString(write(p.String()))
		src = src[i+end:]
	}
	out.WriteString(src)
	return out.String(), underscore, nil
}

// escaped is a placeholder in MarkdownV2, where any character of ASCII may be escaped.
func escaped(placeholder string) string {
	var out strings.Builder
	for i := range len(placeholder) {
		out.WriteByte('\\')
		out.WriteByte(placeholder[i])
	}
	return out.String()
}

// The private use area of Unicode's basic plane has more characters than a text of
// tgtext.MaxSource holds, so one of them is always unused.
const firstPrivate = '\ue000'

func unused(src string) string {
	c := firstPrivate
	for strings.ContainsRune(src, c) {
		c++
	}
	return string(c)
}
