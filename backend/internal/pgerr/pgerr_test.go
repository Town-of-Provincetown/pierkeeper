package pgerr

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestIsUniqueViolation(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "unique violation 23505",
			err:  &pgconn.PgError{Code: "23505"},
			want: true,
		},
		{
			name: "foreign key violation 23503",
			err:  &pgconn.PgError{Code: "23503"},
			want: false,
		},
		{
			name: "plain error",
			err:  errors.New("x"),
			want: false,
		},
		{
			name: "nil",
			err:  nil,
			want: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := IsUniqueViolation(tc.err)
			if got != tc.want {
				t.Errorf("IsUniqueViolation(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestIsForeignKeyViolation(t *testing.T) {
	if !IsForeignKeyViolation(&pgconn.PgError{Code: "23503"}) {
		t.Error("23503 should be a foreign-key violation")
	}
	if IsForeignKeyViolation(&pgconn.PgError{Code: "23505"}) {
		t.Error("23505 is a unique violation, not FK")
	}
	if IsForeignKeyViolation(errors.New("x")) || IsForeignKeyViolation(nil) {
		t.Error("plain/nil errors are not FK violations")
	}
}

func TestIsLockConflict(t *testing.T) {
	for code, want := range map[string]bool{"40P01": true, "55P03": true, "23505": false} {
		if got := IsLockConflict(fmt.Errorf("move records: %w", &pgconn.PgError{Code: code})); got != want {
			t.Errorf("IsLockConflict(%s) = %v, want %v", code, got, want)
		}
	}
	if IsLockConflict(errors.New("x")) || IsLockConflict(nil) {
		t.Error("plain/nil errors are not lock conflicts")
	}
}

func TestIsConstraint(t *testing.T) {
	err := &pgconn.PgError{Code: "23514", ConstraintName: "charges_no_active_checkout"}
	if !IsConstraint(err, "charges_no_active_checkout") {
		t.Fatal("named constraint should match")
	}
	if IsConstraint(err, "something_else") || IsConstraint(errors.New("x"), "charges_no_active_checkout") {
		t.Fatal("wrong/plain errors must not match")
	}
}

func TestIsPgError(t *testing.T) {
	if !IsPgError(&pgconn.PgError{Code: "XX000"}) || IsPgError(errors.New("x")) || IsPgError(nil) {
		t.Fatal("IsPgError: want true only for a server error")
	}
}
