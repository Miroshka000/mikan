package egress

import (
	"encoding/base64"
	"slices"
	"testing"
)

// The parts of a secret header go without the scheme and the names, and one that hides nothing but
// a short number is too easy to guess, whatever stands around it.
func TestHeaderPartsAndWeak(t *testing.T) {
	basic := func(pair string) string { return "basic " + base64.StdEncoding.EncodeToString([]byte(pair)) }
	bare := func(pair string) string { return base64.RawStdEncoding.EncodeToString([]byte(pair)) }
	for header, want := range map[string]struct {
		parts []string
		weak  bool
	}{
		"sk_live_9aX0bY1c":                             {[]string{"sk_live_9aX0bY1c"}, false},
		"Bearer sk_live_9aX0bY1c==":                    {[]string{"sk_live_9aX0bY1c"}, false},
		"Bearer correct horse":                         {[]string{"correct horse"}, false},
		"Key id:s3cr3tT0ken":                           {[]string{"id:s3cr3tT0ken", "s3cr3tT0ken"}, false},
		`Token access_token="s3cr3tT0ken", nonce="ab"`: {[]string{"s3cr3tT0ken"}, false},
		"uid=40719385; session_id=s3cr3tT0ken":         {[]string{"s3cr3tT0ken"}, false},
		"application/json;charset=utf-16":              {[]string{"application/json"}, false},
		basic("shop:s3cr3tT0ken"):                      {[]string{"s3cr3tT0ken", bare("shop:s3cr3tT0ken")}, false},
		basic("s3cr3tT0ken:"):                          {[]string{"s3cr3tT0ken", bare("s3cr3tT0ken:")}, false},
		"Bearer 40719385":                              {nil, true},
		`Token token="40719385"`:                       {nil, true},
		"session=4071":                                 {nil, true},
		basic("my-long-login:4071"):                    {[]string{"my-long-login", bare("my-long-login:4071")}, true},
	} {
		if got := HeaderParts(header); !slices.Equal(got, want.parts) || HeaderWeak(header) != want.weak {
			t.Errorf("%s: %q, weak %v", header, got, !want.weak)
		}
	}
}
