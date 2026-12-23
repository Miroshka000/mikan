package redact

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestSecretIsNeverPrinted(t *testing.T) {
	const value = "mat_Qv8secret"
	s := NewSecret(value)
	holder := struct{ Token Secret }{s}
	type client struct{ token Secret }
	hidden := struct {
		inner client
		outer *client
	}{client{s}, &client{s}}
	var out bytes.Buffer
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		fmt.Fprintf(&out, verb+" "+verb+"\n", s, holder)
		fmt.Fprintf(&out, verb+" "+verb+" "+verb+"\n", &s, hidden, hidden.outer)
	}
	slog.New(slog.NewTextHandler(&out, nil)).Info("x", "token", s, "holder", holder)
	slog.New(slog.NewJSONHandler(&out, nil)).Info("x", "token", s, "holder", holder)
	if err := json.NewEncoder(&out).Encode(holder); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Contains(got, "Qv8") || strings.Contains(got, fmt.Sprintf("%x", value)) {
		t.Errorf("the secret is printed:\n%s", got)
	}
	if s.Reveal() != value || !s.Is(NewSecret(value)) || s.Is(Secret{}) || (Secret{}).Reveal() != "" {
		t.Error("the value of a secret is lost")
	}
}

func TestTextDropsTokens(t *testing.T) {
	got := Text(`proxy http://mbt_a-B_9@10.0.0.1: "mab_Xk2" mat_Qv8, the rest stays`)
	if want := `proxy http://[redacted]@10.0.0.1: "[redacted]" [redacted], the rest stays`; got != want {
		t.Errorf("got %s", got)
	}
}
