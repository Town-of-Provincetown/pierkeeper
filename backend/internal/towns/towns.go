// Package towns stores every New England town (the Census county subdivisions) as platform
// data. scripts/towns/build.sh writes new-england.geojson.gz (10 m) and
// new-england-display.geojson.gz (25 m); both files are committed and embedded here.
// /migrate calls SyncURL after the migrations: unchanged files do nothing, and updated files
// upsert every town in one transaction. The import never changes a website and never deletes
// a town, so every tenants.town_geoid link stays intact.
package towns

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/tenancy"
)

// FileName is the name of the embedded 10 m boundary file.
const FileName = "new-england.geojson.gz"

// DisplayFileName is the name of the embedded 25 m display boundary file.
const DisplayFileName = "new-england-display.geojson.gz"

// Data holds both embedded town boundary files.
//
//go:embed new-england.geojson.gz new-england-display.geojson.gz
var Data embed.FS

const (
	maxJSON     = 64 << 20 // the decompressed file is about 6 MB
	maxTowns    = 10000    // New England has about 1,600
	maxSlugLen  = 80       // matches tenancy.maxSlugLen and towns_suggested_slug_check
)

var (
	geoidRe   = regexp.MustCompile(`^[0-9]{10}$`)
	nonSlugRe = regexp.MustCompile(`[^a-z0-9]+`)
)

var newEngland = map[string]bool{"CT": true, "RI": true, "MA": true, "NH": true, "VT": true, "ME": true}

// lsadKinds maps Census LSAD codes in New England TIGER/Line county subdivisions to kind names.
var lsadKinds = map[string]string{
	"25": "city",
	"31": "gore",
	"32": "grant",
	"36": "location",
	"39": "plantation",
	"42": "purchase",
	"43": "town",
	"44": "township",
	"46": "UT",
	"86": "Reservation",
}

// Town is one town of the data file.
type Town struct {
	Geoid           string
	Name            string
	State           string
	LSAD            string
	NameLSAD        string
	CensusKind      string
	SuggestedSlug   string
	Coastal         bool
	Geometry        json.RawMessage // a GeoJSON Polygon or MultiPolygon in WGS 84 (10 m)
	DisplayGeometry json.RawMessage // a topology-safe display Polygon or MultiPolygon in WGS 84 (25 m)
}

// File is a decoded data file and the SHA-256 of its bytes (the compressed file).
type File struct {
	SHA256 string
	Towns  []Town
}

// Read decodes and checks a data file. Each feature needs a 10-digit geoid, a name, a New
// England state and a Polygon or MultiPolygon geometry; a geoid may occur only once.
func Read(fsys fs.FS, name string) (File, error) {
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		return File{}, fmt.Errorf("towns: read %s: %w", name, err)
	}
	sum := sha256.Sum256(raw)
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return File{}, fmt.Errorf("towns: %s is not gzip: %w", name, err)
	}
	defer zr.Close()
	var fc struct {
		Type     string `json:"type"`
		Features []struct {
			Properties struct {
				Geoid    string `json:"geoid"`
				Name     string `json:"name"`
				State    string `json:"state"`
				LSAD     string `json:"lsad"`
				NameLSAD string `json:"namelsad"`
				Coastal  bool   `json:"coastal"`
			} `json:"properties"`
			Geometry json.RawMessage `json:"geometry"`
		} `json:"features"`
	}
	if err := json.NewDecoder(io.LimitReader(zr, maxJSON)).Decode(&fc); err != nil {
		return File{}, fmt.Errorf("towns: %s is not GeoJSON: %w", name, err)
	}
	if fc.Type != "FeatureCollection" || len(fc.Features) == 0 {
		return File{}, fmt.Errorf("towns: %s is not a FeatureCollection with towns", name)
	}
	if len(fc.Features) > maxTowns {
		return File{}, fmt.Errorf("towns: %s has %d features; the limit is %d", name, len(fc.Features), maxTowns)
	}
	out := File{SHA256: hex.EncodeToString(sum[:]), Towns: make([]Town, 0, len(fc.Features))}
	seen := make(map[string]bool, len(fc.Features))
	for i, f := range fc.Features {
		p := f.Properties
		switch {
		case !geoidRe.MatchString(p.Geoid):
			return File{}, fmt.Errorf("towns: %s: feature %d: the geoid %q is not 10 digits", name, i, p.Geoid)
		case strings.TrimSpace(p.Name) == "":
			return File{}, fmt.Errorf("towns: %s: feature %d (%s) has no name", name, i, p.Geoid)
		case !newEngland[p.State]:
			return File{}, fmt.Errorf("towns: %s: feature %d (%s): %q is not a New England state", name, i, p.Geoid, p.State)
		case len(f.Geometry) == 0 || string(f.Geometry) == "null":
			return File{}, fmt.Errorf("towns: %s: feature %d (%s) has no geometry", name, i, p.Geoid)
		case seen[p.Geoid]:
			return File{}, fmt.Errorf("towns: %s: the geoid %s occurs twice", name, p.Geoid)
		}
		var g struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(f.Geometry, &g); err != nil || (g.Type != "Polygon" && g.Type != "MultiPolygon") {
			return File{}, fmt.Errorf("towns: %s: feature %d (%s): the geometry type %q is not Polygon or MultiPolygon", name, i, p.Geoid, g.Type)
		}
		seen[p.Geoid] = true
		out.Towns = append(out.Towns, Town{
			Geoid:      p.Geoid,
			Name:       p.Name,
			State:      p.State,
			LSAD:       p.LSAD,
			NameLSAD:   p.NameLSAD,
			CensusKind: deriveCensusKind(p.Name, p.NameLSAD, p.LSAD),
			Coastal:    p.Coastal,
			Geometry:   f.Geometry,
		})
	}
	if err := assignSuggestedSlugs(out.Towns); err != nil {
		return File{}, fmt.Errorf("towns: %s: %w", name, err)
	}
	return out, nil
}

// ReadPair decodes and verifies a town file and its matching display file.
// Both files must hold the same geoids, names, and states. The returned SHA256
// hashes both file digests together so a change to either file triggers an import.
func ReadPair(fsys fs.FS, name, displayName string) (File, error) {
	geomFile, err := Read(fsys, name)
	if err != nil {
		return File{}, err
	}
	displayFile, err := Read(fsys, displayName)
	if err != nil {
		return File{}, err
	}
	if len(geomFile.Towns) != len(displayFile.Towns) {
		return File{}, fmt.Errorf("towns: %s has %d towns, but %s has %d", name, len(geomFile.Towns), displayName, len(displayFile.Towns))
	}
	displayByGeoid := make(map[string]Town, len(displayFile.Towns))
	for _, dt := range displayFile.Towns {
		displayByGeoid[dt.Geoid] = dt
	}
	for i := range geomFile.Towns {
		gt := &geomFile.Towns[i]
		dt, ok := displayByGeoid[gt.Geoid]
		if !ok {
			return File{}, fmt.Errorf("towns: %s is missing geoid %s from %s", displayName, gt.Geoid, name)
		}
		if dt.Name != gt.Name || dt.State != gt.State {
			return File{}, fmt.Errorf("towns: %s and %s disagree on %s (%s %s vs %s %s)",
				name, displayName, gt.Geoid, gt.Name, gt.State, dt.Name, dt.State)
		}
		gt.DisplayGeometry = dt.Geometry
	}
	combined := sha256.Sum256([]byte(geomFile.SHA256 + "\n" + displayFile.SHA256))
	geomFile.SHA256 = hex.EncodeToString(combined[:])
	return geomFile, nil
}

// slugifyPart normalizes one slug segment: lowercases, strips apostrophes, and turns non-alphanumeric runs into hyphens.
func slugifyPart(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "'", "")
	s = strings.ReplaceAll(s, "\u2019", "")
	s = nonSlugRe.ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

// joinSlug joins non-empty parts with hyphens and keeps the result within maxSlugLen while preserving the last part.
func joinSlug(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	if len(kept) == 0 {
		return ""
	}
	joined := strings.Join(kept, "-")
	if len(joined) <= maxSlugLen {
		return joined
	}
	last := kept[len(kept)-1]
	if len(kept) == 1 || len(last)+1 >= maxSlugLen {
		return strings.TrimRight(last[:min(len(last), maxSlugLen)], "-")
	}
	prefix := strings.Join(kept[:len(kept)-1], "-")
	budget := maxSlugLen - 1 - len(last)
	prefix = strings.TrimRight(prefix[:min(len(prefix), budget)], "-")
	if prefix == "" {
		return last
	}
	return prefix + "-" + last
}

// deriveCensusKind extracts the Census subdivision kind from namelsad, falling back to lsadKinds when name differs.
func deriveCensusKind(name, namelsad, lsad string) string {
	prefix := name + " "
	if strings.HasPrefix(namelsad, prefix) {
		if kind := strings.TrimSpace(namelsad[len(prefix):]); kind != "" {
			return kind
		}
	}
	return lsadKinds[lsad]
}

// assignSuggestedSlugs assigns a unique, town-shaped SuggestedSlug to every town in list.
// Tier 1 uses name-st; Tier 2 uses name-kind-st on state collisions; Tier 3 appends the 10-digit geoid.
func assignSuggestedSlugs(list []Town) error {
	nameParts := make([]string, len(list))
	stateParts := make([]string, len(list))
	t1 := make([]string, len(list))
	t1Count := make(map[string]int, len(list))

	for i, tw := range list {
		nameParts[i] = slugifyPart(tw.Name)
		if nameParts[i] == "" {
			nameParts[i] = tw.Geoid
		}
		stateParts[i] = slugifyPart(tw.State)
		t1[i] = joinSlug(nameParts[i], stateParts[i])
		t1Count[t1[i]]++
	}

	used := make(map[string]bool, len(list))
	for i := range list {
		if t1Count[t1[i]] == 1 && tenancy.TownShaped(t1[i]) {
			list[i].SuggestedSlug = t1[i]
			used[t1[i]] = true
		}
	}

	t2 := make([]string, len(list))
	t2Count := make(map[string]int)
	for i, tw := range list {
		if list[i].SuggestedSlug != "" {
			continue
		}
		if kindPart := slugifyPart(tw.CensusKind); kindPart != "" {
			t2[i] = joinSlug(nameParts[i], kindPart, stateParts[i])
			t2Count[t2[i]]++
		}
	}

	for i := range list {
		if list[i].SuggestedSlug != "" {
			continue
		}
		if t2[i] != "" && t2Count[t2[i]] == 1 && !used[t2[i]] && tenancy.TownShaped(t2[i]) {
			list[i].SuggestedSlug = t2[i]
			used[t2[i]] = true
		}
	}

	for i, tw := range list {
		if list[i].SuggestedSlug != "" {
			continue
		}
		base := t1[i]
		if t2[i] != "" {
			base = t2[i]
		}
		s := joinSlug(base, tw.Geoid)
		if !tenancy.TownShaped(s) {
			return fmt.Errorf("suggested slug %q for %s (%s) is not town-shaped", s, tw.Name, tw.Geoid)
		}
		if used[s] {
			return fmt.Errorf("duplicate suggested slug %q for %s (%s)", s, tw.Name, tw.Geoid)
		}
		list[i].SuggestedSlug = s
		used[s] = true
	}
	return nil
}

// Beginner starts a transaction: *pgx.Conn and *pgxpool.Pool both do.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Result says what Sync did.
type Result struct {
	Changed bool   // true when Sync imported the file; false when the file was imported before
	Towns   int    // the number of towns in the file
	SHA256  string // the SHA-256 of the file
}

// batchSize is the number of towns in one upsert statement (about 1 MB of GeoJSON).
const batchSize = 200

func syncFile(ctx context.Context, db Beginner, f File, label string) (Result, error) {
	res := Result{Towns: len(f.Towns), SHA256: f.SHA256}
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		q := gen.New(tx)
		last, err := q.GetTownsImportHash(ctx)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("read the last import: %w", err)
		}
		if last == f.SHA256 {
			return nil
		}
		for start := 0; start < len(f.Towns); start += batchSize {
			batch := f.Towns[start:min(start+batchSize, len(f.Towns))]
			p := gen.UpsertTownsParams{
				Geoids:         make([]string, 0, len(batch)),
				Names:          make([]string, 0, len(batch)),
				States:         make([]string, 0, len(batch)),
				CensusKinds:    make([]string, 0, len(batch)),
				SuggestedSlugs: make([]string, 0, len(batch)),
				Coastals:       make([]bool, 0, len(batch)),
				Geoms:          make([]string, 0, len(batch)),
				DisplayGeoms:   make([]string, 0, len(batch)),
			}
			for _, t := range batch {
				display := t.DisplayGeometry
				if len(display) == 0 {
					display = t.Geometry
				}
				p.Geoids = append(p.Geoids, t.Geoid)
				p.Names = append(p.Names, t.Name)
				p.States = append(p.States, t.State)
				p.CensusKinds = append(p.CensusKinds, t.CensusKind)
				p.SuggestedSlugs = append(p.SuggestedSlugs, t.SuggestedSlug)
				p.Coastals = append(p.Coastals, t.Coastal)
				p.Geoms = append(p.Geoms, string(t.Geometry))
				p.DisplayGeoms = append(p.DisplayGeoms, string(display))
			}
			if err := q.UpsertTowns(ctx, p); err != nil {
				return fmt.Errorf("upsert towns %d to %d: %w", start+1, start+len(batch), err)
			}
		}
		res.Changed = true
		return q.SetTownsImportHash(ctx, gen.SetTownsImportHashParams{
			Sha256:    f.SHA256,
			TownCount: int32(len(f.Towns)), // #nosec G115 -- Read refuses more than maxTowns (10000) towns
		})
	})
	if err != nil {
		return Result{}, fmt.Errorf("towns: import %s: %w", label, err)
	}
	return res, nil
}

// Sync imports a single town file into the towns table in one transaction.
// It uses the same geometry for both geom and display_geom.
func Sync(ctx context.Context, db Beginner, fsys fs.FS, name string) (Result, error) {
	f, err := Read(fsys, name)
	if err != nil {
		return Result{}, err
	}
	return syncFile(ctx, db, f, name)
}

// SyncPair imports a town file and its matching display file in one transaction.
// When the combined SHA-256 equals the last import, it changes nothing.
func SyncPair(ctx context.Context, db Beginner, fsys fs.FS, name, displayName string) (Result, error) {
	f, err := ReadPair(fsys, name, displayName)
	if err != nil {
		return Result{}, err
	}
	return syncFile(ctx, db, f, name+"+"+displayName)
}

// SyncURL connects to databaseURL (the owner, as /migrate does) and imports the embedded files.
func SyncURL(ctx context.Context, databaseURL string) (Result, error) {
	conn, err := pgx.Connect(ctx, databaseURL)
	if err != nil {
		return Result{}, fmt.Errorf("towns: connect: %w", err)
	}
	defer conn.Close(ctx)
	return SyncPair(ctx, conn, Data, FileName, DisplayFileName)
}
