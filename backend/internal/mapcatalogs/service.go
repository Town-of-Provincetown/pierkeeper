package mapcatalogs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/authorityfacts"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/feed"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

var (
	ErrNotFound  = errors.New("mapcatalogs: not found")
	ErrDuplicate = errors.New("mapcatalogs: this catalog is already approved")
)

// refreshEvery is how old a catalog may be before the server reads it again.
const refreshEvery = 10 * time.Minute

// Actor is the person who makes a change (for the audit trail).
type Actor struct {
	UserID     uuid.UUID // the person record in the municipality; uuid.Nil for none
	IdentityID uuid.UUID
	Email      string
}

// Catalog is an approved catalog with its layers.
type Catalog struct {
	ID         uuid.UUID
	URL        string
	Title      string
	Layers     []Layer
	CheckedAt  time.Time
	CheckError string
}

// Choice is one layer that an admin can choose.
type Choice struct {
	CatalogID    uuid.UUID
	CatalogTitle string
	Layer        Layer
	Selected     bool
}

type Service struct {
	store *db.Store
	fetch Fetcher
}

func NewService(store *db.Store) *Service {
	return &Service{store: store, fetch: authorityfacts.NewSourceFetcher()}
}

// SetFetcher replaces the reader of public files (tests).
func (s *Service) SetFetcher(f Fetcher) { s.fetch = f }

func toCatalog(r gen.MapCatalog) (Catalog, error) {
	c := Catalog{ID: r.ID, URL: r.Url, Title: r.Title, CheckedAt: r.CheckedAt.Time, CheckError: r.CheckError}
	if err := json.Unmarshal(r.Layers, &c.Layers); err != nil {
		return Catalog{}, fmt.Errorf("mapcatalogs: layers of %s: %w", r.ID, err)
	}
	return c, nil
}

// List gives the approved catalogs.
func (s *Service) List(ctx context.Context) ([]Catalog, error) {
	rows, err := s.store.Queries().ListMapCatalogs(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Catalog, 0, len(rows))
	for _, r := range rows {
		c, err := toCatalog(r)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// Approve reads the list at this address and adds the catalog. A *ListError says what is wrong
// with the address.
func (s *Service) Approve(ctx context.Context, listURL string, a Actor) (Catalog, error) {
	listURL = strings.TrimSpace(listURL)
	title, layers, err := ReadList(ctx, s.fetch, listURL)
	if err != nil {
		return Catalog{}, err
	}
	raw, err := json.Marshal(layers)
	if err != nil {
		return Catalog{}, err
	}
	var row gen.MapCatalog
	err = s.store.WithTx(ctx, func(q *gen.Queries) error {
		if row, err = q.InsertMapCatalog(ctx, gen.InsertMapCatalogParams{Url: listURL, Title: title, Layers: raw}); err != nil {
			return err
		}
		return platformAudit(ctx, q, a, "map_catalog.approved", row)
	})
	if pgerr.IsUniqueViolation(err) {
		return Catalog{}, ErrDuplicate
	}
	if err != nil {
		return Catalog{}, err
	}
	return toCatalog(row)
}

// Remove takes the catalog and its layers off every map.
func (s *Service) Remove(ctx context.Context, id uuid.UUID, a Actor) error {
	err := s.store.WithTx(ctx, func(q *gen.Queries) error {
		row, err := q.DeleteMapCatalog(ctx, id)
		if err != nil {
			return err
		}
		return platformAudit(ctx, q, a, "map_catalog.removed", row)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func platformAudit(ctx context.Context, q *gen.Queries, a Actor, action string, c gen.MapCatalog) error {
	detail, err := json.Marshal(map[string]any{"catalog": c.ID, "title": c.Title, "url": c.Url})
	if err != nil {
		return err
	}
	return q.InsertPlatformAudit(ctx, gen.InsertPlatformAuditParams{
		ActorAdminID: pgUUID(a.IdentityID), ActorEmail: a.Email, Action: action, Detail: detail,
	})
}

func pgUUID(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: id != uuid.Nil} }

type layerKey struct {
	catalog uuid.UUID
	layer   string
}

// Choices gives every layer of the approved catalogs, and which ones this municipality shows.
func (s *Service) Choices(ctx context.Context, tid uuid.UUID) ([]Choice, error) {
	catalogs, err := s.List(ctx)
	if err != nil || len(catalogs) == 0 {
		return nil, err
	}
	selected := map[layerKey]bool{}
	err = s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		rows, err := q.ListTenantCatalogLayers(ctx, tid)
		for _, r := range rows {
			selected[layerKey{r.CatalogID, r.LayerID}] = true
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	var out []Choice
	for _, c := range catalogs {
		for _, l := range c.Layers {
			out = append(out, Choice{CatalogID: c.ID, CatalogTitle: c.Title, Layer: l, Selected: selected[layerKey{c.ID, l.ID}]})
		}
	}
	return out, nil
}

// Choose adds a layer to the map of the municipality, or takes it off. ErrNotFound means that no
// approved catalog has this layer now.
func (s *Service) Choose(ctx context.Context, tid, catalogID uuid.UUID, layerID string, on bool, a Actor) error {
	choices, err := s.Choices(ctx, tid)
	if err != nil {
		return err
	}
	title := ""
	for _, c := range choices {
		if c.CatalogID == catalogID && c.Layer.ID == layerID {
			title = c.Layer.Title
		}
	}
	if title == "" {
		return ErrNotFound
	}
	return s.store.WithTenantTx(ctx, tid, func(q *gen.Queries) error {
		var changed int64
		var err error
		action, words := "map_layer.added", " added the map layer "
		if on {
			changed, err = q.AddTenantCatalogLayer(ctx, gen.AddTenantCatalogLayerParams{TenantID: tid, CatalogID: catalogID, LayerID: layerID})
		} else {
			action, words = "map_layer.removed", " took off the map layer "
			changed, err = q.RemoveTenantCatalogLayer(ctx, gen.RemoveTenantCatalogLayerParams{TenantID: tid, CatalogID: catalogID, LayerID: layerID})
		}
		if err != nil || changed == 0 {
			return err
		}
		detail := map[string]any{"catalog": catalogID, "layer": layerID, "title": title}
		raw, err := json.Marshal(detail)
		if err != nil {
			return err
		}
		if err := q.InsertAdminAudit(ctx, gen.InsertAdminAuditParams{
			TenantID: tid, ActorUserID: pgUUID(a.UserID), ActorIdentityID: pgUUID(a.IdentityID),
			ActorEmail: a.Email, Action: action, Detail: raw,
		}); err != nil {
			return err
		}
		return feed.RecordActing(ctx, q, tid, feed.Event{Kind: "setup.map_layer", Link: "/console/harbor", Detail: detail},
			func(actor string) string { return actor + words + title })
	})
}

// Run reads the catalogs again until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		if err := s.RefreshStale(ctx, time.Now().Add(-refreshEvery)); err != nil {
			slog.ErrorContext(ctx, "mapcatalogs: refresh", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RefreshStale reads again every catalog last read before this time. When a read fails, the last
// good copy stays and the console shows the reason.
func (s *Service) RefreshStale(ctx context.Context, before time.Time) error {
	rows, err := s.store.Queries().ClaimStaleMapCatalogs(ctx, pgtype.Timestamptz{Time: before, Valid: true})
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range rows {
		title, layers, err := ReadList(ctx, s.fetch, r.Url)
		if err != nil {
			slog.WarnContext(ctx, "mapcatalogs: read catalog", "url", r.Url, "err", err)
			errs = append(errs, s.store.Queries().SaveMapCatalogError(ctx, gen.SaveMapCatalogErrorParams{ID: r.ID, CheckError: err.Error()}))
			continue
		}
		raw, err := json.Marshal(layers)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, s.store.Queries().SaveMapCatalogRead(ctx, gen.SaveMapCatalogReadParams{ID: r.ID, Title: title, Layers: raw}))
	}
	return errors.Join(errs...)
}
