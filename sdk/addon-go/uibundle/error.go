package uibundle

import "errors"

// ErrTooLarge is a body past BodyMax: the panel answers 413 body_too_large rather than
// bundle_invalid, as the body is refused before its archive is.
var ErrTooLarge = errors.New("uibundle: the body is over BodyMax")

// The values of a refusal for a rule the archive as a whole breaks; a missing entry is Entry,
// and any other value is the path of the entry at fault.
const (
	valueFiles = "files" // more than FilesMax files or EntriesMax entries
	valueSize  = "size"  // contents past UnpackedMax or a tar stream past StreamMax
)

// A name of the archive may be a mebibyte long (a GNU long name, a PAX path): a refusal
// carries its first valueMax bytes, which tell the entry, and valueCut after them.
const (
	valueMax = 4 * PathMax
	valueCut = "…"
)

// Error refuses a bundle (bundle_invalid, §8.6). Value is errors[0].value: the path of the
// entry at fault as the archive names it, or the rule the archive as a whole breaks (files,
// size, Entry); "" when no entry is at fault, for a body that is no tar, is cut short or
// broken, or holds more than zeros after the archive's end.
// Reason says what is wrong, for the addon's author.
type Error struct {
	Value  string
	Reason string
}

func (e *Error) Error() string {
	if e.Value == "" {
		return "uibundle: " + e.Reason
	}
	return "uibundle: " + e.Value + ": " + e.Reason
}

// entryRefusal refuses the bundle for the entry the archive names name.
func entryRefusal(name, reason string) *Error {
	if len(name) > valueMax {
		name = name[:valueMax] + valueCut
	}
	return &Error{Value: name, Reason: reason}
}
