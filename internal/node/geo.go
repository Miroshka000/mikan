package node

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/metacubex/mihomo/component/geodata"
	"github.com/metacubex/mihomo/component/mmdb"

	"mikan/internal/nodeapi"
)

// The geo bases of the routing's GEOSITE and GEOIP rules. The panel sends them (PUT
// /v1/geo/{kind}); the node never downloads one: its config points the core's own downloads
// at a dead address (deadGeoURL), and it writes a GEOSITE or GEOIP rule only while it holds
// the very base the state names, which the core then finds in its home.

// geoFiles are the bases' files in the core's home, by kind: the names the core looks for
// (it matches them in any case).
var geoFiles = map[string]string{nodeapi.GeoSite: "geosite.dat", nodeapi.GeoIP: "geoip.metadb"}

// strayGeo are the other files the core would take in place of a base of the kind: the first
// in the home's order wins, and Country.mmdb comes before geoip.metadb.
var strayGeo = map[string][]string{
	nodeapi.GeoSite: {"geosite.dat"},
	nodeapi.GeoIP:   {"country.mmdb", "geoip.db", "geoip.metadb"},
}

// deadGeoURL is where the core would download a base from: nothing listens on port 0, so a
// download fails at once instead of reaching the internet.
const deadGeoURL = "http://127.0.0.1:0/"

// geoConfig are the core's geo settings: the bases as files (MMDB for GEOIP), never updated
// or downloaded by the core.
func geoConfig() map[string]any {
	return map[string]any{
		"geodata-mode":    false,
		"geo-auto-update": false,
		"geox-url":        map[string]any{"geoip": deadGeoURL, "mmdb": deadGeoURL, "asn": deadGeoURL, "geosite": deadGeoURL},
	}
}

// geoHeld are the bases the node holds, each with the names a rule may give the core: the
// geosite base's categories, the geoip base's codes, read once per file (at the start, after
// a send). It is replaced whole, never changed in place.
type geoHeld struct {
	sha   map[string]string          // kind → hex SHA-256
	names map[string]map[string]bool // kind → the names the base holds
}

// holds says whether the node holds want, the base of kind a state names.
func (g *geoHeld) holds(kind string, want *nodeapi.GeoAsset) bool {
	return g != nil && want != nil && g.sha[kind] != "" && g.sha[kind] == want.SHA256
}

// knows says whether the base of kind holds name as the core asks for it.
func (g *geoHeld) knows(kind, name string) bool {
	return g != nil && g.names[kind][name]
}

// hashes are the bases as Health reports them; nil for none.
func (g *geoHeld) hashes() map[string]string {
	if g == nil || len(g.sha) == 0 {
		return nil
	}
	return maps.Clone(g.sha)
}

// with is g with the base of kind replaced.
func (g *geoHeld) with(kind, sum string, names map[string]bool) *geoHeld {
	out := &geoHeld{sha: map[string]string{}, names: map[string]map[string]bool{}}
	if g != nil {
		out.sha, out.names = maps.Clone(g.sha), maps.Clone(g.names)
	}
	out.sha[kind], out.names[kind] = sum, names
	return out
}

// loadGeo reads the bases the node kept from before its start, once: their hashes are what
// Health reports and what a state's rules are checked against. A base that does not pass the
// checks is not counted, and the panel sends it again.
func loadGeo(home string) *geoHeld {
	var held *geoHeld
	for kind, file := range geoFiles {
		// What a send cut short by a restart left behind.
		if left, err := filepath.Glob(filepath.Join(home, file+".*.tmp")); err == nil {
			for _, f := range left {
				_ = os.Remove(f)
			}
		}
		path := filepath.Join(home, file)
		sum, err := fileSHA256(path)
		if err != nil {
			continue
		}
		names, err := checkGeo(kind, path)
		if err != nil {
			continue
		}
		dropStrayGeo(home, kind)
		held = held.with(kind, sum, names)
	}
	return held
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// The refusals of a geo base the panel sends.
var (
	errGeoKind  = &nodeapi.Error{Code: "bad_geo_kind", Message: "the geo base is geosite or geoip"}
	errGeoSum   = &nodeapi.Error{Code: "bad_geo_sha256", Message: "the header must carry the base's SHA-256 in hex"}
	errGeoBig   = &nodeapi.Error{Code: "geo_too_big", Message: fmt.Sprintf("a geo base is at most %d bytes", nodeapi.MaxGeoSize)}
	errGeoMatch = &nodeapi.Error{Code: "geo_sha256_mismatch", Message: "the base is not what its SHA-256 says"}
)

// PutGeo takes the base of kind the panel sends with its hex SHA-256: checked, it replaces the
// node's, and the state applied again when its rules wait for this very base. A state that
// names another one (the panel sends the new base before the state that names it) keeps its
// rules: they read the new base from now on, and the next state names it. Refusals are
// *nodeapi.Error.
func (e *Engine) PutGeo(kind, sum string, body io.Reader) error {
	if _, ok := geoFiles[kind]; !ok {
		return errGeoKind
	}
	sum = strings.ToLower(sum)
	if b, err := hex.DecodeString(sum); err != nil || len(b) != sha256.Size {
		return errGeoSum
	}
	// The body comes over the network: e.mu is taken only to put the checked file in place.
	tmp, got, err := receiveGeo(e.home, kind, body)
	if err != nil {
		return err
	}
	defer os.Remove(tmp) // gone already once in place
	if got != sum {
		return errGeoMatch
	}
	names, err := checkGeo(kind, tmp)
	if err != nil {
		return &nodeapi.Error{Code: "geo_invalid", Message: err.Error()}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := installGeo(e.home, kind, tmp); err != nil {
		return err
	}
	e.geo.Store(e.geo.Load().with(kind, sum, names))
	e.log.Info("geo base taken", "kind", kind, "sha256", sum)
	if want := wantedGeo(e.applied, kind); e.appliedAny && want != nil && want.SHA256 == sum {
		if _, _, err := e.apply(e.applied, e.private); err != nil {
			e.log.Error("apply the state with the new geo base", "kind", kind, "err", err)
		}
	}
	return nil
}

// receiveGeo writes body to a new file next to the base of kind and returns its path and
// SHA-256; the caller removes the file unless it puts it in place.
func receiveGeo(home, kind string, body io.Reader) (path, sum string, err error) {
	f, err := os.CreateTemp(home, geoFiles[kind]+".*.tmp")
	if err != nil {
		return "", "", err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(f.Name())
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, nodeapi.MaxGeoSize+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig) || n > nodeapi.MaxGeoSize:
		return "", "", errGeoBig
	case err != nil:
		return "", "", err
	}
	return f.Name(), hex.EncodeToString(h.Sum(nil)), nil
}

// checkGeo checks the format of a base of kind and returns the names it holds: a MaxMind DB
// for geoip, with its codes (geoipCodes); v2ray's GeoSiteList for geosite, with its categories,
// which must hold cn as well: the core checks a geosite base by it the first time it loads one,
// and would download another in its place.
func checkGeo(kind, path string) (map[string]bool, error) {
	if kind == nodeapi.GeoIP {
		return geoipCodes(path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sites, err := geositeNames(bufio.NewReaderSize(f, 64<<10))
	if err != nil {
		return nil, err
	}
	if !sites["cn"] {
		return nil, errors.New("the geosite base has no category cn")
	}
	return sites, nil
}

// maxGeositeName bounds a category's name; real ones are a few dozen bytes.
const maxGeositeName = 256

var errGeosite = errors.New("not a geosite base")

// geositeNames reads the categories of a geosite base: records of field 1, each one opening
// with its name (field 1), as the core finds a category (memconservative). Every record must
// end within the file and the file at a record's end.
func geositeNames(r *bufio.Reader) (map[string]bool, error) {
	names := map[string]bool{}
	for {
		tag, err := binary.ReadUvarint(r)
		if errors.Is(err, io.EOF) && len(names) > 0 {
			return names, nil
		}
		if err != nil || tag != 0x0a {
			return nil, errGeosite
		}
		name, err := geositeRecord(r)
		if err != nil {
			return nil, err
		}
		names[strings.ToLower(name)] = true
	}
}

// geositeRecord reads one record past its tag and returns its name.
func geositeRecord(r *bufio.Reader) (string, error) {
	size, err := binary.ReadUvarint(r)
	if err != nil {
		return "", errGeosite
	}
	tag, err := binary.ReadUvarint(r)
	if err != nil || tag != 0x0a {
		return "", errGeosite
	}
	n, err := binary.ReadUvarint(r)
	head := uint64(1 + uvarintLen(n))
	if err != nil || n == 0 || n > maxGeositeName || head+n > size {
		return "", errGeosite
	}
	name := make([]byte, n)
	if _, err := io.ReadFull(r, name); err != nil {
		return "", errGeosite
	}
	rest := size - head - n
	if rest > nodeapi.MaxGeoSize {
		return "", errGeosite
	}
	if d, err := r.Discard(int(rest)); err != nil || d != int(rest) {
		return "", errGeosite
	}
	return string(name), nil
}

func uvarintLen(v uint64) int {
	n := 1
	for ; v >= 0x80; v >>= 7 {
		n++
	}
	return n
}

// installGeo puts the checked file tmp in place of the base of kind and has the core read
// the base anew: the MMDB reader is closed and opened again on its next lookup, the GEOSITE
// lists are read again when a rule next asks. The caller holds e.mu: no config is parsed,
// and so no list loaded, meanwhile.
func installGeo(home, kind, tmp string) error {
	path := filepath.Join(home, geoFiles[kind])
	put := func() error {
		dropStrayGeo(home, kind)
		return os.Rename(tmp, path)
	}
	if kind == nodeapi.GeoIP {
		return mmdb.ReplaceIP(put)
	}
	if err := put(); err != nil {
		return err
	}
	geodata.ClearGeoSiteCache()
	return nil
}

// dropStrayGeo removes the files the core would take before the base of kind.
func dropStrayGeo(home, kind string) {
	entries, err := os.ReadDir(home)
	if err != nil {
		return
	}
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || name == geoFiles[kind] {
			continue
		}
		for _, stray := range strayGeo[kind] {
			if strings.EqualFold(name, stray) {
				_ = os.Remove(filepath.Join(home, name))
			}
		}
	}
}
