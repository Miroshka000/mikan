package v3migrate

import (
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/model"
	"mikan/internal/release"
)

// The files the panel and the host move the addons by, below addons/ of the panel's data directory.
// installer/src/transition has the same paths, sizes and rules, and both run the cases of
// testdata/addons-v3/migrate/transition.
const (
	// PlanFile is the panel's copy of the plan; the host writes it (Plan).
	PlanFile = "v3/plan.json"
	// DocumentDir holds the signed documents and the manifests the plan names, each by the sha256 of
	// its bytes. The host writes them before the plan.
	DocumentDir = "v3/plan"
	// StatusFile is the mark of the move; the panel writes it (Status).
	StatusFile = "v3/status.json"

	// contractFormat is the format of both files.
	contractFormat = 1

	planMaxBytes     = 4 << 20
	documentMaxBytes = 1 << 20
	statusMaxBytes   = 64 << 10
)

// The host reads what the panel writes for it as root, and there is no secret in it.
const dirMode, fileMode = 0o750, 0o644

var (
	formPlanID = regexp.MustCompile(`^[0-9a-f]{32}$`)
	formSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// formCode is why something did not go: a word for the admin's language, no text.
	formCode = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	// formHostFeature is a name of host_features.yaml. One this panel does not know has the form too: the
	// host may be the newer one.
	formHostFeature = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	// formV2Version is what a version of protocols 1 and 2 may be made of.
	formV2Version = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,32}$`)
)

// checker keeps the first rule a document breaks, at the JSON pointer of the value at fault.
type checker struct{ err error }

func (c *checker) hold(ok bool, at, want string) {
	if !ok && c.err == nil {
		c.err = fmt.Errorf("at %q: want %s", at, want)
	}
}

func (c *checker) iid(iid, at string) {
	c.hold(model.ValidAddonID(iid), at, "the id of an addon")
}

// once holds an id to its form and to being the only one of its kind.
func (c *checker) once(met map[string]bool, iid, at string) {
	c.iid(iid, at)
	c.hold(!met[iid], at, "an id once")
	met[iid] = true
}

// orNone: value is not there, or has its form.
func orNone(value string, form func(string) bool) bool { return value == "" || form(value) }

// isListen: addr is where an addon of v1 or v2 was called, a port of 127.0.0.1 no privilege guards.
func isListen(addr string) bool { return addons.ValidURL("http://"+addr) && addr[len(addr)-1] != '/' }

// isBridge: text is an IPv4 network in its one form. A prefix below 8 is no bridge of Docker's, and
// the panel turns off webhooks by it.
func isBridge(text string) bool {
	net, err := netip.ParsePrefix(text)
	return err == nil && net.Addr().Is4() && net.Bits() >= 8 && net == net.Masked() && net.String() == text
}

func at(dir, file string) string { return filepath.Join(dir, filepath.FromSlash(file)) }

// readFile is the file at path, up to a byte past limit, for who reads it on to refuse one that long.
func readFile(path string, limit int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, int64(limit)+1))
}

// isRelease: version is a release of mikan, or none is named.
func isRelease(version string) bool { return orNone(version, release.Valid) }
