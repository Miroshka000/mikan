package manifest

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// maxExactInt bounds the integers a float64 holds one by one: 2^53.
const maxExactInt = 1 << 53

// valueKey is one text for the JSON values that are equal (JSON Schema 2020-12, 4.2.2): a
// number by its value, 7 and 7.0 alike, a string apart from the number it spells. It takes a
// number as encoding/json reads it, a json.Number or a float64.
func valueKey(v any) string {
	switch v := v.(type) {
	case string:
		return "s" + v
	case json.Number:
		return "n" + numberKey(v)
	case float64:
		return "n" + floatKey(v)
	}
	// Arrays, objects, booleans and null: the encoding of maps is sorted by key. Values read
	// from JSON always encode.
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("?%v", v)
	}
	return "j" + string(b)
}

// numberKey is floatKey of a number, but the text of an integer too large for a float64 to
// hold exactly: two ids next to each other stay two.
func numberKey(n json.Number) string {
	x, err := n.Float64()
	if err != nil || math.Abs(x) >= maxExactInt && !strings.ContainsAny(n.String(), ".eE") {
		return n.String()
	}
	return floatKey(x)
}

func floatKey(x float64) string {
	if x == 0 {
		return "0" // -0 is 0
	}
	return strconv.FormatFloat(x, 'f', -1, 64)
}
