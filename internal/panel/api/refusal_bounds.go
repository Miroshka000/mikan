package api

import (
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
)

const (
	// refusalDetailsMax is how many faults of a request an answer names. huma finds every one, and
	// an array past its maxItems does not stop it: a body of a MiB may have half a million.
	refusalDetailsMax = 50
	// refusalTextMax is how much of a text a fault cites, in characters.
	refusalTextMax = 500
)

// boundedDetails are the details of a refusal within what an answer holds, whatever the request was:
// a fault says where it is and quotes a plain value. huma quotes the whole object for each of its
// fields the schema does not know, so the answer to 5500 of them in 60 KB would be 318 MiB.
func boundedDetails(errs []error) []error {
	out := make([]error, min(len(errs), refusalDetailsMax))
	for i := range out {
		out[i] = errs[i]
		if detailer, ok := errs[i].(huma.ErrorDetailer); ok {
			d := detailer.ErrorDetail()
			out[i] = &huma.ErrorDetail{Location: clipText(d.Location), Message: d.Message, Value: citedValue(d.Value)}
		}
	}
	return out
}

// citedValue is v as a refusal quotes it: an object or an array of the request not at all, a long
// text by its beginning.
func citedValue(v any) any {
	switch v := v.(type) {
	case map[string]any, map[any]any, []any:
		return nil
	case string:
		return clipText(v)
	}
	return v
}

func clipText(s string) string {
	if utf8.RuneCountInString(s) <= refusalTextMax {
		return s
	}
	return string([]rune(s)[:refusalTextMax]) + "…"
}
