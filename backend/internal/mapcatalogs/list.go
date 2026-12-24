// Package mapcatalogs shows the map layers of public data catalogs on the harbor map (0185).
//
// A super user approves a catalog by the address of its map layer list. The admins of each
// municipality choose which of its layers their map offers. The list says how a layer looks. It
// points to a map manifest, which says where the latest file of the layer is.
package mapcatalogs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Fetcher reads a public https file. authorityfacts.SourceFetcher is the real one: it refuses
// every address that is not public.
type Fetcher interface {
	Get(ctx context.Context, rawURL string) ([]byte, error)
}

// ListError is a reason that a person can act on. The message is safe to show.
type ListError struct{ Msg string }

func (e *ListError) Error() string { return e.Msg }

func badList(format string, args ...any) error { return &ListError{Msg: fmt.Sprintf(format, args...)} }

// Layer is one layer that the map can draw now. Its JSON is the API type CatalogLayer without
// the names of the catalog.
type Layer struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Kind        string    `json:"kind"`   // vector or raster
	Format      string    `json:"format"` // pmtiles or xyz
	URL         string    `json:"url"`
	SourceLayer string    `json:"sourceLayer,omitempty"`
	MinZoom     int       `json:"minZoom"`
	MaxZoom     int       `json:"maxZoom"`
	TileSize    int       `json:"tileSize"`
	Bounds      []float64 `json:"bounds,omitempty"`
	Attribution string    `json:"attribution,omitempty"`
	Draw        *Draw     `json:"draw,omitempty"`
	Facts       []Fact    `json:"facts,omitempty"`
}

// Draw is the look of a vector layer.
type Draw struct {
	Geometry   []string `json:"geometry"`
	Color      string   `json:"color"`
	Outline    string   `json:"outline,omitempty"`
	Opacity    float64  `json:"opacity,omitempty"`
	Width      float64  `json:"width,omitempty"`
	Dashed     bool     `json:"dashed,omitempty"`
	LabelField string   `json:"labelField,omitempty"`
	ColorBy    *ColorBy `json:"colorBy,omitempty"`
}

// ColorBy gives one color to each value of a field. A value is text here, also for a number.
type ColorBy struct {
	Field  string        `json:"field"`
	Values []LegendValue `json:"values"`
}

type LegendValue struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Color string `json:"color"`
}

type Fact struct {
	Field string `json:"field"`
	Label string `json:"label"`
}

const (
	maxLayers = 200
	maxText   = 400
)

var (
	layerIDRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,60}$`)
	fieldRE   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,80}$`)
	colorRE   = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// The files as a catalog publishes them.
type listFile struct {
	SchemaVersion int         `json:"schema_version"`
	Title         string      `json:"title"`
	ManifestURL   string      `json:"manifest_url"`
	Layers        []listLayer `json:"layers"`
}

type listLayer struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Asset       string `json:"asset"`
	SourceLayer string `json:"source_layer"`
	Draw        *struct {
		Geometry   []string `json:"geometry"`
		Color      string   `json:"color"`
		Outline    string   `json:"outline"`
		Opacity    float64  `json:"opacity"`
		Width      float64  `json:"width"`
		Dashed     bool     `json:"dashed"`
		LabelField string   `json:"label_field"`
		ColorBy    *struct {
			Field  string `json:"field"`
			Values []struct {
				Value any    `json:"value"`
				Label string `json:"label"`
				Color string `json:"color"`
			} `json:"values"`
		} `json:"color_by"`
	} `json:"draw"`
	Facts []Fact `json:"facts"`
}

type manifestFile struct {
	ManifestPath string          `json:"manifest_path"`
	Assets       []manifestAsset `json:"assets"`
}

type manifestAsset struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Format   string    `json:"format"`
	URL      string    `json:"url"`
	MinZoom  int       `json:"minzoom"`
	MaxZoom  int       `json:"maxzoom"`
	TileSize int       `json:"tile_size"`
	Bounds   []float64 `json:"bounds"`
	Rights   struct {
		Attribution string `json:"attribution"`
	} `json:"rights"`
}

func decode(raw []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber() // 1933 stays "1933"
	return d.Decode(into)
}

// ReadList reads a map layer list and its manifest, and gives the title and the layers that the
// map can draw.
func ReadList(ctx context.Context, f Fetcher, listURL string) (string, []Layer, error) {
	if !isHTTPS(listURL) {
		return "", nil, badList("Enter an address that starts with https://.")
	}
	raw, err := f.Get(ctx, listURL)
	if err != nil {
		return "", nil, badList("We could not read this address. Check that it opens in a browser without a sign-in.")
	}
	var list listFile
	if err := decode(raw, &list); err != nil || len(list.Layers) == 0 || list.ManifestURL == "" {
		return "", nil, badList("This address is not a map layer list. Enter the address of the layers.json file of the catalog.")
	}
	if list.SchemaVersion != 1 {
		return "", nil, badList("This map layer list uses version %d. PierKeeper reads version 1.", list.SchemaVersion)
	}
	title := cleanText(list.Title)
	if title == "" {
		return "", nil, badList("This map layer list has no title.")
	}
	if len(list.Layers) > maxLayers {
		return "", nil, badList("This map layer list has more than %d layers.", maxLayers)
	}
	assets, err := readManifest(ctx, f, list.ManifestURL)
	if err != nil {
		return "", nil, err
	}
	layers := make([]Layer, 0, len(list.Layers))
	seen := map[string]bool{}
	for _, l := range list.Layers {
		a, ok := assets[l.Asset]
		if !ok || seen[l.ID] {
			continue // the catalog took the file away, or the list repeats a name
		}
		out, ok := resolve(l, a)
		if !ok {
			continue
		}
		seen[l.ID] = true
		layers = append(layers, out)
	}
	if len(layers) == 0 {
		return "", nil, badList("This catalog has no layers that the map can draw.")
	}
	return title, layers, nil
}

// readManifest follows one pointer (a "current" file with manifest_path) on the same host.
func readManifest(ctx context.Context, f Fetcher, manifestURL string) (map[string]manifestAsset, error) {
	next := manifestURL
	for range 2 {
		if !isHTTPS(next) {
			break
		}
		raw, err := f.Get(ctx, next)
		if err != nil {
			return nil, badList("We could not read the map manifest of this catalog.")
		}
		var m manifestFile
		if err := decode(raw, &m); err != nil {
			break
		}
		if len(m.Assets) > 0 {
			out := make(map[string]manifestAsset, len(m.Assets))
			for _, a := range m.Assets {
				out[a.ID] = a
			}
			return out, nil
		}
		if next, err = sameHostPath(next, m.ManifestPath); err != nil {
			break
		}
	}
	return nil, badList("The map manifest of this catalog is not valid.")
}

func sameHostPath(base, path string) (string, error) {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.Contains(path, "\\") {
		return "", errors.New("not a path on the same host")
	}
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	p, err := url.Parse(path)
	if err != nil {
		return "", err
	}
	return b.ResolveReference(p).String(), nil
}

// resolve joins one listed layer with its file. It gives false for a layer that the map cannot
// draw or that has a value which is not safe to use. One bad layer does not stop the others.
func resolve(l listLayer, a manifestAsset) (Layer, bool) {
	out := Layer{
		ID: l.ID, Title: cleanText(l.Title), Description: cleanText(l.Description),
		Kind: a.Kind, Format: a.Format, URL: a.URL, SourceLayer: l.SourceLayer,
		MinZoom: a.MinZoom, MaxZoom: a.MaxZoom, TileSize: a.TileSize,
		Attribution: cleanText(a.Rights.Attribution),
	}
	if !layerIDRE.MatchString(l.ID) || out.Title == "" || !isHTTPS(a.URL) ||
		a.MinZoom < 0 || a.MaxZoom > 24 || a.MinZoom > a.MaxZoom {
		return Layer{}, false
	}
	if out.TileSize != 512 {
		out.TileSize = 256
	}
	if len(a.Bounds) == 4 {
		out.Bounds = a.Bounds
	}
	switch a.Kind + "/" + a.Format {
	case "raster/pmtiles":
		return out, true
	case "raster/xyz":
		ok := strings.Contains(a.URL, "{z}") && strings.Contains(a.URL, "{x}") && strings.Contains(a.URL, "{y}")
		return out, ok
	case "vector/pmtiles":
	default:
		return Layer{}, false // a grid of numbers needs more code to draw
	}
	d := l.Draw
	if d == nil || !fieldRE.MatchString(l.SourceLayer) || !colorRE.MatchString(d.Color) || len(d.Geometry) == 0 ||
		(d.Outline != "" && !colorRE.MatchString(d.Outline)) || (d.LabelField != "" && !fieldRE.MatchString(d.LabelField)) ||
		d.Opacity < 0 || d.Opacity > 1 || d.Width < 0 || d.Width > 12 {
		return Layer{}, false
	}
	for _, g := range d.Geometry {
		if g != "polygon" && g != "line" && g != "point" {
			return Layer{}, false
		}
	}
	out.Draw = &Draw{Geometry: d.Geometry, Color: d.Color, Outline: d.Outline, Opacity: d.Opacity, Width: d.Width, Dashed: d.Dashed, LabelField: d.LabelField}
	if d.ColorBy != nil {
		by := &ColorBy{Field: d.ColorBy.Field}
		for _, v := range d.ColorBy.Values {
			if !colorRE.MatchString(v.Color) || cleanText(v.Label) == "" {
				return Layer{}, false
			}
			by.Values = append(by.Values, LegendValue{Value: fmt.Sprint(v.Value), Label: cleanText(v.Label), Color: v.Color})
		}
		if !fieldRE.MatchString(by.Field) || len(by.Values) == 0 || len(by.Values) > 20 {
			return Layer{}, false
		}
		out.Draw.ColorBy = by
	}
	for _, fact := range l.Facts {
		if label := cleanText(fact.Label); fieldRE.MatchString(fact.Field) && label != "" && len(out.Facts) < 8 {
			out.Facts = append(out.Facts, Fact{Field: fact.Field, Label: label})
		}
	}
	return out, true
}

func isHTTPS(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && len(raw) <= 2000
}

func cleanText(s string) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
	if utf8.RuneCountInString(s) > maxText {
		s = string([]rune(s)[:maxText])
	}
	return s
}

// Covers says if the layer reaches a point. A layer with no known bounds counts as yes.
func (l Layer) Covers(lng, lat float64) bool {
	b := l.Bounds
	return len(b) != 4 || (lng >= b[0] && lng <= b[2] && lat >= b[1] && lat <= b[3])
}
