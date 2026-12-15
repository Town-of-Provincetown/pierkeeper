package inventory

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/slug"
)

// A slug is a tree's name in a URL ("Kayak racks" → kayak-racks), like a permit type's.
// Only a root has a slug; a group or a unit keeps ''. A non-empty slug is unique in a
// municipality; the partial unique index inventory_nodes_tenant_slug_key (migration 0081)
// is the backstop. Renaming a root never changes its slug.

// MaxSlugLen is the most characters in a slug.
const MaxSlugLen = 80

// slugIndex is the unique index on (tenant_id, slug).
const slugIndex = "inventory_nodes_tenant_slug_key"

// ErrSlugTaken: another tree of the municipality already uses the slug. A *FieldError wraps
// it; the API answers 409.
var ErrSlugTaken = errors.New("inventory slug in use")

// cleanSlug normalizes a supplied slug (trimmed, lowercase) and refuses one that is
// malformed or too long. field names the input ("slug" or "rootSlug").
func cleanSlug(field, s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if !slug.Valid(s) {
		return "", invalid(field, "Use lowercase letters, digits and single hyphens for the link, like kayak-racks.")
	}
	if len(s) > MaxSlugLen {
		return "", invalid(field, fmt.Sprintf("Use a link of %d characters or fewer.", MaxSlugLen))
	}
	return s, nil
}

// slugBase is the slug derived from a name, at most MaxSlugLen characters. A name with no
// letter or digit gives "inventory".
func slugBase(name string) string {
	s := slug.Slugify(name)
	if !strings.ContainsFunc(strings.ToLower(name), func(r rune) bool { return (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') }) {
		s = "inventory"
	}
	return truncSlug(s, MaxSlugLen)
}

// truncSlug cuts a slug to n characters without a trailing hyphen.
func truncSlug(s string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	return strings.TrimRight(s, "-")
}

// slugTaken is the refusal for a slug that another tree uses. holder is that tree's name; ""
// when it is not known. A name that ends in "." ("Ryder St.") loses that period, so the
// sentence does not end in "..".
func slugTaken(field, s, holder string) error {
	holder = strings.TrimSuffix(holder, ".")
	if holder == "" {
		holder = "another inventory"
	}
	return &FieldError{Field: field, Err: ErrSlugTaken,
		Message: fmt.Sprintf("%s is already used by %s.", s, holder)}
}

// checkSlugFree refuses (ErrSlugTaken) when a root other than self uses the slug. self may be
// uuid.Nil.
func checkSlugFree(ctx context.Context, q *gen.Queries, field string, self uuid.UUID, s string) error {
	row, err := q.InventorySlugTaken(ctx, gen.InventorySlugTakenParams{Slug: s, Self: self})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return slugTaken(field, s, row.Name)
}

// deriveSlug is a free slug for a new root named name: the name's slug, else with -2, -3, …
// appended. The caller holds the municipality's root-order lock, so two new roots cannot
// take the same slug.
func deriveSlug(ctx context.Context, q *gen.Queries, name string) (string, error) {
	base := slugBase(name)
	cand := base
	for i := 2; ; i++ {
		_, err := q.InventorySlugTaken(ctx, gen.InventorySlugTakenParams{Slug: cand, Self: uuid.Nil})
		if errors.Is(err, pgx.ErrNoRows) {
			return cand, nil
		}
		if err != nil {
			return "", err
		}
		suffix := "-" + strconv.Itoa(i)
		cand = truncSlug(base, MaxSlugLen-len(suffix)) + suffix
	}
}

// rootSlug resolves the slug of a new root: a supplied one is checked and must be free; an
// empty one is derived from the name. field names the input.
func rootSlug(ctx context.Context, q *gen.Queries, field, supplied, name string) (string, error) {
	if supplied == "" {
		return deriveSlug(ctx, q, name)
	}
	if err := checkSlugFree(ctx, q, field, uuid.Nil, supplied); err != nil {
		return "", err
	}
	return supplied, nil
}

// mapSlugViolation turns a unique-index violation on the slug (two writers raced past the
// check) into the ErrSlugTaken refusal. Any other error passes through.
func mapSlugViolation(err error, field, s string) error {
	if err != nil && pgerr.IsConstraint(err, slugIndex) {
		return slugTaken(field, s, "")
	}
	return err
}

// optionalSlug cleans a supplied slug; "" (omitted) stays "".
func optionalSlug(field, s string) (string, error) {
	if strings.TrimSpace(s) == "" {
		return "", nil
	}
	return cleanSlug(field, s)
}
