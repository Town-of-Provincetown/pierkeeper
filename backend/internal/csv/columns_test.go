package csv_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/csv"
)

type sampleRow struct {
	Name  string
	Email string
	Role  string
}

func TestNewColumnSetValidation(t *testing.T) {
	if _, err := csv.NewColumnSet[sampleRow](); err == nil {
		t.Fatal("expected error for empty column set")
	}
	if _, err := csv.NewColumnSet(csv.Column[sampleRow]{Key: " ", Header: "Name", Value: func(r sampleRow) string { return r.Name }}); err == nil {
		t.Fatal("expected error for empty column key")
	}
	if _, err := csv.NewColumnSet(csv.Column[sampleRow]{Key: "name", Header: " ", Value: func(r sampleRow) string { return r.Name }}); err == nil {
		t.Fatal("expected error for empty column header")
	}
	if _, err := csv.NewColumnSet(csv.Column[sampleRow]{Key: "name", Header: "Name", Value: nil}); err == nil {
		t.Fatal("expected error for nil Value func")
	}
	if _, err := csv.NewColumnSet(
		csv.Column[sampleRow]{Key: "name", Header: "Name", Value: func(r sampleRow) string { return r.Name }},
		csv.Column[sampleRow]{Key: "name", Header: "Full Name", Value: func(r sampleRow) string { return r.Name }},
	); err == nil {
		t.Fatal("expected error for duplicate column key")
	}

	defer func() {
		if recover() == nil {
			t.Fatal("expected MustColumnSet to panic on invalid definition")
		}
	}()
	csv.MustColumnSet[sampleRow]()
}

func TestColumnSetResolveOrderingAndAllowlist(t *testing.T) {
	cs := csv.MustColumnSet(
		csv.Column[sampleRow]{Key: "name", Header: "Name", Value: func(r sampleRow) string { return r.Name }},
		csv.Column[sampleRow]{Key: "email", Header: "Email", Value: func(r sampleRow) string { return r.Email }},
		csv.Column[sampleRow]{Key: "role", Header: "Role", Value: func(r sampleRow) string { return r.Role }},
	)

	if keys := cs.Keys(); len(keys) != 3 || keys[0] != "name" || keys[1] != "email" || keys[2] != "role" {
		t.Fatalf("unexpected Keys: %v", keys)
	}

	// Default omits columns -> canonical order.
	defaults, err := cs.Resolve(nil)
	if err != nil {
		t.Fatalf("Resolve(nil): %v", err)
	}
	if len(defaults) != 3 || defaults[0].Key != "name" || defaults[1].Key != "email" || defaults[2].Key != "role" {
		t.Fatalf("unexpected default order: %+v", defaults)
	}

	// Reordered subset preserves caller order.
	reordered, err := cs.Resolve([]string{"role", "name"})
	if err != nil {
		t.Fatalf("Resolve(reordered): %v", err)
	}
	if len(reordered) != 2 || reordered[0].Key != "role" || reordered[1].Key != "name" {
		t.Fatalf("unexpected reordered columns: %+v", reordered)
	}

	// Reject unknown, empty, duplicate, non-ASCII, and overly long keys.
	badInputs := [][]string{
		{"ssn"},
		{""},
		{"name", "name"},
		{"name\x00"},
		{strings.Repeat("x", 41)},
	}
	for _, in := range badInputs {
		_, err := cs.Resolve(in)
		var ve *csv.ValidationError
		if !errors.As(err, &ve) {
			t.Fatalf("Resolve(%v): expected *ValidationError, got %v", in, err)
		}
		if ve.Field != "columns" || ve.Message == "" {
			t.Fatalf("Resolve(%v): unexpected ValidationError %+v", in, ve)
		}
	}
}
