package serve

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"mikan/internal/sub/model"
)

// The version of the servers mikan's own apps hold: the app asks for it with "conn" in
// X-Mikan-Features, and the answer with the profile, or with a stub, carries X-Mikan-Conn. The
// app keeps it and asks the panel whether its servers changed since (GET
// /<token>/app/changes?since=), so that a port, an address or a REALITY site the panel moved
// reaches it at once, not at its next update. A HEAD and every other app go without it.
const (
	// ConnHeader is ConnVersion of the servers the answer holds.
	ConnHeader = "X-Mikan-Conn"

	featureConn = "conn"
)

// ConnFingerprint is 16 lowercase hex, the first 8 bytes of SHA-256 over the servers ps in their
// order, as the app connects to them. Their names, the user's keys and NoAuto (whether the
// automatic choice takes the server) do not count, so a dry preview, made with keys of its own,
// and the device's fetch come to the same. nil and none are the same.
func ConnFingerprint(ps []model.Proxy) string {
	sum := sha256.New()
	enc := json.NewEncoder(sum)
	for _, p := range ps {
		p.Name, p.UUID, p.Username, p.NoAuto = "", "", "", false
		p.Password = connServerKey(p)
		if enc.Encode(p) != nil {
			// A template's own setting JSON cannot hold (a map whose keys are not strings, a
			// NaN): the server counts by its type and address alone.
			fmt.Fprintf(sum, "%q %q %d\n", p.Type, p.Server, p.Port)
		}
	}
	return hex.EncodeToString(sum.Sum(nil)[:8])
}

// connServerKey is the part of p's password that is the server's: the key a Shadowsocks server
// has before the user's (build: "<server key>:<user key>"), so that a new server key reaches
// the apps at once. The passwords of the other protocols are the user's alone.
func connServerKey(p model.Proxy) string {
	if p.Type != "shadowsocks" {
		return ""
	}
	key, _, _ := strings.Cut(p.Password, ":")
	return key
}

// ConnVersion is X-Mikan-Conn of the servers ps at the connections' version (Config.ConnVersion):
// "1796256000123.0f9e8d7c6b5a4932".
func ConnVersion(version int64, ps []model.Proxy) string {
	return strconv.FormatInt(version, 10) + "." + ConnFingerprint(ps)
}

// connValue is ConnVersion's form: a number with no sign or leading zero, a dot, 16 lowercase
// hex; 36 letters at most.
var connValue = regexp.MustCompile(`^(0|[1-9][0-9]{0,18})\.([0-9a-f]{16})$`)

// ParseConnVersion reads back what ConnVersion wrote: false for anything else.
func ParseConnVersion(s string) (version int64, fingerprint string, ok bool) {
	m := connValue.FindStringSubmatch(s)
	if m == nil {
		return 0, "", false
	}
	n, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, "", false
	}
	return n, m[2], true
}

// connHeader puts X-Mikan-Conn on the answer to an app that asked for it (on): the version of
// the servers ps the answer holds, nil for a stub.
func connHeader(hd http.Header, on bool, version int64, ps []model.Proxy) {
	if on {
		hd.Set(ConnHeader, ConnVersion(version, ps))
	}
}
