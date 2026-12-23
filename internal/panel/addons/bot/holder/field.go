package holder

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// fieldName is the field the panel adds to an update.
const fieldName = "mikan"

// mikanField is what it holds (mikan_field of bot_methods.yaml).
type mikanField struct {
	Account     string          `json:"account"`
	Interaction string          `json:"interaction"`
	Link        json.RawMessage `json:"link,omitempty"`
}

var errNoObject = errors.New("holder: an update is no JSON object")

// withMikan is update with the field of the panel's. One that came in it goes, in any case of its
// letters: a reader that takes names so would not know whose it is. The rest stays byte for byte.
func withMikan(update []byte, field mikanField) (json.RawMessage, error) {
	added, err := json.Marshal(field)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(update))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errNoObject
	}
	out := append(make([]byte, 0, len(update)+len(added)+len(fieldName)+4), '{')
	for dec.More() {
		from := dec.InputOffset()
		name, err := dec.Token()
		if err != nil {
			return nil, errNoObject
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, errNoObject
		}
		if s, ok := name.(string); ok && strings.EqualFold(s, fieldName) {
			continue
		}
		out = append(out, bytes.TrimLeft(update[from:dec.InputOffset()], " \t\r\n,")...)
		out = append(out, ',')
	}
	out = append(out, `"`+fieldName+`":`...)
	return append(append(out, added...), '}'), nil
}
