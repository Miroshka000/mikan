package addon

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/redact"
)

// redacting cuts the credentials the panel and the host gave the addon out of what goes into the
// journal: an error of a Telegram framework has the address of the proxy with the token in it.
type redacting struct{ to slog.Handler }

func (h redacting) Enabled(ctx context.Context, level slog.Level) bool {
	return h.to.Enabled(ctx, level)
}

func (h redacting) Handle(ctx context.Context, r slog.Record) error {
	clean := slog.NewRecord(r.Time, r.Level, redact.Text(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		clean.AddAttrs(cleanAttr(a))
		return true
	})
	return h.to.Handle(ctx, clean)
}

func (h redacting) WithAttrs(attrs []slog.Attr) slog.Handler {
	return redacting{h.to.WithAttrs(cleanAttrs(attrs))}
}

func (h redacting) WithGroup(name string) slog.Handler { return redacting{h.to.WithGroup(name)} }

func cleanAttrs(attrs []slog.Attr) []slog.Attr {
	clean := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		clean[i] = cleanAttr(a)
	}
	return clean
}

func cleanAttr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		v = slog.StringValue(redact.Text(v.String()))
	case slog.KindGroup:
		v = slog.GroupValue(cleanAttrs(v.Group())...)
	case slog.KindAny:
		v = cleanAny(v)
	}
	return slog.Attr{Key: a.Key, Value: v}
}

// cleanAny leaves a value as it is unless its text has a credential in it, or its JSON: fmt prints a
// pointer inside of a value by its address, and a handler of JSON follows it.
func cleanAny(v slog.Value) slog.Value {
	var text string
	switch of := v.Any().(type) {
	case []byte:
		text = string(of)
	case json.RawMessage:
		text = string(of)
	default:
		text = fmt.Sprintf("%+v", of)
	}
	for _, seen := range []string{text, jsonText(v.Any())} {
		if clean := redact.Text(seen); clean != seen {
			return slog.StringValue(clean)
		}
	}
	return v
}

// jsonText is v as a handler of JSON writes it, "" when it has none.
func jsonText(v any) (text string) {
	defer func() {
		if recover() != nil { // a MarshalJSON of the author's: the journal must not end his handler
			text = ""
		}
	}()
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}
