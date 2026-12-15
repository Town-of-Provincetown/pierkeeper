// Command diffcover measures the share of added lines that tests cover.
//
// It runs `git diff -U0 --no-color --no-renames <base> <head>` in -repo, reads
// a Go coverprofile (-go) and an lcov file (-lcov), and writes a Markdown
// report. It exits 1 when executable lines were added and less than -min
// percent of them are covered, and 2 on a usage or parse error.
//
//	go run ./cmd/diffcover -repo .. -base origin/staging -go coverage.out -lcov ../web/coverage/lcov.info
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Town-of-Provincetown/pierkeeper/backend/internal/diffcover"
)

// maxFiles is the most files the report lists.
const maxFiles = 50

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Getenv))
}

func run(args []string, stdout io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("diffcover", flag.ContinueOnError)
	fs.SetOutput(stdout)
	base := fs.String("base", "", "the base revision of the diff (required)")
	head := fs.String("head", "HEAD", "the head revision of the diff")
	goProfile := fs.String("go", "", "a Go coverprofile (optional)")
	lcov := fs.String("lcov", "", "an lcov file (optional)")
	lcovRoot := fs.String("lcov-root", "web", "the directory, relative to -repo, that relative lcov paths start from")
	module := fs.String("module", "github.com/Town-of-Provincetown/pierkeeper/backend", "the Go module path")
	moduleDir := fs.String("module-dir", "backend", "the directory of the Go module, relative to -repo")
	min := fs.Float64("min", 80, "the minimum percent of executable added lines that tests must cover")
	repo := fs.String("repo", ".", "the root of the git repository")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *base == "" {
		fmt.Fprintln(stdout, "diffcover: -base is required")
		fs.Usage()
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stdout, "diffcover: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}

	repoAbs, err := filepath.Abs(*repo)
	if err != nil {
		fmt.Fprintf(stdout, "diffcover: %v\n", err)
		return 2
	}
	diff, err := gitDiff(repoAbs, *base, *head)
	if err != nil {
		fmt.Fprintf(stdout, "diffcover: %v\n", err)
		return 2
	}
	added, err := diffcover.ParseUnifiedDiff(bytes.NewReader(diff))
	if err != nil {
		fmt.Fprintf(stdout, "diffcover: read the diff: %v\n", err)
		return 2
	}

	cov := diffcover.Coverage{}
	var notes []string
	measureGo, measureTS := *goProfile != "", *lcov != ""
	if measureGo {
		c, err := parseFile(*goProfile, func(r io.Reader) (diffcover.Coverage, error) {
			return diffcover.ParseGoProfile(r, *module, *moduleDir)
		})
		if err != nil {
			fmt.Fprintf(stdout, "diffcover: %v\n", err)
			return 2
		}
		cov.Merge(c)
	} else {
		notes = append(notes, "Go files are not measured (no -go profile).")
	}
	if measureTS {
		c, err := parseFile(*lcov, func(r io.Reader) (diffcover.Coverage, error) {
			return diffcover.ParseLcov(r, *lcovRoot, repoAbs)
		})
		if err != nil {
			fmt.Fprintf(stdout, "diffcover: %v\n", err)
			return 2
		}
		cov.Merge(c)
	} else {
		notes = append(notes, "TypeScript files are not measured (no -lcov file).")
	}

	exclude := func(p string) bool {
		if diffcover.DefaultExclude(p) {
			return true
		}
		isGo := strings.HasSuffix(p, ".go")
		return (isGo && !measureGo) || (!isGo && !measureTS)
	}
	rep := diffcover.Compute(added, cov, exclude)
	pass := rep.Passes(*min)
	md := markdown(rep, *base, *head, *min, pass, notes)
	fmt.Fprint(stdout, md)

	if path := getenv("GITHUB_STEP_SUMMARY"); path != "" {
		if err := appendFile(path, md); err != nil {
			fmt.Fprintf(stdout, "diffcover: write the step summary: %v\n", err)
		}
	}
	if !pass {
		return 1
	}
	return 0
}

func gitDiff(repo, base, head string) ([]byte, error) {
	cmd := exec.Command("git", "-C", repo, "diff", "-U0", "--no-color", "--no-renames", base, head, "--") // #nosec G204 -- CI tool; the revisions come from its own flags
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if _, ok := errors.AsType[*exec.ExitError](err); ok {
			return nil, fmt.Errorf("git diff %s %s: %s", base, head, strings.TrimSpace(stderr.String()))
		}
		return nil, fmt.Errorf("git diff %s %s: %w", base, head, err)
	}
	return out, nil
}

func parseFile(path string, parse func(io.Reader) (diffcover.Coverage, error)) (diffcover.Coverage, error) {
	f, err := os.Open(path) // #nosec G304 -- CI tool; the path is its own flag
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c, err := parse(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return c, nil
}

func appendFile(path, s string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) // #nosec G304 -- CI tool; GITHUB_STEP_SUMMARY
	if err != nil {
		return err
	}
	if _, err := f.WriteString(s); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func markdown(rep diffcover.Report, base, head string, min float64, pass bool, notes []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Diff coverage (%s..%s)\n\n", base, head)
	if rep.Total == 0 {
		b.WriteString("No executable lines were added.\n")
	} else {
		verdict := "Pass"
		if !pass {
			verdict = "Fail"
		}
		fmt.Fprintf(&b, "**%s:** %.1f%% of the added executable lines are covered (%d of %d). The minimum is %g%%.\n",
			verdict, rep.Percent(), rep.Covered, rep.Total, min)
	}
	for _, n := range notes {
		fmt.Fprintf(&b, "\n_%s_\n", n)
	}
	var withGaps []diffcover.FileReport
	for _, f := range rep.Files {
		if len(f.Uncovered) > 0 {
			withGaps = append(withGaps, f)
		}
	}
	if len(withGaps) > 0 {
		b.WriteString("\nAdded lines that no test runs:\n\n")
		for i, f := range withGaps {
			if i == maxFiles {
				fmt.Fprintf(&b, "- and %d more files\n", len(withGaps)-maxFiles)
				break
			}
			fmt.Fprintf(&b, "- `%s`: lines %s\n", f.Path, diffcover.Ranges(f.Uncovered))
		}
	}
	b.WriteString("\n")
	return b.String()
}
