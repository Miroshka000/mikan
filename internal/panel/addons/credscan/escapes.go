package credscan

import (
	"html"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// escape reads what stands for a character of another text at the beginning of text: the
// character, and how much of text stands for it, nothing when text begins with the character
// itself.
type escape func(text string) (char string, size int)

// escapes are the characters an escape begins with.
var escapes = charsOf("%&\\\x00\r\n")

// next is the first escape of text from from on: where it begins, how long it is and the
// character it stands for. With none left it is the end of text, of no length.
func (by escape) next(text string, from int) (at, size int, char string) {
	for at = from; at < len(text); at++ {
		if !escapes[text[at]] {
			continue
		}
		if char, size = by(text[at:]); size > 0 {
			return at, size, char
		}
	}
	return at, 0, ""
}

// anyEscape is each of the escapes of a character. A NUL stands for nothing: UTF-16 has one
// beside each character of ASCII.
func anyEscape(text string) (char string, size int) {
	switch text[0] {
	case '%':
		return percentEscape(text)
	case '\\':
		return backslashEscape(text)
	case '&':
		return htmlEscape(text)
	case 0:
		return "", 1
	}
	return "", 0
}

// lineBreak is the end of a line, which stands for nothing in what is only broken into lines.
func lineBreak(text string) (char string, size int) {
	if text[0] == '\n' || text[0] == '\r' {
		return "", 1
	}
	return "", 0
}

// percentEscape is %XX, a byte of an address written inside another. What is no %XX, a lone "%"
// say, stands for itself.
func percentEscape(text string) (char string, size int) {
	if text[0] != '%' {
		return "", 0
	}
	b, ok := hexNumber(text[1:], 2)
	if !ok {
		return "", 0
	}
	return string([]byte{byte(b)}), 3
}

// escapedLetters are JSON's escapes of a letter, and controls what they stand for.
const (
	escapedLetters = "bfnrt"
	controls       = "\b\f\n\r\t"
)

// backslashEscape is an escape of JSON, or a backslash before any mark that is no letter, as
// Markdown for Telegram has it before each "_" and "." and most languages before a quote.
func backslashEscape(text string) (char string, size int) {
	if len(text) < 2 || text[0] != '\\' {
		return "", 0
	}
	c := text[1]
	if c == 'u' {
		return unicodeEscape(text)
	}
	if i := strings.IndexByte(escapedLetters, c); i >= 0 {
		return controls[i : i+1], 2
	}
	if c > ' ' && c < 0x7f && !base62[c] {
		return text[1:2], 2
	}
	return "", 0
}

// unicodeEscape is \uXXXX, or two of them for a character past the first 65536. A half of such a
// pair alone is read as encoding/json reads it, as the replacement character.
func unicodeEscape(text string) (char string, size int) {
	unit, ok := hexNumber(text[2:], 4)
	if !ok {
		return "", 0
	}
	if utf16.IsSurrogate(unit) && strings.HasPrefix(text[6:], `\u`) {
		if low, isUnit := hexNumber(text[8:], 4); isUnit {
			if pair := utf16.DecodeRune(unit, low); pair != utf8.RuneError {
				return string(pair), 12
			}
		}
	}
	return string(unit), 6
}

// maxHTMLEscape is the longest character reference there is.
const maxHTMLEscape = len("&CounterClockwiseContourIntegral;")

// htmlEscape is a character reference of HTML: &amp;, &#95; or &#x5f;.
func htmlEscape(text string) (char string, size int) {
	if text[0] != '&' {
		return "", 0
	}
	end := strings.IndexByte(text[:min(len(text), maxHTMLEscape)], ';') + 1
	if strings.LastIndexByte(text[:end], '&') > 0 {
		return "", 0 // the reference begins further on
	}
	if char = html.UnescapeString(text[:end]); char == text[:end] {
		return "", 0
	}
	return char, end
}

// hexNumber is the number the first n hexadecimal digits of text write; ok is false when they
// are fewer.
func hexNumber(text string, n int) (number rune, ok bool) {
	if hexDigits.lead(text, n) < n {
		return 0, false
	}
	for i := range n {
		number = number<<4 | hexValue(text[i])
	}
	return number, true
}

// hexValue is the value of a hexadecimal digit.
func hexValue(digit byte) rune {
	switch {
	case digit <= '9':
		return rune(digit - '0')
	case digit <= 'F':
		return rune(digit-'A') + 10
	}
	return rune(digit-'a') + 10
}
