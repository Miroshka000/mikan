package netfetch

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"golang.org/x/net/http/httpguts"
)

// AWS Signature Version 4, in the Authorization header alone: a signed address (presign) would be
// the secret's use without the secret, outside of its hosts.
const (
	sigV4Algorithm = "AWS4-HMAC-SHA256"
	sigV4End       = "aws4_request"
	sigV4Time      = "20060102T150405Z"
	sigV4Day       = "20060102"

	headerAmzDate    = "X-Amz-Date"
	headerAmzPayload = "X-Amz-Content-Sha256"

	// serviceS3 takes a path as it is on the wire and wants the hash of the body in a header; every
	// other service has the path normalized and encoded once more.
	serviceS3 = "s3"
)

// unsignedHeaders are left out of the signature: a proxy on the way may change them.
var unsignedHeaders = []string{"User-Agent", "Expect"}

// signV4 signs the request with the value for the secret access key.
func (d *draft) signV4(in *manifest.SigV4, value string, now time.Time) ([]string, error) {
	region, keyID := in.Region.Const, in.KeyID.Const
	if !scopeWord(region) || !scopeWord(in.Service) || !scopeWord(keyID) {
		return nil, errUnfit
	}
	at := now.UTC()
	if err := d.setHeader(headerAmzDate, at.Format(sigV4Time)); err != nil {
		return nil, err
	}
	payload := hashHex(d.body)
	if in.Service == serviceS3 {
		if err := d.setHeader(headerAmzPayload, payload); err != nil {
			return nil, err
		}
	}
	signedPath, err := d.signedPath(in.Service)
	if err != nil {
		return nil, err
	}
	d.url.RawQuery = signedQuery(d.url.RawQuery)
	names, headers := signedHeaders(d.url.Host, d.header)
	canonical := strings.Join([]string{d.method, signedPath, d.url.RawQuery, headers, names, payload}, "\n")

	scope := strings.Join([]string{at.Format(sigV4Day), region, in.Service, sigV4End}, "/")
	key := []byte("AWS4" + value)
	for part := range strings.SplitSeq(scope, "/") {
		key = mac(key, part)
	}
	toSign := strings.Join([]string{sigV4Algorithm, at.Format(sigV4Time), scope, hashHex([]byte(canonical))}, "\n")
	signature := hex.EncodeToString(mac(key, toSign))
	return []string{signature}, d.setHeader(headerAuthorization,
		fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s", sigV4Algorithm, keyID, scope, names, signature))
}

// scopeWord says whether s may stand in a credential, between its slashes and before its comma.
func scopeWord(s string) bool {
	return s != "" && httpguts.ValidHeaderFieldValue(s) && !strings.ContainsAny(s, "/, \t")
}

func hashHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func mac(key []byte, text string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(text))
	return h.Sum(nil)
}

// signedPath is the path as the signature has it. The path S3 gets is put on the wire in the same
// form, so that there is one way to read it.
func (d *draft) signedPath(service string) (string, error) {
	wire := d.url.EscapedPath()
	if wire == "" {
		wire = "/"
	}
	if service == serviceS3 {
		read, err := url.PathUnescape(wire)
		if err != nil {
			return "", errUnfit
		}
		wire = awsPath(read)
		return wire, d.setPath(wire)
	}
	clean := path.Clean(wire)
	if last := wire[strings.LastIndexByte(wire, '/')+1:]; clean != "/" && (last == "" || last == "." || last == "..") {
		clean += "/" // it ends in a directory
	}
	return awsPath(clean), nil
}

// awsPath encodes a path as AWS does: all but the unreserved characters and the slashes.
func awsPath(s string) string { return strings.ReplaceAll(percent(s), "%2F", "/") }

// signedQuery is a query as the signature has it: read and encoded anew, sorted by name and value.
// The request goes out with this one.
func signedQuery(raw string) string {
	var pairs [][2]string
	for pair := range strings.SplitSeq(raw, "&") {
		if pair == "" {
			continue
		}
		name, value, _ := strings.Cut(pair, "=")
		pairs = append(pairs, [2]string{awsParam(name), awsParam(value)})
	}
	slices.SortFunc(pairs, func(a, b [2]string) int { return slices.Compare(a[:], b[:]) })
	out := make([]string, len(pairs))
	for i, p := range pairs {
		out[i] = p[0] + "=" + p[1]
	}
	return strings.Join(out, "&")
}

func awsParam(s string) string {
	if read, err := url.QueryUnescape(s); err == nil {
		s = read
	}
	return percent(s)
}

// signedHeaders are the names of the headers a signature covers and the headers themselves, each
// on a line of its own.
func signedHeaders(host string, h http.Header) (names, lines string) {
	values := map[string]string{"host": host}
	for name, v := range h {
		if !slices.Contains(unsignedHeaders, name) {
			// A run of spaces counts for one.
			values[strings.ToLower(name)] = strings.Join(strings.Fields(strings.Join(v, ",")), " ")
		}
	}
	sorted := slices.Sorted(maps.Keys(values))
	var b strings.Builder
	for _, name := range sorted {
		b.WriteString(name + ":" + values[name] + "\n")
	}
	return strings.Join(sorted, ";"), b.String()
}
