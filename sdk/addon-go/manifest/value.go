package manifest

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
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
	x, err := floatOf(n)
	if err != nil || math.Abs(x) >= maxExactInt && !strings.ContainsAny(n.String(), ".eE") {
		return n.String()
	}
	return floatKey(x)
}

// floatOf reads a number as the host reads it. json.Number.Float64 keeps five digits of an
// exponent, and 1 with ten thousand zeros and e-100000 comes out of it as 1, not 0.
func floatOf(n json.Number) (float64, error) {
	var x float64
	err := addontrust.DecodeStrict([]byte(n), len(n), &x)
	return x, err
}

// exactNumbers writes anew, in v itself, the numbers encoding/json would read into a float64 as
// another value than floatOf does, and returns v.
func exactNumbers(v any) any {
	switch v := v.(type) {
	case map[string]any:
		for key, item := range v {
			v[key] = exactNumbers(item)
		}
	case []any:
		for i, item := range v {
			v[i] = exactNumbers(item)
		}
	case json.Number:
		x, err := floatOf(v)
		if read, _ := v.Float64(); err == nil && read != x {
			return json.Number(floatKey(x))
		}
	}
	return v
}

func floatKey(x float64) string {
	if x == 0 {
		return "0" // -0 is 0
	}
	return strconv.FormatFloat(x, 'f', -1, 64)
}
