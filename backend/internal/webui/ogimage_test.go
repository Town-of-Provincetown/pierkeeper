package webui

import (
	"bytes"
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
