package webui

import (
	"bytes"
	"image/color"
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

	// soft sky gradient background (the original look)
	bgGrad := gg.NewLinearGradient(0, 0, 0, ogH)
	bgGrad.AddColorStop(0, rgb(0xe0, 0xf2, 0xfe))
	bgGrad.AddColorStop(1, rgb(0xba, 0xe6, 0xfd))
	dc.SetFillStyle(bgGrad)
	dc.DrawRectangle(0, 0, ogW, ogH)
	dc.Fill()

	// decorative light-sky water along the bottom
	drawWave(dc, ogH-82, 0x7d, 0xd3, 0xfc, 0.70)
	drawWave(dc, ogH-42, 0x7d, 0xd3, 0xfc, 0.45)

	// harbor mark: sky-gradient rounded tile + white pin + wave (the original icon)
	const tx, ty, ts = 110.0, 175.0, 220.0
	tileGrad := gg.NewLinearGradient(tx, ty, tx, ty+ts)
	tileGrad.AddColorStop(0, rgb(0x38, 0xbd, 0xf8))
	tileGrad.AddColorStop(1, rgb(0x02, 0x84, 0xc7))
	dc.SetFillStyle(tileGrad)
	dc.DrawRoundedRectangle(tx, ty, ts, ts, 48)
	dc.Fill()
	drawMark(dc, tx, ty)

	// municipality name (navy for contrast; shrink to fit the right column)
	const textX = 400.0
	maxW := float64(ogW) - textX - 70
	dc.SetRGB255(0x0c, 0x4a, 0x6e)
	size := fitFontSize(dc, gobold.TTF, name, 96, 52, maxW)
	dc.SetFontFace(face(gobold.TTF, size))
	dc.DrawString(name, textX, 268)

	// tagline keeps the municipality's brand color as a subtle accent
	dc.SetRGB255(br, bg, bb)
	dc.SetFontFace(face(goregular.TTF, 42))
	dc.DrawString("Moorings & permits", textX+3, 332)

	dc.SetRGB255(0x64, 0x74, 0x8b)
	dc.SetFontFace(face(goregular.TTF, 28))
	dc.DrawString("powered by PierKeeper", textX+3, 388)

	var buf bytes.Buffer
	if err := dc.EncodePNG(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// drawMark renders the harbor mark — a white smooth-teardrop map-pin (with a sky hole) +
// a white wave — onto the tile whose top-left is (ox, oy). Coordinates are ported verbatim
// from the original favicon/og-image SVG (220px tile), so it matches the icon exactly.
func drawMark(dc *gg.Context, ox, oy float64) {
	// teardrop pin
	dc.SetRGB255(255, 255, 255)
	dc.MoveTo(ox+110, oy+40)
	dc.CubicTo(ox+88, oy+40, ox+70.5, oy+57.5, ox+70.5, oy+79.5)
	dc.CubicTo(ox+70.5, oy+107, ox+104.2, oy+137.3, ox+108, oy+140.7)
	dc.QuadraticTo(ox+110, oy+144.7, ox+112, oy+140.7)
	dc.CubicTo(ox+115.8, oy+137.3, ox+149.5, oy+107, ox+149.5, oy+79.5)
	dc.CubicTo(ox+149.5, oy+57.5, ox+132, oy+40, ox+110, oy+40)
	dc.ClosePath()
	dc.Fill()
	// hole = sky (the tile gradient's lower tone)
	dc.SetRGB255(0x02, 0x84, 0xc7)
	dc.DrawCircle(ox+110, oy+79.5, 15)
	dc.Fill()
	// white wave below the pin
	dc.SetRGBA255(255, 255, 255, 245)
	dc.SetLineWidth(9.5)
	dc.SetLineCap(gg.LineCapRound)
	dc.MoveTo(ox+44, oy+168)
	dc.CubicTo(ox+55, oy+159.4, ox+66, oy+159.4, ox+77, oy+168)
	dc.CubicTo(ox+88, oy+176.6, ox+99, oy+176.6, ox+110, oy+168)
	dc.CubicTo(ox+121, oy+159.4, ox+132, oy+159.4, ox+143, oy+168)
	dc.CubicTo(ox+154, oy+176.6, ox+165, oy+176.6, ox+176, oy+168)
	dc.Stroke()
}

// rgb is a small helper for opaque gradient color stops.
func rgb(r, g, b int) color.RGBA { return color.RGBA{uint8(r), uint8(g), uint8(b), 255} }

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
