package subqr

import (
	"bytes"
	"errors"
	"image/color"
	"image/png"
	"slices"
	"strings"
	"testing"
)

// What the reader below needs of the standard for level M: by version, the error correction
// codewords of a block, the data codewords of each block and the centres of the alignment
// patterns.
var versionsM = map[int]struct {
	ec     int
	blocks []int
	align  []int
}{
	1: {10, []int{16}, nil}, 2: {16, []int{28}, []int{6, 18}}, 3: {26, []int{44}, []int{6, 22}},
	4: {18, []int{32, 32}, []int{6, 26}}, 5: {24, []int{43, 43}, []int{6, 30}}, 6: {16, []int{27, 27, 27, 27}, []int{6, 34}},
	7: {18, []int{31, 31, 31, 31}, []int{6, 22, 38}}, 8: {22, []int{38, 38, 39, 39}, []int{6, 24, 42}},
	9: {22, []int{36, 36, 36, 37, 37}, []int{6, 26, 46}}, 10: {26, []int{43, 43, 43, 43, 44}, []int{6, 28, 50}},
}

// masks are the eight masks of the standard, by row and column.
var masks = []func(i, j int) bool{
	func(i, j int) bool { return (i+j)%2 == 0 },
	func(i, _ int) bool { return i%2 == 0 },
	func(_, j int) bool { return j%3 == 0 },
	func(i, j int) bool { return (i+j)%3 == 0 },
	func(i, j int) bool { return (i/2+j/3)%2 == 0 },
	func(i, j int) bool { return i*j%2+i*j%3 == 0 },
	func(i, j int) bool { return (i*j%2+i*j%3)%2 == 0 },
	func(i, j int) bool { return ((i+j)%2+i*j%3)%2 == 0 },
}

// modules reads the code's modules off the picture, by row and column, and checks its margin.
func modules(t *testing.T, raw []byte) [][]bool {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	side := img.Bounds().Dx()
	if side != img.Bounds().Dy() || side%modulePixels != 0 {
		t.Fatalf("the picture is %v", img.Bounds())
	}
	n := side / modulePixels
	all := make([][]bool, n)
	for y := range all {
		all[y] = make([]bool, n)
		for x := range all[y] {
			dark := color.GrayModel.Convert(img.At(x*modulePixels, y*modulePixels)).(color.Gray).Y < 128
			last := color.GrayModel.Convert(img.At((x+1)*modulePixels-1, (y+1)*modulePixels-1)).(color.Gray).Y < 128
			if dark != last {
				t.Fatalf("module %d,%d is of two colours", x, y)
			}
			if dark && (x < 4 || y < 4 || x >= n-4 || y >= n-4) {
				t.Fatalf("the margin is dark at %d,%d", x, y)
			}
			all[y][x] = dark
		}
	}
	out := all[4 : n-4]
	for y := range out {
		out[y] = out[y][4 : n-4]
	}
	return out
}

// reserved says whether the module holds a pattern of the code and no data.
func reserved(version, dim, row, col int, align []int) bool {
	near := func(a, b int) bool { return a-b <= 2 && b-a <= 2 }
	switch {
	case row < 9 && col < 9, row < 9 && col >= dim-8, row >= dim-8 && col < 9, row == 6, col == 6:
		return true
	case version >= 7 && (row < 6 && col >= dim-11 || col < 6 && row >= dim-11):
		return true
	}
	for _, y := range align {
		for _, x := range align {
			corner := y == 6 && x == 6 || y == 6 && x == dim-7 || y == dim-7 && x == 6
			if !corner && near(row, y) && near(col, x) {
				return true
			}
		}
	}
	return false
}

// formatMask reads the mask off the format bits and checks the level is M.
func formatMask(t *testing.T, m [][]bool) int {
	t.Helper()
	format := 0
	for _, at := range [][2]int{{8, 0}, {8, 1}, {8, 2}, {8, 3}, {8, 4}, {8, 5}, {8, 7}, {8, 8}, {7, 8}, {5, 8}, {4, 8}, {3, 8}, {2, 8}, {1, 8}, {0, 8}} {
		format <<= 1
		if m[at[0]][at[1]] {
			format |= 1
		}
	}
	format ^= 0x5412
	if format>>13 != 0 {
		t.Fatalf("format %015b is not of level M", format)
	}
	return format >> 10 & 7
}

// codewords reads the bytes of the code in the order they stand in it.
func codewords(t *testing.T, m [][]bool, version int) []byte {
	t.Helper()
	dim, mask := len(m), masks[formatMask(t, m)]
	var bits []bool
	up := true
	for right := dim - 1; right > 0; right -= 2 {
		if right == 6 {
			right--
		}
		for i := range dim {
			row := i
			if up {
				row = dim - 1 - i
			}
			for _, col := range []int{right, right - 1} {
				if !reserved(version, dim, row, col, versionsM[version].align) {
					bits = append(bits, m[row][col] != mask(row, col))
				}
			}
		}
		up = !up
	}
	out := make([]byte, len(bits)/8)
	for i := range len(out) * 8 {
		if bits[i] {
			out[i/8] |= 1 << (7 - i%8)
		}
	}
	return out
}

// gf multiplies in the field of the code, GF(256) over 0x11d.
func gf(a, b int) int {
	out := 0
	for ; b > 0; b >>= 1 {
		if b&1 == 1 {
			out ^= a
		}
		if a <<= 1; a > 255 {
			a ^= 0x11d
		}
	}
	return out
}

// checkBlock fails unless the block, its correction codewords at the end, reads without an error.
func checkBlock(t *testing.T, block []byte, ec int) {
	t.Helper()
	root := 1
	for range ec {
		sum := 0
		for _, b := range block {
			sum = gf(sum, root) ^ int(b)
		}
		if sum != 0 {
			t.Fatal("the correction codewords do not fit the data")
		}
		root = gf(root, 2)
	}
}

// read is the text of the code in the picture, read by the standard alone: nothing of the
// library that drew it.
func read(t *testing.T, raw []byte) string {
	t.Helper()
	m := modules(t, raw)
	version := (len(m) - 17) / 4
	v, ok := versionsM[version]
	if !ok {
		t.Fatalf("a code of version %d, which the test does not read", version)
	}
	words := codewords(t, m, version)
	blocks := make([][]byte, len(v.blocks))
	next := 0
	take := func(i int) {
		blocks[i] = append(blocks[i], words[next])
		next++
	}
	for at := range slices.Max(v.blocks) {
		for i, size := range v.blocks {
			if at < size {
				take(i)
			}
		}
	}
	for range v.ec {
		for i := range v.blocks {
			take(i)
		}
	}
	var data []byte
	for i, b := range blocks {
		checkBlock(t, b, v.ec)
		data = append(data, b[:v.blocks[i]]...)
	}
	return byteSegment(t, data, version)
}

// byteSegment is the text of the data's first segment, which must be of bytes.
func byteSegment(t *testing.T, data []byte, version int) string {
	t.Helper()
	at := 0
	bits := func(n int) int {
		out := 0
		for range n {
			out = out<<1 | int(data[at/8]>>(7-at%8)&1)
			at++
		}
		return out
	}
	if mode := bits(4); mode != 4 {
		t.Fatalf("mode %04b is not bytes", mode)
	}
	size := 8
	if version > 9 {
		size = 16
	}
	out := make([]byte, bits(size))
	for i := range out {
		out[i] = byte(bits(8))
	}
	return string(out)
}

// The picture reads back as the very address, whatever its length: every version the
// subscriptions' addresses take.
func TestTheCodeReadsBack(t *testing.T) {
	const token = "AbCdEfGhIjKlMnOpQrStUvWx"
	for _, text := range []string{
		"A1",
		"https://a.io/s/" + token,
		"https://vpn.example.com:2096/sub/" + token,
		"https://" + strings.Repeat("a", 40) + ".example.com:2096/subscriptions/" + token,
		"https://пример.рф/подписка/" + token,
		"https://" + strings.Repeat("a", 60) + "." + strings.Repeat("b", 60) + ".example.com/subscriptions/" + token,
	} {
		raw, err := PNG(text)
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if got := read(t, raw); got != text {
			t.Errorf("read %q, want %q", got, text)
		}
	}
	for n := 1; n <= 213; n += 4 { // 213 bytes is what version 10 holds, the last the reader knows
		text := strings.Repeat("x/", n)[:n]
		raw, err := PNG(text)
		if err != nil {
			t.Fatal(err)
		}
		if got := read(t, raw); got != text {
			t.Fatalf("%d bytes read back as %q", n, got)
		}
	}
}

// A text no code holds is refused without a word of it: it is an address with a token.
func TestTooLongIsRefusedWithoutTheText(t *testing.T) {
	_, err := PNG(strings.Repeat("secret", 1000))
	if !errors.Is(err, ErrTooLong) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("%v", err)
	}
}
