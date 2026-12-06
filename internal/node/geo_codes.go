package node

import (
	"errors"
	"strings"

	"github.com/oschwald/maxminddb-golang"
)

// The types of a geoip base the core tells apart (component/mmdb); any other is read as
// MaxMind's own, a country by its ISO code.
const (
	geoipSing = "sing-geoip"  // a network's code
	geoipMeta = "Meta-geoip0" // a network's code or codes
)

var errGeoIP = errors.New("not a MaxMind DB")

// geoipCodes reads the codes of every network of the geoip base at path as the core reads them
// (component/mmdb): a sing-geoip or Meta-geoip0 base's as they are written, a MaxMind base's
// country in lower case. The core matches a rule's code (lower case) against these: a code the
// base has not matches nothing. A base with no code is refused.
func geoipCodes(path string) (map[string]bool, error) {
	r, err := maxminddb.Open(path)
	if err != nil {
		return nil, errGeoIP
	}
	defer r.Close()
	read := geoipRecord(r.Metadata.DatabaseType)
	codes := map[string]bool{}
	nets := r.Networks(maxminddb.SkipAliasedNetworks)
	for nets.Next() {
		cs, err := read(nets)
		if err != nil {
			return nil, errGeoIP
		}
		for _, c := range cs {
			codes[c] = true
		}
	}
	if nets.Err() != nil || len(codes) == 0 {
		return nil, errGeoIP
	}
	return codes, nil
}

// geoipRecord reads the codes of a network of a base of type dbType.
func geoipRecord(dbType string) func(*maxminddb.Networks) ([]string, error) {
	switch dbType {
	case geoipSing:
		return func(n *maxminddb.Networks) ([]string, error) {
			var code string
			_, err := n.Network(&code)
			return nonEmpty(code), err
		}
	case geoipMeta:
		return func(n *maxminddb.Networks) ([]string, error) {
			var rec any
			_, err := n.Network(&rec)
			switch rec := rec.(type) {
			case string:
				return nonEmpty(rec), err
			case []any:
				var out []string
				for _, c := range rec {
					s, _ := c.(string)
					out = append(out, nonEmpty(s)...)
				}
				return out, err
			}
			return nil, err
		}
	}
	return func(n *maxminddb.Networks) ([]string, error) {
		var rec struct {
			Country struct {
				IsoCode string `maxminddb:"iso_code"`
			} `maxminddb:"country"`
		}
		_, err := n.Network(&rec)
		return nonEmpty(strings.ToLower(rec.Country.IsoCode)), err
	}
}
