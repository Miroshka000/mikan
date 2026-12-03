package devreport

import (
	"regexp"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// The checks of device_reports (migration 0091), written out again: a Network that fails
// them fails the report's write.
var (
	wantCountry = regexp.MustCompile(`^[A-Z]{2}$`)
	wantRegion  = regexp.MustCompile(`^[A-Z]{2}-[A-Z0-9]{1,3}$`)
	// An operator's key: MCC-MNC, an autonomous system, or the lower-case words of a name.
	wantOperator = regexp.MustCompile(`^(?:[0-9]{3}-[0-9]{2,3}|AS[1-9][0-9]*|[\pL\pN]+(?: [\pL\pN]+)*)$`)
)

// checkNetwork fails t when n would not pass the checks of device_reports, or is not a
// network NormalizeNetwork makes.
func checkNetwork(t *testing.T, n Network) {
	t.Helper()
	switch {
	case !utf8.ValidString(n.Operator) || utf8.RuneCountInString(n.Operator) > 32:
		t.Errorf("operator %q: longer than 32 runes", n.Operator)
	case n.Operator != "" && !wantOperator.MatchString(n.Operator):
		t.Errorf("operator %q: no key", n.Operator)
	case n.Operator != "" && !strings.HasPrefix(n.Operator, "AS") && strings.ToLower(n.Operator) != n.Operator:
		t.Errorf("operator %q: not in lower case", n.Operator)
	}
	switch {
	case !utf8.ValidString(n.Name) || utf8.RuneCountInString(n.Name) > 48:
		t.Errorf("name %q: longer than 48 runes", n.Name)
	case strings.TrimSpace(n.Name) != n.Name || strings.Contains(n.Name, "  "):
		t.Errorf("name %q: spaces left", n.Name)
	case strings.IndexFunc(n.Name, func(r rune) bool { return unicode.In(r, unicode.Cc, unicode.Cf) }) >= 0:
		t.Errorf("name %q: control or format runes left", n.Name)
	case n.Operator == "" && n.Name != "":
		t.Errorf("name %q of no operator", n.Name)
	}
	if n.Operator == "" && (n.Country != "" || n.Region != "") {
		t.Errorf("place %q %q of no operator", n.Country, n.Region)
	}
	if n.Country != "" && !wantCountry.MatchString(n.Country) {
		t.Errorf("country %q", n.Country)
	}
	if n.Region != "" && (!wantRegion.MatchString(n.Region) || n.Region[:2] != n.Country) {
		t.Errorf("region %q of country %q", n.Region, n.Country)
	}
}

func TestNormalizeNetwork(t *testing.T) {
	cyrillic := strings.Repeat("Мегафон", 10) // 70 runes, one word
	for _, c := range []struct {
		name string
		raw  RawNetwork
		want Network
	}{
		{"mcc-mnc", RawNetwork{MCC: "250", MNC: "01", Operator: "MTS RUS"}, Network{Operator: "250-01", Name: "MTS RUS"}},
		{"three-digit mnc kept", RawNetwork{MCC: "250", MNC: "001"}, Network{Operator: "250-001"}},
		{"mcc-mnc before asn", RawNetwork{MCC: "250", MNC: "01", ASN: 8359}, Network{Operator: "250-01"}},
		{"spaces around codes", RawNetwork{MCC: " 250 ", MNC: "02\n"}, Network{Operator: "250-02"}},
		{"one-digit mnc", RawNetwork{MCC: "250", MNC: "1", Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"two-digit mcc", RawNetwork{MCC: "25", MNC: "01", Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"four-digit mnc", RawNetwork{MCC: "250", MNC: "0001", Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"letters in mcc", RawNetwork{MCC: "2a0", MNC: "01", Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"fullwidth digits", RawNetwork{MCC: "２５０", MNC: "０１", Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"asn", RawNetwork{ASN: 8359, Operator: "MTS"}, Network{Operator: "AS8359", Name: "MTS"}},
		{"asn 1", RawNetwork{ASN: 1}, Network{Operator: "AS1"}},
		{"asn below as_trans", RawNetwork{ASN: 23455}, Network{Operator: "AS23455"}},
		{"asn before documentation", RawNetwork{ASN: 64495}, Network{Operator: "AS64495"}},
		{"asn past reserved", RawNetwork{ASN: 131072}, Network{Operator: "AS131072"}},
		{"asn before private", RawNetwork{ASN: 4199999999}, Network{Operator: "AS4199999999"}},
		{"asn 0", RawNetwork{ASN: 0, Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"as_trans", RawNetwork{ASN: 23456, Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"documentation asn", RawNetwork{ASN: 64496, Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"private asn", RawNetwork{ASN: 64512, Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"reserved asn", RawNetwork{ASN: 65535, Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"reserved asn range", RawNetwork{ASN: 131071, Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"private 32-bit asn", RawNetwork{ASN: 4200000000, Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"last asn", RawNetwork{ASN: 4294967295, Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"negative asn", RawNetwork{ASN: -1, Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"asn past 32 bits", RawNetwork{ASN: 5000000000, Operator: "MTS"}, Network{Operator: "mts", Name: "MTS"}},
		{"runs of spaces", RawNetwork{Operator: "  MTS   RUS "}, Network{Operator: "mts rus", Name: "MTS RUS"}},
		{"newline and tab", RawNetwork{Operator: "MTS\nRUS\t"}, Network{Operator: "mts rus", Name: "MTS RUS"}},
		{"zero-width space", RawNetwork{Operator: "MTS​RUS"}, Network{Operator: "mtsrus", Name: "MTSRUS"}},
		{"right-to-left override", RawNetwork{Operator: "‮MTS RUS"}, Network{Operator: "mts rus", Name: "MTS RUS"}},
		{"controls", RawNetwork{Operator: "MTS\x00\x1b[31m"}, Network{Operator: "mts 31m", Name: "MTS[31m"}},
		{"emoji", RawNetwork{Operator: "📶 MTS 🇷🇺"}, Network{Operator: "mts", Name: "📶 MTS 🇷🇺"}},
		{"emoji only", RawNetwork{Operator: "📶🇷🇺"}, Network{}},
		{"hyphen", RawNetwork{Operator: "T-Mobile"}, Network{Operator: "t mobile", Name: "T-Mobile"}},
		{"punctuation only", RawNetwork{Operator: " -.- !? "}, Network{}},
		{"punctuation of a known operator", RawNetwork{MCC: "250", MNC: "99", Operator: "--"}, Network{Operator: "250-99", Name: "--"}},
		{"cyrillic", RawNetwork{Operator: "МегаФон"}, Network{Operator: "мегафон", Name: "МегаФон"}},
		{"cyrillic cut", RawNetwork{Operator: cyrillic}, Network{Operator: strings.ToLower(string([]rune(cyrillic)[:32])), Name: string([]rune(cyrillic)[:48])}},
		{"key cut at a word", RawNetwork{Operator: "Abcdefghij Abcdefghij Abcdefghij Abcdefghij"}, Network{Operator: "abcdefghij abcdefghij abcdefghij", Name: "Abcdefghij Abcdefghij Abcdefghij Abcdefghij"}},
		{"key cut before a space", RawNetwork{Operator: strings.Repeat("a", 31) + " b"}, Network{Operator: strings.Repeat("a", 31), Name: strings.Repeat("a", 31) + " b"}},
		{"name cut before a space", RawNetwork{MCC: "250", MNC: "01", Operator: strings.Repeat("Ж", 47) + " Ж"}, Network{Operator: "250-01", Name: strings.Repeat("Ж", 47)}},
		{"country", RawNetwork{ASN: 8359, Country: "ru"}, Network{Operator: "AS8359", Country: "RU"}},
		{"mixed-case country", RawNetwork{ASN: 8359, Country: " Ru "}, Network{Operator: "AS8359", Country: "RU"}},
		{"three-letter country", RawNetwork{ASN: 8359, Country: "RUS"}, Network{Operator: "AS8359"}},
		{"digit in country", RawNetwork{ASN: 8359, Country: "R1"}, Network{Operator: "AS8359"}},
		{"long s", RawNetwork{ASN: 8359, Country: "ſu"}, Network{Operator: "AS8359"}},
		{"region", RawNetwork{ASN: 8359, Country: "RU", Region: "ru-mow"}, Network{Operator: "AS8359", Country: "RU", Region: "RU-MOW"}},
		{"numeric region", RawNetwork{ASN: 8359, Country: "RU", Region: "RU-77"}, Network{Operator: "AS8359", Country: "RU", Region: "RU-77"}},
		{"region without subdivision", RawNetwork{ASN: 8359, Country: "RU", Region: "RU-"}, Network{Operator: "AS8359", Country: "RU"}},
		{"region too long", RawNetwork{ASN: 8359, Country: "RU", Region: "RU-ABCD"}, Network{Operator: "AS8359", Country: "RU"}},
		{"region by name", RawNetwork{ASN: 8359, Country: "RU", Region: "Moscow"}, Network{Operator: "AS8359", Country: "RU"}},
		{"region of another country", RawNetwork{ASN: 8359, Country: "RU", Region: "UA-30"}, Network{Operator: "AS8359", Country: "RU"}},
		{"country from the region", RawNetwork{ASN: 8359, Region: "ru-mow"}, Network{Operator: "AS8359", Country: "RU", Region: "RU-MOW"}},
		{"bad country, region read", RawNetwork{ASN: 8359, Country: "RUS", Region: "RU-MOW"}, Network{Operator: "AS8359", Country: "RU", Region: "RU-MOW"}},
		// The reports of unknown operators share one row: a made-up place is no network of its own.
		{"a place without an operator", RawNetwork{Country: "RU", Region: "RU-MOW"}, Network{}},
		{"a place with an unreadable operator", RawNetwork{MCC: "25", Operator: "📶", Country: "AA", Region: "AA-A01"}, Network{}},
		{"all of it", RawNetwork{MCC: "250", MNC: "01", ASN: 8359, Operator: "MTS RUS", Country: "RU", Region: "RU-MOW"}, Network{Operator: "250-01", Name: "MTS RUS", Country: "RU", Region: "RU-MOW"}},
		{"nothing", RawNetwork{}, Network{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := NormalizeNetwork(c.raw)
			if got != c.want {
				t.Errorf("NormalizeNetwork(%+v) = %+v, want %+v", c.raw, got, c.want)
			}
			checkNetwork(t, got)
		})
	}
}

// Whatever an app sends, the network passes the checks of device_reports.
func FuzzNormalizeNetwork(f *testing.F) {
	f.Add("250", "01", int64(8359), "MTS RUS", "ru", "ru-mow")
	f.Add("", "", int64(0), "  MTS​‮  RUS\n", "", "RU-77")
	f.Add("25", "1", int64(4200000000), "📶 T-Mobile 🇷🇺", "RUS", "Moscow")
	f.Add("", "", int64(-1), strings.Repeat("Ж ", 40), "ua", "RU-MOW")
	f.Add("２５０", "０１", int64(23456), "\x00\xff\xfe", "ſu", "ru-ſ")
	f.Fuzz(func(t *testing.T, mcc, mnc string, asn int64, operator, country, region string) {
		raw := RawNetwork{MCC: mcc, MNC: mnc, ASN: asn, Operator: operator, Country: country, Region: region}
		n := NormalizeNetwork(raw)
		checkNetwork(t, n)
		if again := NormalizeNetwork(raw); again != n {
			t.Errorf("NormalizeNetwork(%+v) = %+v, then %+v", raw, n, again)
		}
	})
}
