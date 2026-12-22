package uiserve

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/uibundle"

	"mikan/internal/panel/model"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// Where the files are: on the addons' domain, and on the panel's own origin.
const (
	domainPrefix   = "/ui/"
	fallbackPrefix = "/_a/"
)

// bundlePrefix is what comes before the hex sha256 in the name of a bundle, as the manifest
// and the grant have it.
const bundlePrefix = "sha256:"

var bundleHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

const (
	// frameKeySetting keeps the key of the fallback path's <k>. It is made with the first
	// address and stays: the addresses, and what a browser keeps of their files, outlive a
	// restart.
	frameKeySetting = "addon_frame_key"
	// frameKeyMin is the fewest characters of a key that is taken.
	frameKeyMin = 32
)

// KeyStore keeps the panel's internal secrets, the first value of each for good (db.Queries).
type KeyStore interface {
	GetOrCreateSetting(ctx context.Context, arg db.GetOrCreateSettingParams) (string, error)
}

// address is a file as the end of its address names it: <iid>/<sha256>/<file>.
type address struct {
	iid  string
	hash string // the bundle's, in hex
	file string
}

func (a address) String() string { return a.iid + "/" + a.hash + "/" + a.file }

// parseAddress reads what follows the prefix of an address. What is no installation's, no
// bundle's or no archive's name (uibundle holds a path to ASCII and PathMax) goes no further:
// the stores are not asked of it.
func parseAddress(s string) (address, bool) {
	iid, rest, _ := strings.Cut(s, "/")
	hash, file, _ := strings.Cut(rest, "/")
	ok := model.ValidAddonID(iid) && bundleHash.MatchString(hash) && file != "" && len(file) <= uibundle.PathMax &&
		!strings.ContainsFunc(file, func(r rune) bool { return r <= ' ' || r > '~' })
	return address{iid: iid, hash: hash, file: file}, ok
}

// FrameURL is the address a frame of the admin panel opens iid's pages at: the entry of bundle
// (sha256:<hex>), the one the grant of the running build names. host is the admin panel's
// location.host. At the panel's domain the frame is on the addons' domain, while there is one,
// at the port the panel has. Anywhere else, as at the panel's IP address or a former name, it is
// on the fallback path of the very origin the panel is open at, a path alone: the files on the
// addons' domain let nothing but the panel's domain frame them. The page is there once the panel
// has the bundle (v3store.UIBundles.Have); before that the frame would meet an unknown path.
func (p *Pages) FrameURL(ctx context.Context, iid, bundle, host string) (string, error) {
	hash, ok := strings.CutPrefix(bundle, bundlePrefix)
	if !ok || !bundleHash.MatchString(hash) {
		return "", fmt.Errorf("uiserve: pages of %q: no bundle is named %q", iid, bundle)
	}
	entry := address{iid: iid, hash: hash, file: uibundle.Entry}
	if origin := p.domainOrigin(host); origin != "" {
		return origin + domainPrefix + entry.String(), nil
	}
	key, err := p.frameKey(ctx)
	if err != nil {
		return "", err
	}
	return fallbackPrefix + mark(key, entry) + "/" + entry.String(), nil
}

// domainOrigin is the origin of the addons' domain for an admin panel open at host, "" when its
// frames are not opened there.
func (p *Pages) domainOrigin(host string) string {
	addons, panel := p.d.Origins.AddonsDomain(), p.d.Origins.PanelDomain()
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		name, port = host, "" // the port of https
	}
	if addons == "" || panel == "" || settings.FormerName(name) != panel {
		return ""
	}
	if port == "" {
		return "https://" + addons
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return ""
	}
	return "https://" + net.JoinHostPort(addons, port)
}

// mark is the <k> of a's installation and bundle, the same for each file of it.
func mark(key []byte, a address) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(a.iid + "|" + a.hash))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// parseFallback reads the path of an address on the panel's origin: its <k> and the file.
func parseFallback(path string) (k string, a address, ok bool) {
	rest, ok := strings.CutPrefix(path, fallbackPrefix)
	if !ok {
		return "", address{}, false
	}
	k, rest, _ = strings.Cut(rest, "/")
	a, ok = parseAddress(rest)
	return k, a, ok
}

// made: k is the mark the panel gives a.
func (p *Pages) made(ctx context.Context, k string, a address) (bool, error) {
	key, err := p.frameKey(ctx)
	if err != nil {
		return false, err
	}
	return secure.Equal(k, mark(key, a)), nil
}

// frameKey is the key of the fallback path, read once: requests that come first at once agree
// on the one the settings keep.
func (p *Pages) frameKey(ctx context.Context) ([]byte, error) {
	if key := p.key.Load(); key != nil {
		return *key, nil
	}
	fresh, err := json.Marshal(rand.Text() + rand.Text())
	if err != nil {
		return nil, fmt.Errorf("uiserve: a key of the pages' addresses: %w", err)
	}
	raw, err := p.d.Keys.GetOrCreateSetting(ctx, db.GetOrCreateSettingParams{Key: frameKeySetting, Value: string(fresh)})
	if err != nil {
		return nil, fmt.Errorf("uiserve: the key of the pages' addresses: %w", err)
	}
	var kept string
	if err := json.Unmarshal([]byte(raw), &kept); err != nil {
		return nil, fmt.Errorf("uiserve: the key of the pages' addresses is no text: %w", err)
	}
	if len(kept) < frameKeyMin {
		return nil, fmt.Errorf("uiserve: the key of the pages' addresses is shorter than %d characters", frameKeyMin)
	}
	key := []byte(kept)
	p.key.Store(&key)
	return key, nil
}
