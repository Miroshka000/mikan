package geo

import (
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"

	"github.com/oschwald/maxminddb-golang"
)

// geoip.metadb is a MaxMind DB; its type says how a network names its codes, as the core
// reads them (component/mmdb): MetaCubeX's a code or a list of codes, sing-box's a code,
// MaxMind's own a country by its ISO code. Codes are compared in lower case.
const (
	dbMeta = "Meta-geoip0"
	dbSing = "sing-geoip"
)

// ipDB is an open geoip base, its file mapped.
type ipDB struct{ r *maxminddb.Reader }

// openIPs opens the file and reads every code its networks have: a base with none is no
// base the rules can use.
func (b *base) openIPs() error {
	r, err := maxminddb.Open(b.path)
	if err != nil {
		return errFormat
	}
	db := &ipDB{r: r}
	codes, err := db.allCodes()
	if err != nil || len(codes) == 0 {
		return errors.Join(errFormat, r.Close())
	}
	b.ip, b.codes = db, codes
	for c := range codes {
		b.names = append(b.names, c)
	}
	slices.Sort(b.names)
	return nil
}

// codes decodes a network's record, which decode reads, as the base's type has it.
func (d *ipDB) codes(decode func(any) error) ([]string, error) {
	switch d.r.Metadata.DatabaseType {
	case dbSing:
		var code string
		err := decode(&code)
		return lowerCodes(code), err
	case dbMeta:
		var rec any
		err := decode(&rec)
		if list, ok := rec.([]any); ok {
			var out []string
			for _, c := range list {
				s, _ := c.(string)
				out = append(out, lowerCodes(s)...)
			}
			return out, err
		}
		s, _ := rec.(string)
		return lowerCodes(s), err
	}
	var rec struct {
		Country struct {
			IsoCode string `maxminddb:"iso_code"`
		} `maxminddb:"country"`
	}
	err := decode(&rec)
	return lowerCodes(rec.Country.IsoCode), err
}

func lowerCodes(c string) []string {
	if c == "" {
		return nil
	}
	return []string{strings.ToLower(c)}
}

// allCodes are the codes of every network of the base.
func (d *ipDB) allCodes() (map[string]bool, error) {
	codes := map[string]bool{}
	nets := d.r.Networks(maxminddb.SkipAliasedNetworks)
	for nets.Next() {
		cs, err := d.codes(func(v any) error {
			_, err := nets.Network(v)
			return err
		})
		if err != nil {
			return nil, err
		}
		for _, c := range cs {
			codes[c] = true
		}
	}
	return codes, nets.Err()
}

// codesOf are the codes of ip; none when the base has no network of it, an IPv6 address in a
// base of IPv4 alone among them.
func (d *ipDB) codesOf(ip netip.Addr) []string {
	if d == nil || !ip.IsValid() {
		return nil
	}
	cs, err := d.codes(func(v any) error { return d.r.Lookup(net.IP(ip.Unmap().AsSlice()), v) })
	if err != nil {
		return nil
	}
	return cs
}
