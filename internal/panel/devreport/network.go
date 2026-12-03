package devreport

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// The bounds of a Network, as device_reports checks them (migration 0091).
const (
	maxOperator = 32 // runes of Network.Operator
	maxName     = 48 // runes of Network.Name
)

var (
	countryCode = regexp.MustCompile(`^[A-Z]{2}$`)               // ISO 3166-1 alpha-2
	regionCode  = regexp.MustCompile(`^[A-Z]{2}-[A-Z0-9]{1,3}$`) // ISO 3166-2
)

// NormalizeNetwork makes a Network of what an app reported: whatever does not read as the
// field says is unknown (""), never an error, so a report keeps its checks. What it makes
// always passes the checks of device_reports.
//
// The operator is told by its MCC-MNC, else by its autonomous system, else by its name.
// The name the admin reads is the app's whichever told it. An operator told by nothing
// leaves the whole network unknown, its place too: the reports of unknown operators share
// their rows, so that neither one app's name labels them all nor a run of made-up places
// fills the node's view (such a report holds its subscription to no network, see Lock).
func NormalizeNetwork(raw RawNetwork) Network {
	name := cleanName(raw.Operator)
	n := Network{Operator: operatorKey(raw, name)}
	if n.Operator == "" {
		return n
	}
	n.Name, n.Country, n.Region = cutRunes(name, maxName), countryOf(raw.Country), regionOf(raw.Region)
	if n.Region != "" {
		switch {
		case n.Country == "":
			n.Country = n.Region[:2]
		case n.Country != n.Region[:2]:
			n.Region = "" // a place the app's own country contradicts
		}
	}
	return n
}

// operatorKey is Network.Operator: "250-01", "AS8359", or the words of the operator's name
// (nameKey); "" when none of them reads.
func operatorKey(raw RawNetwork, name string) string {
	mcc, mnc := strings.TrimSpace(raw.MCC), strings.TrimSpace(raw.MNC)
	if digits(mcc, 3, 3) && digits(mnc, 2, 3) {
		return mcc + "-" + mnc
	}
	if publicASN(raw.ASN) {
		return "AS" + strconv.FormatInt(raw.ASN, 10)
	}
	return nameKey(name)
}

// digits: s is from least to most ASCII digits.
func digits(s string, least, most int) bool {
	if len(s) < least || len(s) > most {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// publicASN: asn is an autonomous system of the internet, not one set aside for
// documentation or private use, AS_TRANS or a reserved one: those tell no operator apart.
func publicASN(asn int64) bool {
	switch {
	case asn <= 0 || asn > math.MaxUint32:
		return false
	case asn == 23456: // AS_TRANS
		return false
	case asn >= 64496 && asn <= 131071: // documentation, private use, reserved
		return false
	case asn >= 4200000000: // private use, and the last one reserved
		return false
	}
	return true
}

// cleanName is an operator's name as the admin reads it: the control and format runes (Cc,
// Cf) dropped, as they are invisible or turn the text around; each run of white space one
// space, none at the ends. It is not cut: nameKey reads the whole of it.
func cleanName(s string) string {
	var b strings.Builder
	gap := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r): // before Cc: a newline or a tab parts words
			gap = b.Len() > 0
		case unicode.In(r, unicode.Cc, unicode.Cf):
		default:
			if gap {
				b.WriteByte(' ')
				gap = false
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

// nameKey is an operator told by its name: the name in lower case, every rune but a letter
// or a digit a space, the spaces collapsed and trimmed, cut to maxOperator runes. "" when the
// name has no letter or digit.
func nameKey(name string) string {
	var b strings.Builder
	runes, gap := 0, false
	for _, r := range name {
		r = unicode.ToLower(r)
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			gap = runes > 0
			continue
		}
		if gap {
			if runes+1 >= maxOperator {
				break // the space would end the key: trimmed
			}
			b.WriteByte(' ')
			runes++
			gap = false
		}
		if runes == maxOperator {
			break
		}
		b.WriteRune(r)
		runes++
	}
	return b.String()
}

// cutRunes is s cut to at most limit runes, with no space left at its end.
func cutRunes(s string, limit int) string {
	n := 0
	for i := range s {
		if n == limit {
			return strings.TrimRight(s[:i], " ")
		}
		n++
	}
	return s
}

// countryOf is s as an ISO 3166-1 alpha-2 code in upper case; "" when it is none.
func countryOf(s string) string {
	s = upperASCII(strings.TrimSpace(s))
	if !countryCode.MatchString(s) {
		return ""
	}
	return s
}

// regionOf is s as an ISO 3166-2 code in upper case, "RU-MOW"; "" when it is none.
func regionOf(s string) string {
	s = upperASCII(strings.TrimSpace(s))
	if !regionCode.MatchString(s) {
		return ""
	}
	return s
}

// upperASCII upper-cases the ASCII letters of s alone: strings.ToUpper would make an "S" of
// an "ſ" and pass it as a code.
func upperASCII(s string) string {
	return strings.Map(func(r rune) rune {
		if 'a' <= r && r <= 'z' {
			return r - 'a' + 'A'
		}
		return r
	}, s)
}
