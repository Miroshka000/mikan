package netfetch

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// A signature is what AWS publishes for the same request, date and key.
func TestSignV4(t *testing.T) {
	raw, err := os.ReadFile("../../../../testdata/addons-v3/sigv4.json")
	if err != nil {
		t.Fatal(err)
	}
	var published struct {
		Cases []struct {
			Name          string            `json:"name"`
			Service       string            `json:"service"`
			Region        string            `json:"region"`
			KeyID         string            `json:"key_id"`
			Secret        string            `json:"secret"`
			At            time.Time         `json:"at"`
			Method        string            `json:"method"`
			URL           string            `json:"url"`
			Headers       map[string]string `json:"headers"`
			Body          string            `json:"body"`
			SignedHeaders string            `json:"signed_headers"`
			Signature     string            `json:"signature"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &published); err != nil {
		t.Fatal(err)
	}
	if len(published.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range published.Cases {
		t.Run(c.Name, func(t *testing.T) {
			d, err := (&Request{Method: c.Method, URL: c.URL, Headers: c.Headers, Body: c.Body}).draft()
			if err != nil {
				t.Fatal(err)
			}
			if err := d.address(c.URL, nil); err != nil {
				t.Fatal(err)
			}
			out, err := d.signV4(&manifest.SigV4{Service: c.Service, Region: manifest.Value{Const: c.Region}, KeyID: manifest.Value{Const: c.KeyID}}, c.Secret, c.At)
			if err != nil {
				t.Fatal(err)
			}
			want := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s/%s/%s/aws4_request, SignedHeaders=%s, Signature=%s",
				c.KeyID, c.At.Format("20060102"), c.Region, c.Service, c.SignedHeaders, c.Signature)
			if got := d.header.Get("Authorization"); got != want {
				t.Errorf("\n got %s\nwant %s", got, want)
			}
			if len(out) != 1 || out[0] != c.Signature {
				t.Errorf("what went out: %q", out)
			}
			if strings.Contains(d.url.String(), c.Signature) || strings.Contains(fmt.Sprint(d.header), c.Secret) {
				t.Error("the signature is in the address, or the key in a header")
			}
		})
	}
}

// S3 signs the path as it is on the wire, every other service the shortest one, encoded once more.
func TestSignedPath(t *testing.T) {
	for _, tt := range []struct{ service, path, signed, wire string }{
		{"s3", "/a//b/../c%2Fd e", "/a//b/../c/d%20e", "/a//b/../c/d%20e"},
		{"s3", "", "/", "/"},
		{"sqs", "/a//b/../c%2Fd e", "/a/c%252Fd%2520e", "/a//b/../c%2Fd%20e"},
		{"sqs", "/a/b/.", "/a/b/", "/a/b/."},
		{"sqs", "/a/b/..", "/a/", "/a/b/.."},
		{"sqs", "/a/b/", "/a/b/", "/a/b/"},
		{"sqs", "", "/", ""},
	} {
		d := new(draft)
		if err := d.setURL("https://" + apiHost + tt.path); err != nil {
			t.Fatal(err)
		}
		if signed, err := d.signedPath(tt.service); err != nil || signed != tt.signed || d.url.EscapedPath() != tt.wire {
			t.Errorf("%s %q: %q (%v) on the wire %q, want %q and %q", tt.service, tt.path, signed, err, d.url.EscapedPath(), tt.signed, tt.wire)
		}
	}
}
