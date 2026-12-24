package webui

import (
	"bytes"
	"math"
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

	drawMark(dc, 100, 170, 240)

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

// drawMark renders the keeper, the PierKeeper mark, in a square of the given size whose
// top-left is (ox, oy). A dock cleat is the body. A striped mooring ball is the head. The
// shapes come from web/src/tideline/PierKeeperMark.tsx, on its 64-unit grid.
func drawMark(dc *gg.Context, ox, oy, size float64) {
	dc.Push()
	defer dc.Pop()
	dc.Translate(ox, oy)
	dc.Scale(size/64, size/64)

	// cleat
	dc.SetRGB255(0x0d, 0x1b, 0x1e)
	dc.MoveTo(5, 31.5)
	dc.CubicTo(17, 33.2, 47, 33.2, 59, 31.5)
	dc.CubicTo(63.5, 31, 65, 36, 61, 37.7)
	dc.CubicTo(55, 40.1, 49, 40.3, 46.5, 44)
	dc.CubicTo(44.2, 47.4, 47, 54.5, 53, 59.5)
	dc.LineTo(39.5, 59.5)
	dc.CubicTo(39, 51.5, 36.5, 48.5, 32, 48.5)
	dc.CubicTo(27.5, 48.5, 25, 51.5, 24.5, 59.5)
	dc.LineTo(11, 59.5)
	dc.CubicTo(17, 54.5, 19.8, 47.4, 17.5, 44)
	dc.CubicTo(15, 40.3, 9, 40.1, 3, 37.7)
	dc.CubicTo(-1, 36, 0.5, 31, 5, 31.5)
	dc.ClosePath()
	dc.Fill()

	// mooring ball: two caps with a gap for the stripe
	const cx, cy, r = 32.0, 16.0, 13.0
	dc.SetRGB255(0xc8, 0x19, 0x7c)
	top := math.Asin(-3.4 / r)
	dc.DrawArc(cx, cy, r, math.Pi-top, 2*math.Pi+top)
	dc.QuadraticTo(cx, 15.6, 19.45, 12.6)
	dc.ClosePath()
	dc.Fill()
	bottom := math.Asin(0.9 / r)
	dc.DrawArc(cx, cy, r, bottom, math.Pi-bottom)
	dc.QuadraticTo(cx, 19.9, 44.97, 16.9)
	dc.ClosePath()
	dc.Fill()
}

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
