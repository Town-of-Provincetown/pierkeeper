package applications

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// TestMapCreatePermitErr: the database guard for one active permit per unit answers like the
// in-transaction check (ErrSpotUnavailable), and a duplicate number stays ErrPermitNumberTaken.
func TestMapCreatePermitErr(t *testing.T) {
	plain := errors.New("boom")
	cases := []struct {
		name string
		in   error
		want error
	}{
		{"unit taken in a race", &pgconn.PgError{Code: "23505", ConstraintName: "permits_active_unit_key"}, ErrSpotUnavailable},
		{"duplicate permit number", &pgconn.PgError{Code: "23505", ConstraintName: "permits_tenant_number_key"}, ErrPermitNumberTaken},
		{"another error", plain, plain},
	}
	for _, tc := range cases {
		if got := mapCreatePermitErr(tc.in); !errors.Is(got, tc.want) {
			t.Fatalf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestMapRenewPermitErr pins the renewal backstop: a lost status race or a unit clash is a
// 409 (ErrNotRenewable), never a raw 500.
func TestMapRenewPermitErr(t *testing.T) {
	if got := mapRenewPermitErr(pgx.ErrNoRows); !errors.Is(got, ErrNotRenewable) {
		t.Fatalf("no rows: got %v", got)
	}
	unit := &pgconn.PgError{Code: "23505", ConstraintName: "permits_active_unit_key"}
	if got := mapRenewPermitErr(unit); !errors.Is(got, ErrNotRenewable) {
		t.Fatalf("unit clash: got %v", got)
	}
	tenure := &pgconn.PgError{Code: "23505", ConstraintName: constraintActiveMooringTenure}
	if got := mapRenewPermitErr(tenure); !errors.Is(got, ErrNotRenewable) {
		t.Fatalf("tenure clash: got %v", got)
	}
	wrappedTenure := fmt.Errorf("%w: %w", ErrIllegalTransition, tenure)
	if got := mapRenewPermitErr(wrappedTenure); !errors.Is(got, ErrNotRenewable) {
		t.Fatalf("wrapped tenure clash: got %v", got)
	}
	other := errors.New("boom")
	if got := mapRenewPermitErr(other); got != other {
		t.Fatalf("other error must pass through, got %v", got)
	}
}
