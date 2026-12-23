package proxy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/bot/rules"
)

const (
	contentJSON      = "application/json"
	contentForm      = "application/x-www-form-urlencoded"
	contentMultipart = "multipart/form-data"
)

const (
	// maxFields bounds a call without its files, in bytes.
	maxFields = 1 << 20
	// maxShort is how much of it is decoded at once, as the API has it (api.addonShortBodyMax): a MiB of
	// small objects takes some 50 MiB, so a longer one waits for its turn.
	maxShort = 16 << 10
	// maxDepth is how deep the JSON of a call may be nested.
	maxDepth = 32
	// maxParts bounds the parts of a multipart body: an album of ten has up to three files each, and
	// no method takes many parameters.
	maxParts = 100
)

// request is what a request brought: the parameters, each a string as a form has it or a value of
// JSON, and the files by the names of their parts.
type request struct {
	params map[string]any
	files  map[string]*upload
}

// readRequest reads the parameters as the Bot API takes them: in the address, as JSON, as a form or as
// multipart. One given twice is refused, wherever it is: the checks would see one, Telegram might
// take the other. The files go to disk. large waits for the turn of a call over maxShort; it is asked
// before such a one is decoded, and may be asked again.
func readRequest(r *http.Request, disk *spool, large func() error) (*request, error) {
	q := &request{params: map[string]any{}, files: map[string]*upload{}}
	if len(r.URL.RawQuery) > maxShort {
		if err := large(); err != nil {
			return nil, err
		}
	}
	if err := q.form(r.URL.RawQuery); err != nil {
		return nil, err
	}
	contentType, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType == contentMultipart {
		size, err := q.multipart(r.Body, params["boundary"], disk)
		if err == nil && size > maxShort {
			err = large()
		}
		return q, err
	}
	body, err := readBody(http.MaxBytesReader(nil, r.Body, maxFields), large)
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return q, nil
	}
	switch contentType {
	case contentJSON:
		err = q.json(body)
	case contentForm:
		err = q.form(string(body))
	default:
		return nil, badRequest("unsupported content type")
	}
	return q, err
}

// readBody reads a body that is not multipart. More than maxShort of it is read in its turn alone, so
// those that wait take no memory; one whose turn has not come is read to its end for nothing, or the
// addon would find the connection closed in the place of the answer.
func readBody(from io.Reader, large func() error) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(from, maxShort+1))
	if err != nil {
		return nil, unreadable(err)
	}
	if len(body) <= maxShort {
		return body, nil
	}
	if err := large(); err != nil {
		_, _ = io.Copy(io.Discard, from)
		return nil, err
	}
	if body, err = io.ReadAll(io.MultiReader(bytes.NewReader(body), from)); err != nil {
		return nil, unreadable(err)
	}
	return body, nil
}

// unreadable is what to answer when a body could not be read to its end.
func unreadable(err error) error {
	var (
		over   *http.MaxBytesError
		onDisk *fs.PathError
	)
	switch {
	case errors.As(err, &over):
		return tooLarge()
	case errors.As(err, &onDisk):
		return fmt.Errorf("proxy: keep a file of a call: %w", err)
	}
	return badRequest("the body cannot be read")
}

func (q *request) set(name string, value any) error {
	if err := q.fresh(name); err != nil {
		return err
	}
	q.params[name] = value
	return nil
}

// fresh refuses a name there is a parameter or a file of.
func (q *request) fresh(name string) error {
	_, param := q.params[name]
	_, file := q.files[name]
	if param || file {
		return badRequest("%s is given twice", shown(name))
	}
	return nil
}

func (q *request) form(s string) error {
	fields, err := url.ParseQuery(s)
	if err != nil {
		return badRequest("the form cannot be read")
	}
	for name, given := range fields {
		if len(given) > 1 {
			return badRequest("%s is given twice", shown(name))
		}
		if err := q.set(name, given[0]); err != nil {
			return err
		}
	}
	return nil
}

func (q *request) json(body []byte) error {
	v, err := decode("the body", body)
	if err != nil {
		return err
	}
	fields, ok := v.(map[string]any)
	if !ok {
		return badRequest("the body is not a JSON object")
	}
	for name, value := range fields {
		if err := q.set(name, value); err != nil {
			return err
		}
	}
	return nil
}

// multipart reads the parts, and tells how many bytes the parameters among them took.
func (q *request) multipart(body io.ReadCloser, boundary string, disk *spool) (int64, error) {
	if boundary == "" {
		return 0, badRequest("the multipart body has no boundary")
	}
	parts := multipart.NewReader(http.MaxBytesReader(nil, body, rules.Limits.UploadBytes+maxFields), boundary)
	left := int64(maxFields)
	for n := 0; ; n++ {
		part, err := parts.NextPart()
		if err == io.EOF { //nolint:errorlint // the end alone is the bare one, a body cut short wraps it
			return maxFields - left, nil
		}
		if err != nil {
			return 0, unreadable(err)
		}
		if n == maxParts {
			return 0, badRequest("the body has more than %d parts", maxParts)
		}
		size, err := q.part(part, left, disk)
		if err != nil {
			return 0, err
		}
		left -= size
	}
}

// part reads one part and tells how many bytes of the parameters it took, of the left that may be.
func (q *request) part(part *multipart.Part, left int64, disk *spool) (int64, error) {
	name := part.FormName()
	if name == "" {
		return 0, badRequest("a part of the body has no name")
	}
	if err := q.fresh(name); err != nil {
		return 0, err
	}
	if file := part.FileName(); file != "" {
		content, err := disk.add(part)
		if err != nil {
			return 0, unreadable(err)
		}
		q.files[name] = &upload{name: fileName(file), contentType: contentBinary, content: content}
		return 0, nil
	}
	value, err := io.ReadAll(io.LimitReader(part, left+1))
	switch {
	case err != nil:
		return 0, unreadable(err)
	case int64(len(value)) > left:
		return 0, tooLarge()
	}
	q.params[name] = string(value)
	return int64(len(value)), nil
}

// decode reads a JSON value, what tells whose: map[string]any, []any, string, json.Number, bool or nil. It refuses what
// two programs could read in two ways, a key given twice among it.
func decode(what string, b []byte) (any, error) {
	var v any
	if err := addontrust.DecodeStrict(b, maxFields, &v); err != nil {
		var fault *addontrust.DecodeError
		if !errors.As(err, &fault) {
			return nil, fmt.Errorf("proxy: read JSON: %w", err)
		}
		if fault.Pointer == "" {
			return nil, badRequest("%s cannot be read as JSON: %s", what, fault.Reason)
		}
		return nil, badRequest("%s cannot be read as JSON: %s: %s", what, shown(fault.Pointer), fault.Reason)
	}
	if deeper(v, maxDepth) {
		return nil, badRequest("%s is nested deeper than %d", what, maxDepth)
	}
	return v, nil
}

// deeper: v has more than levels of objects and arrays, one in another. DecodeStrict has a bound of
// its own on them.
func deeper(v any, levels int) bool {
	switch v := v.(type) {
	case map[string]any:
		for _, item := range v {
			if deeper(item, levels-1) {
				return true
			}
		}
		return levels <= 0
	case []any:
		for _, item := range v {
			if deeper(item, levels-1) {
				return true
			}
		}
		return levels <= 0
	}
	return false
}
