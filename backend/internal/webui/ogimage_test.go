package webui

import (
	"bytes"
	"image/color"
	"image/png"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

func TestRenderOGCard(t *testing.T) {
	b, err := renderOGCard("Provincetown", "#16a34a")
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if len(b) < 2000 {
		t.Fatalf("png suspiciously small: %d bytes", len(b))
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("decode png: %v", err)
	}
	if w, h := img.Bounds().Dx(), img.Bounds().Dy(); w != ogW || h != ogH {
		t.Fatalf("dims = %dx%d, want %dx%d", w, h, ogW, ogH)
	}
}

// The card shows the keeper: an ink cleat, and a magenta ball with an open stripe.
func TestRenderOGCardDrawsTheKeeper(t *testing.T) {
	b, err := renderOGCard("Provincetown", "#16a34a")
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("decode png: %v", err)
	}
	const scale = 240.0 / 64
	for _, c := range []struct {
		part string
		x, y float64 // on the 64-unit grid of the mark
		want color.RGBA
	}{
		{"cleat", 32, 42, color.RGBA{0x0d, 0x1b, 0x1e, 0xff}},
		{"neckline", 32, 32, color.RGBA{0xed, 0xf0, 0xef, 0xff}},
		{"top of the ball", 32, 12, color.RGBA{0xc8, 0x19, 0x7c, 0xff}},
		{"stripe", 32, 18.45, color.RGBA{0xed, 0xf0, 0xef, 0xff}},
		{"bottom of the ball", 32, 24, color.RGBA{0xc8, 0x19, 0x7c, 0xff}},
	} {
		got := color.RGBAModel.Convert(img.At(int(100+c.x*scale), int(170+c.y*scale)))
		if got != c.want {
			t.Errorf("%s = %v, want %v", c.part, got, c.want)
		}
	}
}

func TestRenderOGCardHandlesLongNameAndBadColor(t *testing.T) {
	// long name must still render (shrink-to-fit), bad color falls back to default sky
	if _, err := renderOGCard("Mattapoisett Harbor & Waterways District", "not-a-color"); err != nil {
		t.Fatalf("render long/badcolor: %v", err)
	}
}

func TestOGImageForFallback(t *testing.T) {
	fallback := []byte("STATIC")
	if got := ogImageFor(nil, fallback); !bytes.Equal(got, fallback) {
		t.Fatalf("nil tenant should return fallback")
	}
	tn := &tenancy.Tenant{Name: "Gloucester", PrimaryColor: "#16a34a"}
	got := ogImageFor(tn, fallback)
	if bytes.Equal(got, fallback) || len(got) < 2000 {
		t.Fatalf("tenant should get a generated card, got %d bytes", len(got))
	}
	// cached second call returns identical bytes
	if got2 := ogImageFor(tn, fallback); !bytes.Equal(got, got2) {
		t.Fatalf("expected cached identical bytes")
	}
}
