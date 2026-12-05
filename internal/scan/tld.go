package scan

import "strings"

// A site under a country's own zone, shown by a server in another country, stands out: few
// open a .ru site from a server next to it in Amsterdam, and whoever reads the name of the
// site and knows where the address is sees that they do not belong together. The zones here
// are the ones a Russian neighborhood is full of: Russia's (.ru, .рф, .su) and Belarus's
// (.by). On a Russian node all of them are at home, as is .by on a Belarusian one.
var countryZones = map[string]string{"ru": "RU", "su": "RU", "рф": "RU", "xn--p1ai": "RU", "by": "BY"}

// ForeignZone says whether name is under one of countryZones that a server in country (ISO
// 3166-1 alpha-2) would show from abroad: not on a node in Russia, nor on one in the zone's
// own country. An unknown country ("") filters nothing: a node whose country nobody said may
// well be a Russian one.
func ForeignZone(name, country string) bool {
	country = strings.ToUpper(strings.TrimSpace(country))
	if country == "" || country == "RU" {
		return false
	}
	name = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
	owner, ok := countryZones[name[strings.LastIndexByte(name, '.')+1:]]
	return ok && owner != country
}

// LocalSites are the results a node in country may show: those under no foreign zone
// (ForeignZone), in their order.
func LocalSites(results []Result, country string) []Result {
	out := make([]Result, 0, len(results))
	for _, r := range results {
		if !ForeignZone(r.SNI, country) {
			out = append(out, r)
		}
	}
	return out
}
