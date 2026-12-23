package addonspec

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
)

// Size is a size of the contract such as 16MiB: a whole number of a binary unit. The docs
// show it in its own unit, the code takes its bytes.
type Size struct {
	N    int64
	Unit string // B, KiB, MiB, GiB or TiB
}

// sizeShift is the power of two of each unit of a size.
var sizeShift = map[string]uint{"B": 0, "KiB": 10, "MiB": 20, "GiB": 30, "TiB": 40}

var sizePattern = regexp.MustCompile(`^([0-9]+)(B|KiB|MiB|GiB|TiB)$`)

// ParseSize reads a size such as 16MiB or 100TiB; its bytes fit in an int64.
func ParseSize(s string) (Size, error) {
	m := sizePattern.FindStringSubmatch(s)
	if m == nil {
		return Size{}, fmt.Errorf("size %q: want a whole number and B, KiB, MiB, GiB or TiB", s)
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || n > math.MaxInt64>>sizeShift[m[2]] {
		return Size{}, fmt.Errorf("size %q is out of range", s)
	}
	return Size{N: n, Unit: m[2]}, nil
}

// Bytes is the size in bytes.
func (s Size) Bytes() int64 { return s.N << sizeShift[s.Unit] }
