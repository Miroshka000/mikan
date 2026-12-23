package addonspec

import (
	"math"
	"strconv"
	"testing"
)

func TestParseSize(t *testing.T) {
	for in, want := range map[string]Size{
		"0B":     {N: 0, Unit: "B"},
		"1MiB":   {N: 1, Unit: "MiB"},
		"16MiB":  {N: 16, Unit: "MiB"},
		"64KiB":  {N: 64, Unit: "KiB"},
		"100TiB": {N: 100, Unit: "TiB"},
	} {
		got, err := ParseSize(in)
		if err != nil || got != want {
			t.Errorf("ParseSize(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "16", "MiB", "16 MiB", "16mib", "1.5MiB", "-1MiB", "16MB",
		strconv.FormatInt(math.MaxInt64>>40+1, 10) + "TiB", "99999999999999999999B"} {
		if got, err := ParseSize(in); err == nil {
			t.Errorf("ParseSize(%q) = %+v, want an error", in, got)
		}
	}
}

func TestSizeBytes(t *testing.T) {
	for in, want := range map[string]int64{
		"7B":     7,
		"64KiB":  64 << 10,
		"16MiB":  16 << 20,
		"2GiB":   2 << 30,
		"100TiB": 100 << 40,
		strconv.FormatInt(math.MaxInt64>>40, 10) + "TiB": math.MaxInt64 >> 40 << 40,
	} {
		s, err := ParseSize(in)
		if err != nil {
			t.Fatalf("ParseSize(%q): %v", in, err)
		}
		if got := s.Bytes(); got != want {
			t.Errorf("%s: %d bytes, want %d", in, got, want)
		}
	}
}
