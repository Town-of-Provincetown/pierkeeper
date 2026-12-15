package inventory

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/db/gen"
	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/pgerr"
)

// A unit code is the town's own identity for a unit: the number on the sticker and in the
// office ("097"). Only a unit has a code. A non-empty code is unique in a municipality; the
// partial unique index inventory_nodes_tenant_code_key (migration 0080) is the backstop.

// MaxCodeLen is the most characters in a unit code.
const MaxCodeLen = 50

// codeIndex is the unique index on (tenant_id, code).
const codeIndex = "inventory_nodes_tenant_code_key"

// ErrCodeTaken: another unit of the municipality already uses the code. A *FieldError with
// field "code" wraps it; the API answers 409.
var ErrCodeTaken = errors.New("inventory code in use")

// cleanCode trims a code and refuses one that is too long.
func cleanCode(s string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > MaxCodeLen {
		return "", invalid("code", fmt.Sprintf("Use a code of %d characters or fewer.", MaxCodeLen))
	}
	return s, nil
}

// codeTaken is the refusal for a code that another unit uses. holder is that unit's label
// ("Ryder St. › 097"); "" when it is not known.
func codeTaken(code, holder string) error {
	if holder == "" {
		holder = "another unit"
	}
	return &FieldError{Field: "code", Err: ErrCodeTaken,
		Message: fmt.Sprintf("Code %s is already used by %s.", code, holder)}
}

// checkCodesFree refuses (ErrCodeTaken) when a node other than self already uses one of the
// codes. Empty codes are skipped. self may be uuid.Nil.
func checkCodesFree(ctx context.Context, q *gen.Queries, self uuid.UUID, codes ...string) error {
	list := make([]string, 0, len(codes))
	for _, c := range codes {
		if c != "" {
			list = append(list, c)
		}
	}
	if len(list) == 0 {
		return nil
	}
	row, err := q.FirstInventoryCodeTaken(ctx, gen.FirstInventoryCodeTakenParams{Codes: list, Self: self})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	label, err := nodeLabel(ctx, q, row.ID)
	if err != nil {
		return err
	}
	return codeTaken(row.Code, label)
}

// nodeLabel names a node as people read it: its path with a unit's code in place of its name,
// without the root when the path is long ("Ryder St. › 097", "Kayak racks › 097").
func nodeLabel(ctx context.Context, q *gen.Queries, id uuid.UUID) (string, error) {
	labels, err := q.InventoryNodeLabels(ctx, id)
	if err != nil {
		return "", err
	}
	if len(labels) > 2 {
		labels = labels[1:]
	}
	return strings.Join(labels, " › "), nil
}

// mapCodeViolation turns a unique-index violation on the code (two writers raced past the
// check) into the ErrCodeTaken refusal. Any other error passes through.
func mapCodeViolation(err error, code string) error {
	if err != nil && pgerr.IsConstraint(err, codeIndex) {
		return codeTaken(code, "")
	}
	return err
}

// codeSequence is the codes of a bulk row: start, start+1, … count codes. start must be
// digits only. The width of start is kept with leading zeros ("0097" → "0098", "240" →
// "241"); a code that needs more digits grows ("99" → "100").
func codeSequence(start string, count int) ([]string, error) {
	start = strings.TrimSpace(start)
	if start == "" {
		return nil, nil
	}
	for _, r := range start {
		if r < '0' || r > '9' {
			return nil, invalid("codeStart", fmt.Sprintf("The first code %q must use digits only, like 097.", start))
		}
	}
	n, ok := new(big.Int).SetString(start, 10)
	if !ok {
		return nil, invalid("codeStart", fmt.Sprintf("The first code %q must use digits only, like 097.", start))
	}
	width := len(start)
	out := make([]string, 0, count)
	one := big.NewInt(1)
	for range count {
		s := n.String()
		if len(s) < width {
			s = strings.Repeat("0", width-len(s)) + s
		}
		if len(s) > MaxCodeLen {
			return nil, invalid("codeStart", fmt.Sprintf("The codes would be longer than %d characters.", MaxCodeLen))
		}
		out = append(out, s)
		n.Add(n, one)
	}
	return out, nil
}
