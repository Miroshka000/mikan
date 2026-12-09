package geo

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"

	"mikan/internal/nodeapi"
)

// geosite.dat is v2ray's GeoSiteList, which the core reads: a GeoSite per list (field 1),
// each a name (country_code, field 1) and its domains (field 2), each a Domain of a type
// (field 1), a value (field 2) and attributes (field 3, their key in field 1). The panel
// keeps where each list lies and reads one the first time a route test asks for it, then keeps
// it parsed beside the base (siteList).

var errFormat = errors.New("geo: the file is not a base of its kind")

// The types of a geosite domain (router.Domain_Type) and how the core matches them.
const (
	domainPlain  = 0 // a part of the name
	domainRegex  = 1 // a regular expression
	domainSuffix = 2 // the name and the names under it
	domainFull   = 3 // the name alone
)

// maxRegexp bounds a pattern the panel compiles from a base: the matching itself is linear,
// a pattern of megabytes would still cost its compiling.
const maxRegexp = 1024

// span is where a list lies in the file: its GeoSite message.
type span struct{ off, size int64 }

// siteDomain is one domain of a list.
type siteDomain struct {
	kind  uint64
	value string
	attrs []string       // in lower case
	re    *regexp.Regexp // a regular expression's, once prepared; nil when it does not compile
}

// indexSites reads the file a list at a time, every list checked whole.
func (b *base) indexSites() error {
	f, err := os.Open(b.path)
	if err != nil {
		return err
	}
	defer f.Close()
	sites, err := readSiteIndex(bufio.NewReaderSize(f, 64<<10), b.asset.Size)
	if err != nil {
		return err
	}
	b.sites = sites
	for name := range sites {
		// What a rule may name: a list the nodes' checks take, without attributes.
		if c, ok := nodeapi.CanonGeosite(name); ok && c == name && !strings.Contains(name, "@") {
			b.names = append(b.names, name)
		}
	}
	slices.Sort(b.names)
	return nil
}

// checkList is the list the core checks a geosite base by when it first loads one: without
// it the core takes the file for broken and would download another, which the nodes refuse
// (they never download a base), so the panel refuses such a base as well.
const checkList = "cn"

// readSiteIndex reads a GeoSiteList of size bytes: where each list lies, by its name in lower
// case. The first list of a name is the one the core takes.
func readSiteIndex(r *bufio.Reader, size int64) (map[string]span, error) {
	sites := map[string]span{}
	var off int64
	for {
		tag, err := binary.ReadUvarint(r)
		if errors.Is(err, io.EOF) {
			break
		}
		length, lerr := binary.ReadUvarint(r)
		num, typ := protowire.DecodeTag(tag)
		if err != nil || lerr != nil || num != 1 || typ != protowire.BytesType || length > uint64(size) {
			return nil, errFormat
		}
		off += int64(protowire.SizeVarint(tag) + protowire.SizeVarint(length))
		msg := make([]byte, length)
		if _, err := io.ReadFull(r, msg); err != nil {
			return nil, errFormat
		}
		name, err := readSite(msg, nil)
		if err != nil {
			return nil, err
		}
		if _, ok := sites[name]; !ok {
			sites[name] = span{off: off, size: int64(length)}
		}
		off += int64(length)
	}
	if _, ok := sites[checkList]; !ok {
		return nil, errFormat
	}
	return sites, nil
}

// readSite reads a GeoSite: its name in lower case, and each of its domains handed to each
// (nil: only checked).
func readSite(msg []byte, each func(siteDomain)) (string, error) {
	var name string
	for len(msg) > 0 {
		num, typ, n := protowire.ConsumeTag(msg)
		if n < 0 {
			return "", errFormat
		}
		msg = msg[n:]
		if typ != protowire.BytesType || num != 1 && num != 2 {
			if n = protowire.ConsumeFieldValue(num, typ, msg); n < 0 {
				return "", errFormat
			}
			msg = msg[n:]
			continue
		}
		v, n := protowire.ConsumeBytes(msg)
		if n < 0 {
			return "", errFormat
		}
		msg = msg[n:]
		if num == 1 {
			name = strings.ToLower(string(v))
			continue
		}
		d, err := readDomain(v)
		if err != nil {
			return "", err
		}
		if each != nil {
			each(d)
		}
	}
	if name == "" || !utf8.ValidString(name) {
		return "", errFormat
	}
	return name, nil
}

// readDomain reads a Domain.
func readDomain(msg []byte) (siteDomain, error) {
	var d siteDomain
	for len(msg) > 0 {
		num, typ, n := protowire.ConsumeTag(msg)
		if n < 0 {
			return d, errFormat
		}
		msg = msg[n:]
		switch {
		case num == 1 && typ == protowire.VarintType:
			d.kind, n = protowire.ConsumeVarint(msg)
		case num == 2 && typ == protowire.BytesType:
			var v []byte
			v, n = protowire.ConsumeBytes(msg)
			d.value = string(v)
		case num == 3 && typ == protowire.BytesType:
			var v []byte
			if v, n = protowire.ConsumeBytes(msg); n >= 0 {
				d.attrs = append(d.attrs, strings.ToLower(attributeKey(v)))
			}
		default:
			n = protowire.ConsumeFieldValue(num, typ, msg)
		}
		if n < 0 {
			return d, errFormat
		}
		msg = msg[n:]
	}
	if d.kind > domainFull {
		return d, errFormat
	}
	return d, nil
}

// attributeKey is the key of a Domain's Attribute; "" when it has none or does not read.
func attributeKey(msg []byte) string {
	for len(msg) > 0 {
		num, typ, n := protowire.ConsumeTag(msg)
		if n < 0 {
			return ""
		}
		msg = msg[n:]
		if num == 1 && typ == protowire.BytesType {
			v, _ := protowire.ConsumeBytes(msg)
			return string(v)
		}
		if n = protowire.ConsumeFieldValue(num, typ, msg); n < 0 {
			return ""
		}
		msg = msg[n:]
	}
	return ""
}

// matchSite says whether host is in the category name: a list, and the attributes every
// domain of it that counts must have ("google@cn").
func (b *base) matchSite(name, host string) (bool, error) {
	parts := strings.Split(strings.ToLower(name), "@")
	list, err := b.siteList(strings.TrimSpace(parts[0]))
	if err != nil {
		return false, err
	}
	var attrs []string
	for _, a := range parts[1:] {
		if a = strings.TrimSpace(a); a != "" {
			attrs = append(attrs, a)
		}
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	return slices.ContainsFunc(list, func(d siteDomain) bool { return d.hasAll(attrs) && d.matches(host) }), nil
}

// maxParsedLists bounds the lists a base keeps parsed: a route test names a few, and a base
// holds a thousand and more.
const maxParsedLists = 32

// siteList is the list of the name, read from the file and parsed once for as long as the base
// is in force (a newer download is a base of its own); nil when the base has none of the name.
func (b *base) siteList(name string) ([]siteDomain, error) {
	sp, ok := b.sites[name]
	if !ok {
		return nil, nil
	}
	b.parsedMu.Lock()
	list, ok := b.parsed[name]
	b.parsedMu.Unlock()
	if ok {
		return list, nil
	}
	msg, err := readSpan(b.path, sp)
	if err != nil {
		return nil, err
	}
	if _, err := readSite(msg, func(d siteDomain) { list = append(list, d.prepared()) }); err != nil {
		return nil, err
	}
	b.parsedMu.Lock()
	defer b.parsedMu.Unlock()
	if b.parsed == nil || len(b.parsed) >= maxParsedLists {
		b.parsed = map[string][]siteDomain{}
	}
	b.parsed[name] = list
	return list, nil
}

func readSpan(path string, sp span) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	msg := make([]byte, sp.size)
	_, err = f.ReadAt(msg, sp.off)
	return msg, err
}

func (d siteDomain) hasAll(attrs []string) bool {
	for _, a := range attrs {
		if !slices.Contains(d.attrs, a) {
			return false
		}
	}
	return true
}

// prepared is d as a match takes it: a name in lower case, a regular expression compiled. A
// pattern longer than maxRegexp, or one Go's regexp does not take, matches nothing.
func (d siteDomain) prepared() siteDomain {
	if d.kind != domainRegex {
		d.value = strings.ToLower(d.value)
	} else if len(d.value) <= maxRegexp {
		if re, err := regexp.Compile(d.value); err == nil {
			d.re = re
		}
	}
	return d
}

// matches says whether host, in lower case, is d (prepared), as the core matches a domain of
// its type.
func (d siteDomain) matches(host string) bool {
	switch d.kind {
	case domainPlain:
		return strings.Contains(host, d.value)
	case domainSuffix:
		rest, ok := strings.CutSuffix(host, d.value)
		return ok && (rest == "" || strings.HasSuffix(rest, "."))
	case domainFull:
		return host == d.value
	}
	return d.re != nil && d.re.MatchString(host)
}
