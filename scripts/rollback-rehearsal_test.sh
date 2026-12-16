#!/usr/bin/env bash
# Test scripts/rollback-rehearsal.sh across all rollback scenarios and run
# regression tests for scripts/rollback_test.sh and scripts/promote-alpha_test.sh.
set -euo pipefail

script_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
rehearsal="$script_dir/rollback-rehearsal.sh"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# 1. Verify --help exits 0 and documents required flags.
help_out=$(/bin/bash "$rehearsal" --help)
printf '%s\n' "$help_out" | grep -Fq -- "--scenario"
printf '%s\n' "$help_out" | grep -Fq -- "--report-file"
printf '%s\n' "$help_out" | grep -Fq -- "hold-release"
echo "ok   --help"

# 2. Verify invalid scenario fails non-zero.
if /bin/bash "$rehearsal" --scenario bogus >/dev/null 2>&1; then
  echo "FAIL invalid --scenario should exit non-zero" >&2
  exit 1
fi
echo "ok   invalid scenario rejected"

# 3. Run all 4 scenarios and verify report contents and exit code.
report_all="$tmp/rehearsal-all.md"
/bin/bash "$rehearsal" --scenario all --report-file "$report_all"
test -s "$report_all"

grep -Fq "Overall Result:** \`PASS\`" "$report_all"
grep -Fq "Live Infrastructure Touched:** None" "$report_all"
grep -Fq "Scenario: \`healthy\` — PASS" "$report_all"
grep -Fq "Scenario: \`unhealthy\` — PASS" "$report_all"
grep -Fq "Scenario: \`incompatible\` — PASS" "$report_all"
grep -Fq "Scenario: \`hold-release\` — PASS" "$report_all"
grep -Fq "Candidate SHA" "$report_all"
grep -Fq "Previous SHA" "$report_all"
grep -Fq "Restored / Final Production SHA" "$report_all"
grep -Fq "Hold Tag State" "$report_all"
grep -Fq "Compatibility Check" "$report_all"
grep -Fq "Recovery Steps" "$report_all"
grep -Fq "release-mode=rollback" "$report_all"
grep -Fq "Manual database compatibility review or backup restore required" "$report_all"
echo "ok   --scenario all report and assertions"

# 4. Verify single-scenario execution writes only that scenario.
report_unhealthy="$tmp/rehearsal-unhealthy.md"
/bin/bash "$rehearsal" --scenario unhealthy --report-file "$report_unhealthy"
grep -Fq "Scenario: \`unhealthy\` — PASS" "$report_unhealthy"
if grep -Fq "Scenario: \`healthy\`" "$report_unhealthy"; then
  echo "FAIL single-scenario report included unexpected scenario" >&2
  exit 1
fi
echo "ok   --scenario unhealthy isolation"

# 5. Verify report contains no credential/secret patterns.
secret_re="(BEGIN [A-Z ]*PRIVATE ""KEY|sk_""live_|rk_""live_|postgres""://[^ ]+:[^ @]+@)"
if grep -Eiq "$secret_re" "$report_all"; then
  echo "FAIL report contains secret-like pattern" >&2
  exit 1
fi
echo "ok   report sanitization"

# 6. Verify relative --report-file paths with spaces from a disposable caller directory.
caller_dir="$tmp/caller dir"
mkdir -p "$caller_dir"
rel_single="nested reports/single scenario report.md"
(cd "$caller_dir" && /bin/bash "$rehearsal" --scenario unhealthy --report-file "$rel_single")
test -s "$caller_dir/$rel_single"
grep -Fq "Overall Result:** \`PASS\`" "$caller_dir/$rel_single"
grep -Fq "Scenario: \`unhealthy\` — PASS" "$caller_dir/$rel_single"
if grep -Fq "Scenario: \`healthy\`" "$caller_dir/$rel_single"; then
  echo "FAIL relative single-scenario report included unexpected scenario" >&2
  exit 1
fi
if grep -Eiq "$secret_re" "$caller_dir/$rel_single"; then
  echo "FAIL relative single-scenario report contains secret-like pattern" >&2
  exit 1
fi

rel_all="nested reports/all scenarios report.md"
(cd "$caller_dir" && /bin/bash "$rehearsal" --scenario all --report-file "$rel_all")
test -s "$caller_dir/$rel_all"
grep -Fq "Overall Result:** \`PASS\`" "$caller_dir/$rel_all"
grep -Fq "Scenario: \`healthy\` — PASS" "$caller_dir/$rel_all"
grep -Fq "Scenario: \`unhealthy\` — PASS" "$caller_dir/$rel_all"
grep -Fq "Scenario: \`incompatible\` — PASS" "$caller_dir/$rel_all"
grep -Fq "Scenario: \`hold-release\` — PASS" "$caller_dir/$rel_all"
if grep -Eiq "$secret_re" "$caller_dir/$rel_all"; then
  echo "FAIL relative all-scenarios report contains secret-like pattern" >&2
  exit 1
fi
echo "ok   relative --report-file paths with spaces (single and all)"

# 7. Run existing rollback and promotion regression tests.
/bin/bash "$script_dir/rollback_test.sh"
/bin/bash "$script_dir/promote-alpha_test.sh"
echo "ok   regression tests (rollback_test.sh, promote-alpha_test.sh)"
