package spec

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// FormOf is the form of a manifest for the admin's page: settings as the file has it, the fields
// in the author's order, but for the words and the patterns. Each title and description is
// CleanText's. A pattern is left out: it is the syntax of RE2, which a browser's RegExp reads
// otherwise, refuses or, for a pattern that is quick here, backtracks over for minutes. The
// server alone matches it (manifest.Settings.Check). nil stands for an addon without a
// form.
func FormOf(s *manifest.Settings) (json.RawMessage, error) {
	if s == nil {
		return nil, nil
	}
	form, err := cleanField(s.Raw)
	if err != nil {
		return nil, fmt.Errorf("the settings of a manifest: %w", err)
	}
	return form, nil
}

// SecretWords are the words of the field of a secret, each CleanText's as those of the form are.
func SecretWords(s manifest.Secret) (title, description manifest.Text) {
	return CleanText(s.Title, titleMax), CleanText(s.Description, helpMax)
}

// cleanField cleans the words of a field of the form, those of the fields in it included, and of
// the form itself, which has none of its own. A value the author wrote, a default or one of an
// enum, stays as it is: the addon gets it back.
func cleanField(field json.RawMessage) (json.RawMessage, error) {
	return rewriteMembers(field, func(key string, value json.RawMessage) (json.RawMessage, error) {
		switch key {
		case "title":
			return cleanWords(value, titleMax)
		case "description":
			return cleanWords(value, helpMax)
		case "pattern":
			return nil, nil
		case "items":
			return cleanField(value)
		case "properties":
			return rewriteMembers(value, func(_ string, field json.RawMessage) (json.RawMessage, error) { return cleanField(field) })
		}
		return value, nil
	})
}

func cleanWords(raw json.RawMessage, limit int) (json.RawMessage, error) {
	var t manifest.Text
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, err
	}
	return json.Marshal(CleanText(t, limit))
}

// rewriteMembers is the object with the value of each member as rewrite gives it, without those
// it gives nil for. The members stay in their order, which a map would lose.
func rewriteMembers(object json.RawMessage, rewrite func(key string, value json.RawMessage) (json.RawMessage, error)) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(object))
	if brace, err := dec.Token(); err != nil {
		return nil, err
	} else if brace != json.Delim('{') {
		return nil, errors.New("want an object")
	}
	out := []byte{'{'}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := token.(string) // what stands before a colon is one
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		if value, err = rewrite(key, value); err != nil {
			return nil, err
		}
		if value == nil {
			continue
		}
		name, err := json.Marshal(key)
		if err != nil {
			return nil, err
		}
		if len(out) > 1 {
			out = append(out, ',')
		}
		out = append(append(append(out, name...), ':'), value...)
	}
	return append(out, '}'), nil
}
