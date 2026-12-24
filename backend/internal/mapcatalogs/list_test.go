package mapcatalogs

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type files map[string]string

func (f files) Get(_ context.Context, u string) ([]byte, error) {
	if s, ok := f[u]; ok {
		return []byte(s), nil
	}
	return nil, errors.New("HTTP 404")
}

const (
	listURL = "https://data.example/maps/layers.json"
	curURL  = "https://tiles.example/v1/current.json"
	manURL  = "https://tiles.example/v1/2/manifest.json"
	current = `{"edition":"2","manifest_path":"/v1/2/manifest.json"}`
	asset   = `{"id":"marine","kind":"vector","format":"pmtiles","url":"https://tiles.example/2/marine.pmtiles","minzoom":10,"maxzoom":16,"bounds":[-70.3,42,-70.1,42.1],"rights":{"attribution":"MassDEP"}}`
)

func list(layers string) string {
	return `{"schema_version":1,"title":" Data  Catalog ","manifest_url":"` + curURL + `","layers":[` + layers + `]}`
}

func layer(id, extra string) string {
	return `{"id":"` + id + `","title":"T","asset":"marine","source_layer":"s","draw":{"geometry":["line"],"color":"#112233"` + extra + `}}`
}

func TestReadList(t *testing.T) {
	f := files{
		curURL: current,
		manURL: `{"assets":[` + asset + `,
			{"id":"photo","kind":"raster","format":"xyz","url":"https://img.example/{z}/{y}/{x}","minzoom":14,"maxzoom":18},
			{"id":"grid","kind":"grid","format":"json","url":"https://tiles.example/grid.json"},
			{"id":"plain","kind":"raster","format":"pmtiles","url":"http://tiles.example/a.pmtiles"}]}`,
		listURL: list(strings.Join([]string{
			`{"id":"shore","title":"Shorelines","asset":"marine","source_layer":"shore","facts":[{"field":"survey_year","label":"Year"},{"field":"a b","label":"No"}],
			  "draw":{"geometry":["line"],"color":"#475569","dashed":true,"color_by":{"field":"survey_year","values":[{"value":1933,"label":"1933","color":"#b45309"},{"value":"x","label":"X","color":"#0284c7"}]}}}`,
			`{"id":"photo","title":"Photo","asset":"photo"}`,
			`{"id":"photo","title":"The same name again","asset":"photo"}`,
			`{"id":"flood","title":"Flood","asset":"grid"}`,
			`{"id":"plain","title":"Not https","asset":"plain"}`,
			`{"id":"gone","title":"Gone","asset":"gone"}`,
			layer("unsafe-color", `,"outline":"red;"`),
			layer("Bad Id", ""),
			layer("bad-width", `,"width":99`),
			layer("bad-field", `,"label_field":"a\"]"`),
			layer("bad-legend", `,"color_by":{"field":"k","values":[{"value":1,"label":"1","color":"url(x)"}]}`),
			`{"id":"no-draw","title":"No look","asset":"marine","source_layer":"s"}`,
			strings.Replace(layer("bad-geometry", ""), "line", "cube", 1),
		}, ",")),
	}
	title, layers, err := ReadList(context.Background(), f, listURL)
	if err != nil {
		t.Fatal(err)
	}
	if title != "Data Catalog" || len(layers) != 2 {
		t.Fatalf("title %q, layers %+v", title, layers)
	}
	s := layers[0]
	if s.URL != "https://tiles.example/2/marine.pmtiles" || s.Attribution != "MassDEP" || len(s.Facts) != 1 ||
		s.Draw.ColorBy.Values[0].Value != "1933" || !s.Draw.Dashed {
		t.Errorf("shorelines: %+v %+v", s, s.Draw)
	}
	if !s.Covers(-70.2, 42.05) || s.Covers(-71, 42.05) || !layers[1].Covers(0, 0) {
		t.Error("Covers is wrong")
	}
}

func TestReadListRefusals(t *testing.T) {
	ok := files{listURL: list(layer("aa", "")), curURL: current, manURL: `{"assets":[` + asset + `]}`}
	with := func(u, body string) files {
		f := files{}
		for k, v := range ok {
			f[k] = v
		}
		if body == "" {
			delete(f, u)
		} else {
			f[u] = body
		}
		return f
	}
	if _, _, err := ReadList(context.Background(), ok, listURL); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		f    files
		url  string
		want string
	}{
		"not https":        {ok, "http://data.example/maps/layers.json", "https://"},
		"not found":        {with(listURL, ""), listURL, "could not read this address"},
		"a web page":       {with(listURL, "<html>"), listURL, "not a map layer list"},
		"a later version":  {with(listURL, strings.Replace(ok[listURL], `n":1`, `n":2`, 1)), listURL, "version 2"},
		"no title":         {with(listURL, strings.Replace(ok[listURL], " Data  Catalog ", " ", 1)), listURL, "no title"},
		"too many layers":  {with(listURL, list(strings.Repeat(layer("aa", "")+",", 200)+layer("aa", ""))), listURL, "more than 200"},
		"no manifest":      {with(curURL, ""), listURL, "could not read the map manifest"},
		"another host":     {with(curURL, `{"manifest_path":"//evil.example/m.json"}`), listURL, "not valid"},
		"a pointer loop":   {with(curURL, `{"manifest_path":"/v1/current.json"}`), listURL, "not valid"},
		"manifest no JSON": {with(manURL, "x"), listURL, "not valid"},
		"nothing to draw":  {with(manURL, `{"assets":[{"id":"other"}]}`), listURL, "no layers"},
	} {
		_, _, err := ReadList(context.Background(), tc.f, tc.url)
		var bad *ListError
		if !errors.As(err, &bad) || !strings.Contains(bad.Msg, tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}
