package proxy

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"mime/multipart"
	"net/textproto"
	"slices"

	"mikan/internal/panel/addons/bot/echo"
	"mikan/internal/panel/addons/bot/values"
)

// Outgoing is a call as it goes to Telegram.
type Outgoing struct {
	Target
	ContentType string
	Body        *Body
	// Known are the values that went out in the place of placeholders, for echo.Redactor.
	Known []echo.Known
	// QR are the pictures the panel drew, for echo.Media.
	QR []Picture
}

// Picture is a QR code that goes with a call: of which subscription, and in which of the messages
// when the call makes an album.
type Picture struct {
	User    int64
	Message int
}

// Body is the body of a call. It is good until Call.Close, and may be read as often as the call is
// tried.
type Body struct {
	pieces []*io.SectionReader
	size   int64
}

// Size is the length of the body in bytes.
func (b *Body) Size() int64 { return b.size }

// Reader reads the body from its beginning.
func (b *Body) Reader() io.Reader {
	pieces := make([]io.Reader, len(b.pieces))
	for i, p := range b.pieces {
		pieces[i] = io.NewSectionReader(p, 0, p.Size())
	}
	return io.MultiReader(pieces...)
}

func (b *Body) add(piece *io.SectionReader) {
	b.pieces = append(b.pieces, piece)
	b.size += piece.Size()
}

// outgoing makes the call for Telegram of its parameters: JSON, or multipart when files go along.
func (c *Call) outgoing(filled values.Values, pictures []Picture) (*Outgoing, error) {
	out := &Outgoing{Target: c.Target, Body: &Body{}, QR: pictures}
	for _, k := range filled.Known() {
		out.Known = append(out.Known, echo.Known(k))
	}
	if len(c.uploads) > 0 {
		var err error
		out.ContentType, err = out.Body.multipart(c.Params, c.uploads)
		return out, err
	}
	body, err := written(c.Params)
	if err != nil {
		return nil, err
	}
	out.ContentType = contentJSON
	out.Body.add(section(body))
	return out, nil
}

// multipart writes the parameters and the files into b and gives its content type. The names and the
// headers of the parts are the panel's own.
func (b *Body) multipart(params map[string]any, files []*upload) (contentType string, err error) {
	var head bytes.Buffer
	parts := multipart.NewWriter(&head)
	flush := func() {
		b.add(section(bytes.Clone(head.Bytes())))
		head.Reset()
	}
	for _, name := range slices.Sorted(maps.Keys(params)) {
		value, ok := scalar(params[name])
		if !ok {
			raw, err := written(params[name])
			if err != nil {
				return "", err
			}
			value = string(raw)
		}
		if err := parts.WriteField(name, value); err != nil {
			return "", err
		}
	}
	for _, f := range files {
		if _, err := parts.CreatePart(textproto.MIMEHeader{
			"Content-Disposition": {multipart.FileContentDisposition(f.as, f.name)},
			"Content-Type":        {f.contentType},
		}); err != nil {
			return "", err
		}
		flush()
		b.add(f.content)
	}
	if err := parts.Close(); err != nil {
		return "", err
	}
	flush()
	return parts.FormDataContentType(), nil
}

// written is v in JSON, with the characters of an address as they are.
func written(v any) ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}
