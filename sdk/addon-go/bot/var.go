package bot

import (
	"encoding/json"

	"github.com/Miroshka000/mikan/sdk/addon-go/events"
)

// Var is a variable of a notice's text: words the panel has put together, or an amount, which the
// bot writes out in its own way.
type Var struct {
	Text  string
	Money *events.Money // nil for words
}

// UnmarshalJSON takes a string or an amount. Anything a later panel may send is kept in Text as
// JSON: one unknown variable must not lose the notice.
func (v *Var) UnmarshalJSON(raw []byte) error {
	*v = Var{}
	if json.Unmarshal(raw, &v.Text) == nil {
		return nil
	}
	var money struct {
		events.Money
		Currency *string `json:"currency"`
	}
	if json.Unmarshal(raw, &money) == nil && money.Currency != nil {
		money.Money.Currency = *money.Currency
		v.Money = &money.Money
		return nil
	}
	v.Text = string(raw)
	return nil
}
