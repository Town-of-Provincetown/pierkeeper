package webui

import (
	"bytes"
	_ "embed"
	"image"
	"image/png"
	"strconv"
	"strings"
	"sync"

	"github.com/fogleman/gg"
	"github.com/golang/freetype/truetype"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

const ogW, ogH = 1200, 630

// ogCache memoizes generated cards keyed by (name|color) so a card is rendered once per
// municipality and only re-rendered after a rebrand.
var ogCache sync.Map

// ogImageFor returns the PNG card for a tenant host, falling back to the static default
// (apex / no tenant / render failure).
func ogImageFor(t *tenancy.Tenant, fallback []byte) []byte {
	if t == nil || strings.TrimSpace(t.Name) == "" {
		return fallback
	}
	key := t.Name + "|" + t.PrimaryColor
	if v, ok := ogCache.Load(key); ok {
		return v.([]byte)
	}
	b, err := renderOGCard(t.Name, t.PrimaryColor)
	if err != nil || len(b) == 0 {
		return fallback
	}
	ogCache.Store(key, b)
	return b
}

// renderOGCard draws a 1200x630 link-preview card branded with the municipality's name
// and primary color. Pure Go (gg + embedded Go fonts) so it runs in the distroless
// production image with no external binaries or font files.
func renderOGCard(name, brandHex string) (_ []byte, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errFromRecover(r)
		}
	}()

	br, bg, bb := parseHexRGB(brandHex, 0x0e, 0xa5, 0xe9) // brand accent (default sky-500)
	dc := gg.NewContext(ogW, ogH)

	// Tideline fog ground
	dc.SetRGB255(0xed, 0xf0, 0xef)
	dc.Clear()

	// decorative shoal water along the bottom
	drawWave(dc, ogH-82, 0xb5, 0xd3, 0xde, 1)
	drawWave(dc, ogH-42, 0xb5, 0xd3, 0xde, 0.6)

	mark, err := keeperImage()
	if err != nil {
		return nil, err
	}
	dc.DrawImage(mark, 100, 170)

	// municipality name (Tideline abyss; shrink to fit the right column)
	const textX = 400.0
	maxW := float64(ogW) - textX - 70
	dc.SetRGB255(0x0d, 0x1b, 0x1e)
	size := fitFontSize(dc, gobold.TTF, name, 96, 52, maxW)
	dc.SetFontFace(face(gobold.TTF, size))
	dc.DrawString(name, textX, 268)

	// tagline keeps the municipality's brand color as a subtle accent
	dc.SetRGB255(br, bg, bb)
	dc.SetFontFace(face(goregular.TTF, 42))
	dc.DrawString("Moorings & permits", textX+3, 332)

	dc.SetRGB255(0x3f, 0x51, 0x57)
	dc.SetFontFace(face(goregular.TTF, 28))
	dc.DrawString("powered by PierKeeper", textX+3, 388)

	var buf bytes.Buffer
	if err := dc.EncodePNG(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Rasterized from the same transparent keeper.svg used by the browser.
//
//go:embed keeper.png
var keeperPNG []byte

var keeperImage = sync.OnceValues(func() (image.Image, error) {
	return png.Decode(bytes.NewReader(keeperPNG))
})

// wavePath appends a sine-like stroke (alternating quadratic humps) to the current path.
func wavePath(dc *gg.Context, x0, x1, y, amp, step float64) {
	dc.MoveTo(x0, y)
	up := true
	for x := x0; x < x1; x += step {
		cy := y - amp
		if !up {
			cy = y + amp
		}
		dc.QuadraticTo(x+step/2, cy, x+step, y)
		up = !up
	}
}

func drawWave(dc *gg.Context, y float64, r, g, b int, alpha float64) {
	dc.SetRGBA255(r, g, b, int(alpha*255))
	dc.SetLineWidth(7)
	wavePath(dc, 0, ogW, y, 13, 60)
	dc.Stroke()
}

// fitFontSize returns the largest size (down to min) at which name fits within maxW.
func fitFontSize(dc *gg.Context, ttf []byte, name string, max, min, maxW float64) float64 {
	for s := max; s > min; s -= 4 {
		dc.SetFontFace(face(ttf, s))
		if w, _ := dc.MeasureString(name); w <= maxW {
			return s
		}
	}
	return min
}

func face(ttf []byte, size float64) font.Face {
	f, err := truetype.Parse(ttf)
	if err != nil {
		panic(err)
	}
	return truetype.NewFace(f, &truetype.Options{Size: size})
}

// parseHexRGB parses "#rrggbb" (or "rrggbb"); returns the defaults on any problem.
func parseHexRGB(hex string, dr, dg, db int) (int, int, int) {
	h := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(h) != 6 {
		return dr, dg, db
	}
	v, err := strconv.ParseUint(h, 16, 32)
	if err != nil {
		return dr, dg, db
	}
	return int(v >> 16 & 0xff), int(v >> 8 & 0xff), int(v & 0xff)
}

func errFromRecover(r any) error {
	if e, ok := r.(error); ok {
		return e
	}
	return &ogError{}
}

type ogError struct{}

func (*ogError) Error() string { return "og image render panic" }
