package tgtext

// Len is the length of s as Telegram counts it, in UTF-16 code units: two for an emoji and for
// anything else past U+FFFF, one for the rest. Entities are laid out in these units.
func Len(s string) int {
	n := 0
	for _, r := range s {
		n += units(r)
	}
	return n
}

func units(r rune) int {
	if r > 0xFFFF {
		return 2
	}
	return 1
}

// byteOffsets has the offset in bytes of every offset of s in UTF-16 units, its end included,
// and -1 for one in the middle of a character.
func byteOffsets(s string) []int {
	at := make([]int, 0, len(s)+1)
	for i, r := range s {
		at = append(at, i)
		if units(r) == 2 {
			at = append(at, -1)
		}
	}
	return append(at, len(s))
}
