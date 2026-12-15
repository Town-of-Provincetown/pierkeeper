package raster_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/raster"
)

// makeTestGeoTIFF creates a small 3-band projected GeoTIFF (EPSG:6348) via gdal_create, or skips
// when the GDAL CLI isn't installed.
func makeTestGeoTIFF(t *testing.T, w, h int) string {
	t.Helper()
	if _, err := exec.LookPath("gdal_create"); err != nil {
		t.Skip("gdal_create not on PATH")
	}
	path := filepath.Join(t.TempDir(), "test.tif")
	// a_ullr: upper-left (400000,4660000) → lower-right; 0.5 m pixels.
	lrx := fmt.Sprintf("%g", 400000+float64(w)*0.5)
	lry := fmt.Sprintf("%g", 4660000-float64(h)*0.5)
	cmd := exec.Command("gdal_create", "-q", "-outsize", strconv.Itoa(w), strconv.Itoa(h), "-bands", "3",
		"-a_srs", "EPSG:6348", "-a_ullr", "400000", "4660000", lrx, lry, path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("gdal_create failed: %v (%s)", err, out)
	}
	return path
}

func TestGDALInfoAndWindow(t *testing.T) {
	if !raster.Available() {
		t.Skip("GDAL CLI not available")
	}
	ctx := context.Background()
	path := makeTestGeoTIFF(t, 1000, 800)

	info, err := raster.GDALInfo(ctx, path)
	if err != nil {
		t.Fatalf("GDALInfo: %v", err)
	}
	if info.Width != 1000 || info.Height != 800 {
		t.Errorf("size = %dx%d, want 1000x800", info.Width, info.Height)
	}
	if info.Bands != 3 {
		t.Errorf("bands = %d, want 3", info.Bands)
	}
	if info.EPSG != 6348 {
		t.Errorf("epsg = %d, want 6348", info.EPSG)
	}
	if !info.Projected {
		t.Error("Projected = false, want true (EPSG:6348 is projected)")
	}
	if info.WGS84ExtentJSON == "" {
		t.Error("WGS84ExtentJSON empty, want a polygon")
	}

	// A window extracts a valid, smaller GeoTIFF.
	win, err := raster.Window(ctx, path, 100, 50, 256, 256)
	if err != nil {
		t.Fatalf("Window: %v", err)
	}
	if len(win) < 8 || (string(win[:2]) != "II" && string(win[:2]) != "MM") {
		t.Fatalf("window not a TIFF (got %d bytes)", len(win))
	}
	// Re-read the window via a temp file to confirm dimensions.
	wpath := filepath.Join(t.TempDir(), "win.tif")
	if err := os.WriteFile(wpath, win, 0o644); err != nil {
		t.Fatal(err)
	}
	winfo, err := raster.GDALInfo(ctx, wpath)
	if err != nil {
		t.Fatalf("GDALInfo(window): %v", err)
	}
	if winfo.Width != 256 || winfo.Height != 256 {
		t.Errorf("window size = %dx%d, want 256x256", winfo.Width, winfo.Height)
	}
	if winfo.EPSG != 6348 {
		t.Errorf("window epsg = %d, want 6348 (georef preserved)", winfo.EPSG)
	}
}
