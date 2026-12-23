package model

import "encoding/json"

// DecodeTags are the labels a row keeps (users.tags, nodes.tags, inbounds.tags), a JSON array
// as domain.EncodeTags writes it; never nil. A column that does not read has none: labels are
// not worth failing what shows the row.
func DecodeTags(raw string) []string {
	var tags []string
	if err := json.Unmarshal([]byte(raw), &tags); err != nil || tags == nil {
		return []string{}
	}
	return tags
}
