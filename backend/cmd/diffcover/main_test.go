package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/diffcover"
)

const mod = "github.com/Town-of-Provincetown/pierkeeper/backend"

// gitRepo makes a repo with two commits. The second commit adds lines 4-6 to
// backend/internal/x/x.go, adds web/src/a.ts, and adds a test file.
func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal("git is not on PATH")
	}
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "core.hooksPath=/dev/null", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+dir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(p, s string) {
		t.Helper()
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-q", "-b", "main")
	write("backend/internal/x/x.go", "package x\n\nfunc A() {}\n")
	write("README.md", "hello\n")
	git("add", ".")
	git("commit", "-q", "-m", "one")
	write("backend/internal/x/x.go", "package x\n\nfunc A() {}\nfunc B() int {\n\treturn 1\n}\n")
	write("backend/internal/x/x_test.go", "package x\n")
	write("web/src/a.ts", "export const a = 1;\nexport const b = 2;\n")
	write("README.md", "hello\nworld\n")
	git("add", ".")
	git("commit", "-q", "-m", "two")
	return dir
}

func writeFile(t *testing.T, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func noEnv(string) string { return "" }

func TestRunPassAndFail(t *testing.T) {
	repo := gitRepo(t)
	// Lines 4-6 of x.go are added. Line 4-6 is one block; line 5 is a second.
	covered := writeFile(t, "mode: set\n"+mod+"/internal/x/x.go:3.10,3.12 0 1\n"+mod+"/internal/x/x.go:4.14,6.2 1 1\n")
	uncovered := writeFile(t, "mode: set\n"+mod+"/internal/x/x.go:4.14,6.2 1 0\n")
	lcov := writeFile(t, "SF:src/a.ts\nDA:1,1\nDA:2,0\nend_of_record\n")

	var out bytes.Buffer
	if code := run([]string{"-repo", repo, "-base", "HEAD~1", "-go", covered}, &out, noEnv); code != 0 {
		t.Fatalf("exit %d, want 0\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "100.0%") || !strings.Contains(out.String(), "(3 of 3)") {
		t.Fatalf("report:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "TypeScript files are not measured") {
		t.Fatalf("want a note for the missing lcov file:\n%s", out.String())
	}

	out.Reset()
	if code := run([]string{"-repo", repo, "-base", "HEAD~1", "-go", uncovered}, &out, noEnv); code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "`backend/internal/x/x.go`: lines 4-6") {
		t.Fatalf("report:\n%s", out.String())
	}

	// Go 3 of 3 + TypeScript 1 of 2 = 4 of 5 = exactly 80%: it passes.
	out.Reset()
	if code := run([]string{"-repo", repo, "-base", "HEAD~1", "-go", covered, "-lcov", lcov}, &out, noEnv); code != 0 {
		t.Fatalf("exit %d, want 0\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "(4 of 5)") || !strings.Contains(out.String(), "`web/src/a.ts`: lines 2") {
		t.Fatalf("report:\n%s", out.String())
	}
	out.Reset()
	if code := run([]string{"-repo", repo, "-base", "HEAD~1", "-go", covered, "-lcov", lcov, "-min", "81"}, &out, noEnv); code != 1 {
		t.Fatalf("exit %d, want 1 at -min 81\n%s", code, out.String())
	}
}

func TestRunNoProfiles(t *testing.T) {
	repo := gitRepo(t)
	summary := filepath.Join(t.TempDir(), "summary.md")
	env := func(k string) string {
		if k == "GITHUB_STEP_SUMMARY" {
			return summary
		}
		return ""
	}
	var out bytes.Buffer
	if code := run([]string{"-repo", repo, "-base", "HEAD~1"}, &out, env); code != 0 {
		t.Fatalf("exit %d, want 0\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "No executable lines were added.") ||
		!strings.Contains(out.String(), "Go files are not measured") {
		t.Fatalf("report:\n%s", out.String())
	}
	got, err := os.ReadFile(summary)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != out.String() {
		t.Fatalf("the step summary differs from stdout:\n%s", got)
	}
}

func TestRunErrors(t *testing.T) {
	repo := gitRepo(t)
	bad := writeFile(t, "mode: set\nnot a profile line\n")
	tests := map[string][]string{
		"no base":        {"-repo", repo},
		"a bad flag":     {"-nope"},
		"extra argument": {"-repo", repo, "-base", "HEAD~1", "extra"},
		"a bad revision": {"-repo", repo, "-base", "no-such-rev"},
		"a missing file": {"-repo", repo, "-base", "HEAD~1", "-go", filepath.Join(repo, "missing.out")},
		"a bad profile":  {"-repo", repo, "-base", "HEAD~1", "-go", bad},
		"a bad lcov":     {"-repo", repo, "-base", "HEAD~1", "-lcov", writeFile(t, "DA:1,1\n")},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			if code := run(args, &out, noEnv); code != 2 {
				t.Fatalf("exit %d, want 2\n%s", code, out.String())
			}
		})
	}
}

func TestMarkdownLimitsFiles(t *testing.T) {
	var rep diffcover.Report
	for i := range 60 {
		rep.Files = append(rep.Files, diffcover.FileReport{Path: fmt.Sprintf("f%02d.go", i), Total: 1, Uncovered: []int{1}})
		rep.Total++
	}
	md := markdown(rep, "a", "b", 80, false, nil)
	if strings.Contains(md, "f50.go") || !strings.Contains(md, "f49.go") {
		t.Fatalf("want the first 50 files only:\n%s", md)
	}
	if !strings.Contains(md, "and 10 more files") || !strings.Contains(md, "**Fail:**") {
		t.Fatalf("markdown:\n%s", md)
	}
}
