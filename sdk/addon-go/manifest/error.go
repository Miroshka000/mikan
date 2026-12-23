package manifest

import (
	"errors"
	"strconv"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

// The codes of an Error, each a code of errors.yaml.
const (
	// CodeInvalid is a manifest that breaks a rule of the file, of its schema or of this package:
	// no panel takes it.
	CodeInvalid = "manifest_invalid"
	// CodePanelOutdated is a manifest for a newer panel: its lower bound of the addon API is above
	// the version this package knows, or it makes a contribution this package does not know and
	// does not mark it optional.
	CodePanelOutdated = "panel_outdated"
	// CodeSignature is a manifest without publisher, so without a signature, whose ref is not
	// local/<name>.
	CodeSignature = "manifest_signature"
)

// Error is a manifest Parse refused.
type Error struct {
	// Code is what the panel answers the install with.
	Code string
	// Pointer is the JSON pointer (RFC 6901) of the field at fault, also of one that is missing,
	// such as /permissions/2/limits; "" is the file as a whole.
	Pointer string
	// Feature is what the panel lacks, under CodePanelOutdated alone: "addon-api 3.4", or the
	// contribution, such as contributes.widgets.
	Feature string
	// Reason says what is wrong, for the addon's author.
	Reason string
}

// Error quotes the pointer: its keys come from the file and may hold line breaks or bidi
// controls, which must not reach a log as they are.
func (e *Error) Error() string {
	if e.Pointer == "" {
		return "manifest: " + e.Reason
	}
	return "manifest: at " + strconv.Quote(e.Pointer) + ": " + e.Reason
}

// A key of the file may be as long as the file: a refusal carries the first textMax bytes of a
// text with one in it, which tell the place, and textCut after them.
const (
	textMax = 1024
	textCut = "…"
)

func clip(s string) string {
	if len(s) <= textMax {
		return s
	}
	end := textMax
	for !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + textCut
}

// invalid refuses the manifest for the field at the pointer.
func invalid(pointer, reason string) *Error {
	return &Error{Code: CodeInvalid, Pointer: clip(pointer), Reason: clip(reason)}
}

// outdated refuses the manifest for what a newer panel has.
func outdated(pointer, feature, reason string) *Error {
	return &Error{Code: CodePanelOutdated, Pointer: clip(pointer), Feature: feature, Reason: reason}
}

// refuseSyntax is the refusal of a file that addontrust.DecodeStrict refused.
func refuseSyntax(err error) error {
	var de *addontrust.DecodeError
	if errors.As(err, &de) {
		return invalid(de.Pointer, de.Reason)
	}
	return err
}
