package api

import (
	"mime"
	"slices"
	"strings"
	"testing"
)

// sdkBodyTypes are the request bodies openapi-python-client makes a parameter of, besides
// JSON with a +json suffix. It drops an operation whose body has another media type, with a
// warning, and sdk/build.sh python runs it with --fail-on-warning, so that fails the SDK.
var sdkBodyTypes = []string{"application/json", "application/octet-stream", "multipart/form-data", "application/x-www-form-urlencoded"}

// sdkTakes says whether the SDKs' generators take a request body of contentType.
func sdkTakes(contentType string) bool {
	media, _, err := mime.ParseMediaType(contentType)
	return err == nil && (slices.Contains(sdkBodyTypes, media) || strings.HasSuffix(media, "+json"))
}

// Every request body of the API has a media type the SDKs' generators take. A body the
// handler reads itself as bytes, like put-addon-kv's value or put-addon-ui-bundle's archive,
// is application/octet-stream.
func TestOpenAPIRequestBodiesTheSDKsTake(t *testing.T) {
	for id, op := range registeredOps(t) {
		if op.RequestBody == nil {
			continue
		}
		for contentType := range op.RequestBody.Content {
			if !sdkTakes(contentType) {
				t.Errorf("%s: a request body of %s, which the Python SDK's generator drops: want one of %v", id, contentType, sdkBodyTypes)
			}
		}
	}
}
