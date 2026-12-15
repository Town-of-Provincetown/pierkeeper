package diffcover

import (
	"reflect"
	"strings"
	"testing"
)

func lines(ns ...int) map[int]bool {
	m := map[int]bool{}
	for _, n := range ns {
		m[n] = true
	}
	return m
}

func TestParseUnifiedDiff(t *testing.T) {
	tests := []struct {
		name string
		diff string
		want map[string]map[int]bool
	}{
		{
			name: "a changed file with two hunks",
			diff: `diff --git a/backend/x.go b/backend/x.go
index 1111111..2222222 100644
--- a/backend/x.go
+++ b/backend/x.go
@@ -3 +3,2 @@ func a() {
-	old()
+	new1()
+	new2()
@@ -10,2 +11,0 @@ func b() {
-	gone()
-	gone()
@@ -20,0 +20 @@ func c() {
+	added()
`,
			want: map[string]map[int]bool{"backend/x.go": lines(3, 4, 20)},
		},
		{
			name: "a new file",
			diff: `diff --git a/web/src/n.ts b/web/src/n.ts
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/web/src/n.ts
@@ -0,0 +1,3 @@
+export const a = 1;
+export const b = 2;
+export const c = 3;
\ No newline at end of file
`,
			want: map[string]map[int]bool{"web/src/n.ts": lines(1, 2, 3)},
		},
		{
			name: "a deleted file",
			diff: `diff --git a/old.go b/old.go
deleted file mode 100644
index 4444444..0000000
--- a/old.go
+++ /dev/null
@@ -1,2 +0,0 @@
-package old
-var x = 1
`,
			want: map[string]map[int]bool{},
		},
		{
			name: "a binary file",
			diff: `diff --git a/img.png b/img.png
new file mode 100644
index 0000000..5555555
Binary files /dev/null and b/img.png differ
diff --git a/a.go b/a.go
index 1..2 100644
--- a/a.go
+++ b/a.go
@@ -1,0 +2 @@
+var y = 2
`,
			want: map[string]map[int]bool{"a.go": lines(2)},
		},
		{
			// With --no-renames, git shows a rename as a deletion and a new file.
			name: "a renamed file",
			diff: `diff --git a/old/name.go b/old/name.go
deleted file mode 100644
index 6666666..0000000
--- a/old/name.go
+++ /dev/null
@@ -1,2 +0,0 @@
-package p
-func F() {}
diff --git a/new/name.go b/new/name.go
new file mode 100644
index 0000000..6666666
--- /dev/null
+++ b/new/name.go
@@ -0,0 +1,2 @@
+package p
+func F() {}
`,
			want: map[string]map[int]bool{"new/name.go": lines(1, 2)},
		},
		{
			name: "a quoted path",
			diff: `diff --git "a/sp ace.go" "b/sp ace.go"
--- "a/sp ace.go"
+++ "b/sp ace.go"
@@ -1 +1 @@
-a
+b
`,
			want: map[string]map[int]bool{"sp ace.go": lines(1)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseUnifiedDiff(strings.NewReader(tt.diff))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseUnifiedDiffBadHunk(t *testing.T) {
	_, err := ParseUnifiedDiff(strings.NewReader("+++ b/a.go\n@@ -1 +x @@\n"))
	if err == nil {
		t.Fatal("want an error for a bad hunk header")
	}
}

const mod = "github.com/Town-of-Provincetown/pierkeeper/backend"

func TestParseGoProfile(t *testing.T) {
	tests := []struct {
		name    string
		profile string
		want    Coverage
	}{
		{
			name: "set mode, a block over three lines",
			profile: `mode: set
` + mod + `/internal/x/x.go:3.10,5.2 2 1
` + mod + `/internal/x/x.go:7.10,8.2 1 0
`,
			want: Coverage{"backend/internal/x/x.go": {3: true, 4: true, 5: true, 7: false, 8: false}},
		},
		{
			name: "a block with no statements is not executable",
			profile: `mode: count
` + mod + `/a.go:1.1,2.2 0 5
`,
			want: Coverage{},
		},
		{
			name: "duplicate blocks: covered when any copy ran",
			profile: `mode: atomic
` + mod + `/a.go:4.1,4.20 1 0
` + mod + `/a.go:4.1,4.20 1 3
` + mod + `/a.go:6.1,6.20 1 2
` + mod + `/a.go:6.1,6.20 1 0
` + mod + `/a.go:8.1,8.20 1 0
` + mod + `/a.go:8.1,8.20 1 0
`,
			want: Coverage{"backend/a.go": {4: true, 6: true, 8: false}},
		},
		{
			name:    "a path outside the module stays as it is",
			profile: "mode: set\nother/b.go:1.1,1.5 1 1\n",
			want:    Coverage{"other/b.go": {1: true}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseGoProfile(strings.NewReader(tt.profile), mod, "backend")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseGoProfileBadLine(t *testing.T) {
	for _, p := range []string{"mode: set\nnocolon\n", "mode: set\na.go:x\n"} {
		if _, err := ParseGoProfile(strings.NewReader(p), mod, "backend"); err == nil {
			t.Fatalf("want an error for %q", p)
		}
	}
}

func TestParseLcov(t *testing.T) {
	in := `TN:
SF:src/lib/a.ts
DA:1,1
DA:2,0
DA:3,4,abcdef
end_of_record
SF:/repo/web/src/b.tsx
DA:5,0
end_of_record
SF:src/lib/a.ts
DA:2,1
end_of_record
`
	got, err := ParseLcov(strings.NewReader(in), "web", "/repo")
	if err != nil {
		t.Fatal(err)
	}
	want := Coverage{
		"web/src/lib/a.ts": {1: true, 2: true, 3: true},
		"web/src/b.tsx":    {5: false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestParseLcovErrors(t *testing.T) {
	for _, in := range []string{"DA:1,1\n", "SF:a.ts\nDA:1\n", "SF:a.ts\nDA:x,1\n"} {
		if _, err := ParseLcov(strings.NewReader(in), "web", "/repo"); err == nil {
			t.Fatalf("want an error for %q", in)
		}
	}
}

func TestDefaultExclude(t *testing.T) {
	tests := map[string]bool{
		"backend/internal/api/gen.go":             true,
		"backend/internal/db/gen/queries.sql.go":  true,
		"packages/core/src/generated/schema.ts":   true,
		"backend/internal/x/x_test.go":            true,
		"web/src/pages/A.test.tsx":                true,
		"web/src/lib/a.test.ts":                   true,
		"web/src/test/setup.ts":                   true,
		"backend/migrations/0001_init.up.sql":     true,
		"AGENTS.md":                               true,
		"backend/internal/api/router.go":          false,
		"web/src/pages/A.tsx":                     false,
		"packages/core/src/client.ts":             false,
		"backend/internal/diffcover/diffcover.go": false,
	}
	for p, want := range tests {
		if got := DefaultExclude(p); got != want {
			t.Errorf("DefaultExclude(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestCompute(t *testing.T) {
	added := map[string]map[int]bool{
		"a.go":      lines(1, 2, 3, 4, 10),
		"b.go":      lines(1),
		"a_test.go": lines(1),
		"c.go":      lines(7), // not in the coverage: not executable
	}
	cov := Coverage{
		"a.go":      {1: true, 2: false, 3: false, 4: true, 10: false},
		"b.go":      {1: true},
		"a_test.go": {1: false},
	}
	rep := Compute(added, cov, DefaultExclude)
	if rep.Covered != 3 || rep.Total != 6 {
		t.Fatalf("got %d of %d, want 3 of 6", rep.Covered, rep.Total)
	}
	if len(rep.Files) != 2 || rep.Files[0].Path != "a.go" || rep.Files[1].Path != "b.go" {
		t.Fatalf("files: %+v", rep.Files)
	}
	if got := Ranges(rep.Files[0].Uncovered); got != "2-3, 10" {
		t.Fatalf("ranges: %q", got)
	}
	if rep.Percent() != 50 {
		t.Fatalf("percent: %v", rep.Percent())
	}
}

func TestPassesThreshold(t *testing.T) {
	tests := []struct {
		covered, total int
		min            float64
		want           bool
	}{
		{4, 5, 80, true}, // exactly 80% passes
		{79, 100, 80, false},
		{0, 0, 80, true}, // no executable lines
		{0, 3, 0, true},
		{2, 3, 66.6, true},
		{2, 3, 66.7, false},
	}
	for _, tt := range tests {
		r := Report{Covered: tt.covered, Total: tt.total}
		if got := r.Passes(tt.min); got != tt.want {
			t.Errorf("%d of %d at %v: got %v, want %v", tt.covered, tt.total, tt.min, got, tt.want)
		}
	}
	if (Report{}).Percent() != 100 {
		t.Error("an empty report is 100 percent")
	}
}

func TestMerge(t *testing.T) {
	c := Coverage{"a.go": {1: false, 2: true}}
	c.Merge(Coverage{"a.go": {1: true, 2: false}, "b.ts": {3: false}})
	want := Coverage{"a.go": {1: true, 2: true}, "b.ts": {3: false}}
	if !reflect.DeepEqual(c, want) {
		t.Fatalf("got %v", c)
	}
}

func TestRanges(t *testing.T) {
	tests := map[string][]int{
		"":            nil,
		"5":           {5},
		"1-3":         {1, 2, 3},
		"1-2, 4, 6-8": {1, 2, 4, 6, 7, 8},
		"12-15, 40":   {12, 13, 14, 15, 40},
	}
	for want, in := range tests {
		if got := Ranges(in); got != want {
			t.Errorf("Ranges(%v) = %q, want %q", in, got, want)
		}
	}
}
