// Package subqr draws the QR code of a subscription's address as a picture, for where no
// browser draws it: a photo in Telegram. The subscription page draws its own
// (web/src/components/qr.tsx).
package subqr

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"

	"github.com/boombuler/barcode/qr"
)

const (
	// quietModules is the light margin the standard asks for around a code, in modules.
	quietModules = 4
	// modulePixels is the side of a module: the code of an ordinary address comes out about
	// 450 pixels wide, enough to stay readable once Telegram recompresses the photo.
	modulePixels = 10
)

// ErrTooLong: the text does not fit a QR code.
var ErrTooLong = errors.New("subqr: the text does not fit a QR code")

// PNG is the QR code of text, dark on light with its margin, of the medium error correction
// level.
func PNG(text string) ([]byte, error) {
	code, err := qr.Encode(text, qr.M, qr.Unicode)
	if err != nil {
		// Not the library's error: some of them quote the text, an address with a token.
		return nil, ErrTooLong
	}
	n := code.Bounds().Dx()
	side := (n + 2*quietModules) * modulePixels
	img := image.NewPaletted(image.Rect(0, 0, side, side), color.Palette{color.White, color.Black})
	for y := range n {
		for x := range n {
			if code.At(x, y) == color.Black {
				fill(img, (x+quietModules)*modulePixels, (y+quietModules)*modulePixels)
			}
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// fill darkens the module whose top left pixel is x, y.
func fill(img *image.Paletted, x, y int) {
	for row := y; row < y+modulePixels; row++ {
		line := img.Pix[row*img.Stride+x:]
		for i := range modulePixels {
			line[i] = 1
		}
	}
}
