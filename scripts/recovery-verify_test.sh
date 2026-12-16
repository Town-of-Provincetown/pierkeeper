#!/usr/bin/env bash
# recovery-verify_test.sh: deterministic unit tests for scripts/recovery-verify.sh.
# Runs offline in < 2s under macOS Bash 3.2 without touching live infrastructure or secrets.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
VERIFY_SCRIPT="$SCRIPT_DIR/recovery-verify.sh"

TMP_ROOT="$(mktemp -d)"
trap 'rm -rf "$TMP_ROOT"' EXIT

sha256_file() {
  local target="$1"
  if command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$target" | awk '{print $1}'
  elif command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$target" | awk '{print $1}'
  else
    python3 -c 'import hashlib,sys; h=hashlib.sha256(); h.update(open(sys.argv[1],"rb").read()); print(h.hexdigest())' "$target"
  fi
}

make_fixture() {
  local dir="$1"
  rm -rf "$dir"
  mkdir -p "$dir/uploads/vessels" "$dir/uploads/permits" "$dir/uploads/sonar"

  cat > "$dir/db_archive.meta" <<'META'
archive_format=pg_dump_custom_synthetic
migration_version=0095
depth_raster_tiles=10
sonar_raster_tiles=6
newest_tx_utc=2026-12-16T01:00:00Z
backup_created_utc=2026-12-16T01:01:00Z
rpo_lag_seconds=60
META

  cat > "$dir/rls_check.txt" <<'RLS'
harbor_app_superuser=false
harbor_app_bypassrls=false
rls_enabled=true
rls_forced=true
cross_tenant_rows=0
RLS

  printf 'VESSEL_PHOTO_TEST_BYTES\n' > "$dir/uploads/vessels/vessel-photo.jpg"
  printf 'PERMIT_PDF_TEST_BYTES\n' > "$dir/uploads/permits/permit-doc.pdf"
  cat > "$dir/uploads/sonar/sonar-tiles.json" <<'SONAR'
{"survey_id":"00000000-0000-0000-0000-000000000001","layer":"sonar","tile_count":6}
SONAR

  local h1 h2 h3
  h1="$(sha256_file "$dir/uploads/vessels/vessel-photo.jpg")"
  h2="$(sha256_file "$dir/uploads/permits/permit-doc.pdf")"
  h3="$(sha256_file "$dir/uploads/sonar/sonar-tiles.json")"
  {
    printf '%s  uploads/vessels/vessel-photo.jpg\n' "$h1"
    printf '%s  uploads/permits/permit-doc.pdf\n' "$h2"
    printf '%s  uploads/sonar/sonar-tiles.json\n' "$h3"
  } > "$dir/uploads.sha256"
}

assert_fails_with() {
  local expected_msg="$1"
  shift
  local err_file="$TMP_ROOT/stderr.log"
  set +e
  "$@" > "$TMP_ROOT/stdout.log" 2> "$err_file"
  local rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    echo "FAIL: expected non-zero exit for: $*" >&2
    exit 1
  fi
  if ! grep -Fq "$expected_msg" "$err_file"; then
    echo "FAIL: expected stderr to contain '$expected_msg', got:" >&2
    cat "$err_file" >&2
    exit 1
  fi
}

# Create a mocked unavailable docker binary in a clean bin dir.
MOCK_BIN="$TMP_ROOT/mock-bin"
mkdir -p "$MOCK_BIN"
cat > "$MOCK_BIN/docker" <<'SHIM'
#!/usr/bin/env bash
exit 1
SHIM
chmod +x "$MOCK_BIN/docker"

# Test 0: --help exits 0.
/bin/bash "$VERIFY_SCRIPT" --help >/dev/null

# Test 1: synthetic-mock happy path writes sanitized timed report; auto mode logs skipped docker drill.
REPORT_1="$TMP_ROOT/report-1.md"
/bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --report-file "$REPORT_1" >/dev/null
grep -Fq "executed_mode=synthetic-mock" "$REPORT_1"
grep -Fq "verification_scope=synthetic-fixture-rehearsal" "$REPORT_1"
grep -Fq "rls_boundary_check=passed (synthetic_fixture_metadata)" "$REPORT_1"
grep -Fq "map_tile_manifest_check=passed (synthetic_fixture_restore)" "$REPORT_1"
grep -Fq "file_retrieval_check=passed (synthetic_fixture_restore)" "$REPORT_1"
grep -Fq "rto_source=elapsed_rehearsal_time" "$REPORT_1"
grep -Fq "rpo_source=fixture_metadata" "$REPORT_1"
grep -Fq "rehearsal_threshold_pending_town_approval" "$REPORT_1"
grep -Fq "complete_recovery_verification=unverified" "$REPORT_1"
grep -Fq "leak_guard=passed" "$REPORT_1"
grep -Fq "status=synthetic_rehearsal_passed" "$REPORT_1"
grep -Eq "^rto_seconds=[0-9]+$" "$REPORT_1"
grep -Eq "^rpo_seconds=[0-9]+$" "$REPORT_1"

REPORT_AUTO="$TMP_ROOT/report-auto.md"
PATH="$MOCK_BIN:$PATH" /bin/bash "$VERIFY_SCRIPT" --mode auto --report-file "$REPORT_AUTO" >/dev/null
grep -Fq "postgis_container_drill=skipped (docker unavailable)" "$REPORT_AUTO"
grep -Fq "executed_mode=synthetic-mock" "$REPORT_AUTO"
grep -Fq "status=synthetic_rehearsal_passed" "$REPORT_AUTO"

# Test 2: corrupted upload SHA-256 in --fixture-dir fails non-zero.
FIX_CORRUPT="$TMP_ROOT/fix-corrupt"
make_fixture "$FIX_CORRUPT"
printf 'CORRUPTED_BYTES\n' >> "$FIX_CORRUPT/uploads/vessels/vessel-photo.jpg"
assert_fails_with "checksum mismatch for uploads/vessels/vessel-photo.jpg" \
  /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_CORRUPT"

# Test 3: missing upload object in --fixture-dir fails non-zero.
FIX_MISSING="$TMP_ROOT/fix-missing"
make_fixture "$FIX_MISSING"
rm -f "$FIX_MISSING/uploads/permits/permit-doc.pdf"
assert_fails_with "missing upload object: uploads/permits/permit-doc.pdf" \
  /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_MISSING"

# Test 4: --simulate-rto-seconds > --max-rto-seconds and --simulate-rpo-seconds > --max-rpo-seconds fail non-zero.
FIX_THRESH="$TMP_ROOT/fix-thresh"
make_fixture "$FIX_THRESH"
assert_fails_with "RTO threshold exceeded" \
  /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_THRESH" \
    --max-rto-seconds 60 --simulate-rto-seconds 61
assert_fails_with "RPO threshold exceeded" \
  /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_THRESH" \
    --max-rpo-seconds 120 --simulate-rpo-seconds 121

# Test 5: runtime-assembled synthetic secrets injected into --fixture-dir metadata trigger leak guard failure.
FIX_LEAK_KEY="$TMP_ROOT/fix-leak-key"
make_fixture "$FIX_LEAK_KEY"
key_part_a="sk"
key_part_b="live"
key_part_c="0123456789abcdef0123"
printf 'leaked_val=%s_%s_%s\n' "$key_part_a" "$key_part_b" "$key_part_c" >> "$FIX_LEAK_KEY/db_archive.meta"
assert_fails_with "leak guard failed" \
  /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_LEAK_KEY"

FIX_LEAK_PEM="$TMP_ROOT/fix-leak-pem"
make_fixture "$FIX_LEAK_PEM"
pem_d="-----"
pem_b="BEGIN"
pem_k="PRIVATE KEY"
printf '%s%s %s%s\n' "$pem_d" "$pem_b" "$pem_k" "$pem_d" >> "$FIX_LEAK_PEM/db_archive.meta"
assert_fails_with "leak guard failed" \
  /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_LEAK_PEM"

FIX_LEAK_URI="$TMP_ROOT/fix-leak-uri"
make_fixture "$FIX_LEAK_URI"
uri_scheme="post""gres"
uri_user="adminuser"
uri_pass="secretpass99"
printf 'dsn=%s://%s:%s@db.example.invalid:5432/harbor\n' "$uri_scheme" "$uri_user" "$uri_pass" >> "$FIX_LEAK_URI/db_archive.meta"
assert_fails_with "leak guard failed" \
  /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_LEAK_URI"

# Test 6: postgis-drill with mocked unavailable docker fails cleanly with clear diagnostic.
assert_fails_with "docker daemon is unavailable" \
  env PATH="$MOCK_BIN:$PATH" /bin/bash "$VERIFY_SCRIPT" --mode postgis-drill

# Test 7: malformed JSON in uploads/sonar/sonar-tiles.json (with valid SHA-256) fails non-zero.
FIX_BAD_JSON="$TMP_ROOT/fix-bad-json"
make_fixture "$FIX_BAD_JSON"
printf '{"layer":"sonar","tile_count": BROKEN_NOT_JSON\n' > "$FIX_BAD_JSON/uploads/sonar/sonar-tiles.json"
h1="$(sha256_file "$FIX_BAD_JSON/uploads/vessels/vessel-photo.jpg")"
h2="$(sha256_file "$FIX_BAD_JSON/uploads/permits/permit-doc.pdf")"
h3="$(sha256_file "$FIX_BAD_JSON/uploads/sonar/sonar-tiles.json")"
{
  printf '%s  uploads/vessels/vessel-photo.jpg\n' "$h1"
  printf '%s  uploads/permits/permit-doc.pdf\n' "$h2"
  printf '%s  uploads/sonar/sonar-tiles.json\n' "$h3"
} > "$FIX_BAD_JSON/uploads.sha256"
assert_fails_with "invalid sonar tile manifest structure" \
  /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_BAD_JSON"

# Test 8: malformed line in uploads.sha256 fails non-zero AND leaves no leaked temp files in TMPDIR.
FIX_MALFORMED_MANIFEST="$TMP_ROOT/fix-malformed-manifest"
make_fixture "$FIX_MALFORMED_MANIFEST"
printf 'single_token_without_path\n' >> "$FIX_MALFORMED_MANIFEST/uploads.sha256"
ISOLATED_TMPDIR="$TMP_ROOT/isolated-tmpdir"
mkdir -p "$ISOLATED_TMPDIR"
assert_fails_with "malformed manifest line in uploads.sha256" \
  env TMPDIR="$ISOLATED_TMPDIR" /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_MALFORMED_MANIFEST"
if [ -n "$(ls -A "$ISOLATED_TMPDIR")" ]; then
  echo "FAIL: leaked temporary directory/file in TMPDIR:" >&2
  ls -la "$ISOLATED_TMPDIR" >&2
  exit 1
fi

# Test 9 (Finding 1): Mocked Docker test doubles for postgis-drill and auto modes.
MOCK_DOCKER_PASS="$TMP_ROOT/mock-docker-pass"
mkdir -p "$MOCK_DOCKER_PASS"
cat > "$MOCK_DOCKER_PASS/docker" <<'SHIM'
#!/usr/bin/env bash
set -euo pipefail
case "${1:-}" in
  info)
    exit 0
    ;;
  run)
    shift
    has_rm=0
    has_net_none=0
    prev=""
    for arg in "$@"; do
      if [ "$arg" = "--rm" ]; then
        has_rm=1
      fi
      if [ "$prev" = "--network" ] && [ "$arg" = "none" ]; then
        has_net_none=1
      fi
      prev="$arg"
    done
    cat >/dev/null
    if [ "$has_rm" -ne 1 ] || [ "$has_net_none" -ne 1 ]; then
      echo "Mock docker run missing --rm or --network none" >&2
      exit 1
    fi
    echo "Mock PostGIS drill passed (test double)"
    exit 0
    ;;
  *)
    exit 1
    ;;
esac
SHIM
chmod +x "$MOCK_DOCKER_PASS/docker"

MOCK_DOCKER_FAIL="$TMP_ROOT/mock-docker-fail"
mkdir -p "$MOCK_DOCKER_FAIL"
cat > "$MOCK_DOCKER_FAIL/docker" <<'SHIM'
#!/usr/bin/env bash
set -euo pipefail
case "${1:-}" in
  info)
    exit 0
    ;;
  run)
    cat >/dev/null
    echo "Mock PostGIS drill failed (test double)" >&2
    exit 1
    ;;
  *)
    exit 1
    ;;
esac
SHIM
chmod +x "$MOCK_DOCKER_FAIL/docker"

# 9a: Explicit postgis-drill with passing Docker test double.
REPORT_DRILL_PASS="$TMP_ROOT/report-drill-pass.md"
PATH="$MOCK_DOCKER_PASS:$PATH" /bin/bash "$VERIFY_SCRIPT" --mode postgis-drill --report-file "$REPORT_DRILL_PASS" >/dev/null
grep -Fq "executed_mode=postgis-drill" "$REPORT_DRILL_PASS"
grep -Fq "verification_scope=postgis-component-drill" "$REPORT_DRILL_PASS"
grep -Fq "status=component_drill_passed" "$REPORT_DRILL_PASS"
grep -Fq "complete_recovery_verification=unverified" "$REPORT_DRILL_PASS"
grep -Fq "postgis_container_drill=passed (synthetic_container_drill)" "$REPORT_DRILL_PASS"
grep -Fq "rls_boundary_check=passed (synthetic_container_query)" "$REPORT_DRILL_PASS"
grep -Fq "map_tile_manifest_check=skipped (not exercised by postgis-drill)" "$REPORT_DRILL_PASS"
grep -Fq "file_retrieval_check=skipped (not exercised by postgis-drill)" "$REPORT_DRILL_PASS"
grep -Fq "verified_objects=unverified (not exercised by postgis-drill)" "$REPORT_DRILL_PASS"
grep -Fq "rto_source=elapsed_drill_time" "$REPORT_DRILL_PASS"
grep -Fq "rpo_seconds=unverified" "$REPORT_DRILL_PASS"
grep -Fq "rpo_source=unmeasured" "$REPORT_DRILL_PASS"
grep -Fq "rpo_threshold_status=not_evaluated" "$REPORT_DRILL_PASS"
grep -Fq "rehearsal_threshold_pending_town_approval" "$REPORT_DRILL_PASS"
if grep -Fq "rpo_seconds=0" "$REPORT_DRILL_PASS" || \
   grep -Fq "map_tile_manifest_check=passed" "$REPORT_DRILL_PASS" || \
   grep -Fxq "status=passed" "$REPORT_DRILL_PASS"; then
  echo "FAIL: postgis-drill report overstated unmeasured results" >&2
  cat "$REPORT_DRILL_PASS" >&2
  exit 1
fi

# 9b: auto mode with Docker available selects postgis-drill and reports honest unmeasured RPO.
REPORT_AUTO_DRILL="$TMP_ROOT/report-auto-drill.md"
PATH="$MOCK_DOCKER_PASS:$PATH" /bin/bash "$VERIFY_SCRIPT" --mode auto --report-file "$REPORT_AUTO_DRILL" >/dev/null
grep -Fq "requested_mode=auto" "$REPORT_AUTO_DRILL"
grep -Fq "executed_mode=postgis-drill" "$REPORT_AUTO_DRILL"
grep -Fq "status=component_drill_passed" "$REPORT_AUTO_DRILL"
grep -Fq "rpo_seconds=unverified" "$REPORT_AUTO_DRILL"

# 9c: postgis-drill with simulated RTO/RPO overrides.
REPORT_DRILL_SIM="$TMP_ROOT/report-drill-sim.md"
PATH="$MOCK_DOCKER_PASS:$PATH" /bin/bash "$VERIFY_SCRIPT" --mode postgis-drill \
  --simulate-rto-seconds 45 --simulate-rpo-seconds 120 --report-file "$REPORT_DRILL_SIM" >/dev/null
grep -Fq "rto_seconds=45" "$REPORT_DRILL_SIM"
grep -Fq "rto_source=simulated_override" "$REPORT_DRILL_SIM"
grep -Fq "rpo_seconds=120" "$REPORT_DRILL_SIM"
grep -Fq "rpo_source=simulated_override" "$REPORT_DRILL_SIM"
grep -Fq "rpo_threshold_status=passed (simulated_override; rehearsal_threshold_pending_town_approval)" "$REPORT_DRILL_SIM"

# 9d: postgis-drill threshold failures.
assert_fails_with "RTO threshold exceeded" \
  env PATH="$MOCK_DOCKER_PASS:$PATH" /bin/bash "$VERIFY_SCRIPT" --mode postgis-drill \
    --max-rto-seconds 60 --simulate-rto-seconds 61
assert_fails_with "RPO threshold exceeded" \
  env PATH="$MOCK_DOCKER_PASS:$PATH" /bin/bash "$VERIFY_SCRIPT" --mode postgis-drill \
    --max-rpo-seconds 60 --simulate-rpo-seconds 61

# 9e: Failed container drill fails in both postgis-drill and auto modes and emits no report.
REPORT_DRILL_FAIL_1="$TMP_ROOT/report-drill-fail-1.md"
REPORT_DRILL_FAIL_2="$TMP_ROOT/report-drill-fail-2.md"
assert_fails_with "postgis container drill failed" \
  env PATH="$MOCK_DOCKER_FAIL:$PATH" /bin/bash "$VERIFY_SCRIPT" --mode postgis-drill --report-file "$REPORT_DRILL_FAIL_1"
assert_fails_with "postgis container drill failed" \
  env PATH="$MOCK_DOCKER_FAIL:$PATH" /bin/bash "$VERIFY_SCRIPT" --mode auto --report-file "$REPORT_DRILL_FAIL_2"
[ ! -e "$REPORT_DRILL_FAIL_1" ] || { echo "FAIL: failed drill wrote report 1" >&2; exit 1; }
[ ! -e "$REPORT_DRILL_FAIL_2" ] || { echo "FAIL: failed drill wrote report 2" >&2; exit 1; }

# Test 10 (Finding 2): Require distinct restored objects (exact 3-file manifest).
# 10a: Independent review reproduction — duplicate sonar entry with photo and permit removed.
fixture="$TMP_ROOT/duplicate-sonar"
make_fixture "$fixture"
sonar_entry=$(grep -F '  uploads/sonar/sonar-tiles.json' "$fixture/uploads.sha256")
printf '%s\n' "$sonar_entry" "$sonar_entry" "$sonar_entry" > "$fixture/uploads.sha256"
rm -f "$fixture/uploads/vessels/vessel-photo.jpg" "$fixture/uploads/permits/permit-doc.pdf"
assert_fails_with "duplicate" /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$fixture"

# 10b: Omission of each required entry separately.
for omitted in \
  "uploads/vessels/vessel-photo.jpg" \
  "uploads/permits/permit-doc.pdf" \
  "uploads/sonar/sonar-tiles.json"; do
  fix_omit="$TMP_ROOT/fix-omit-$(basename "$omitted")"
  make_fixture "$fix_omit"
  grep -Fv "  $omitted" "$fix_omit/uploads.sha256" > "$fix_omit/uploads.sha256.tmp"
  mv "$fix_omit/uploads.sha256.tmp" "$fix_omit/uploads.sha256"
  assert_fails_with "missing required manifest entry" \
    /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$fix_omit"
done

# 10c: Duplicates with all 3 required objects present (4 lines).
FIX_DUP_4="$TMP_ROOT/fix-dup-4"
make_fixture "$FIX_DUP_4"
grep -F '  uploads/vessels/vessel-photo.jpg' "$FIX_DUP_4/uploads.sha256" >> "$FIX_DUP_4/uploads.sha256"
assert_fails_with "duplicate" /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_DUP_4"

# 10d: Invalid SHA-256 hashes (non-hex and wrong length).
FIX_BAD_HEX="$TMP_ROOT/fix-bad-hex"
make_fixture "$FIX_BAD_HEX"
printf 'zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz  uploads/vessels/vessel-photo.jpg\n' > "$FIX_BAD_HEX/uploads.sha256.tmp"
grep -Fv '  uploads/vessels/vessel-photo.jpg' "$FIX_BAD_HEX/uploads.sha256" >> "$FIX_BAD_HEX/uploads.sha256.tmp"
mv "$FIX_BAD_HEX/uploads.sha256.tmp" "$FIX_BAD_HEX/uploads.sha256"
assert_fails_with "invalid SHA-256 digest" /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_BAD_HEX"

FIX_SHORT_HEX="$TMP_ROOT/fix-short-hex"
make_fixture "$FIX_SHORT_HEX"
printf 'deadbeef  uploads/vessels/vessel-photo.jpg\n' > "$FIX_SHORT_HEX/uploads.sha256.tmp"
grep -Fv '  uploads/vessels/vessel-photo.jpg' "$FIX_SHORT_HEX/uploads.sha256" >> "$FIX_SHORT_HEX/uploads.sha256.tmp"
mv "$FIX_SHORT_HEX/uploads.sha256.tmp" "$FIX_SHORT_HEX/uploads.sha256"
assert_fails_with "invalid SHA-256 digest" /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_SHORT_HEX"

# 10e: Malformed manifest lines (extra token, single-space separator).
FIX_EXTRA_TOK="$TMP_ROOT/fix-extra-tok"
make_fixture "$FIX_EXTRA_TOK"
printf '%s extra\n' "$(head -n 1 "$FIX_EXTRA_TOK/uploads.sha256")" > "$FIX_EXTRA_TOK/uploads.sha256.tmp"
tail -n +2 "$FIX_EXTRA_TOK/uploads.sha256" >> "$FIX_EXTRA_TOK/uploads.sha256.tmp"
mv "$FIX_EXTRA_TOK/uploads.sha256.tmp" "$FIX_EXTRA_TOK/uploads.sha256"
assert_fails_with "malformed manifest line in uploads.sha256" \
  /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_EXTRA_TOK"

FIX_SINGLE_SPACE="$TMP_ROOT/fix-single-space"
make_fixture "$FIX_SINGLE_SPACE"
sed 's/  / /' "$FIX_SINGLE_SPACE/uploads.sha256" > "$FIX_SINGLE_SPACE/uploads.sha256.tmp"
mv "$FIX_SINGLE_SPACE/uploads.sha256.tmp" "$FIX_SINGLE_SPACE/uploads.sha256"
assert_fails_with "malformed manifest line in uploads.sha256" \
  /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_SINGLE_SPACE"

# 10f: Valid input in a different order (sonar, photo, permit) succeeds with verified_objects=3.
FIX_REORDERED="$TMP_ROOT/fix-reordered"
make_fixture "$FIX_REORDERED"
{
  grep -F '  uploads/sonar/sonar-tiles.json' "$FIX_REORDERED/uploads.sha256"
  grep -F '  uploads/vessels/vessel-photo.jpg' "$FIX_REORDERED/uploads.sha256"
  grep -F '  uploads/permits/permit-doc.pdf' "$FIX_REORDERED/uploads.sha256"
} > "$FIX_REORDERED/uploads.sha256.tmp"
mv "$FIX_REORDERED/uploads.sha256.tmp" "$FIX_REORDERED/uploads.sha256"
REPORT_REORDERED="$TMP_ROOT/report-reordered.md"
/bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$FIX_REORDERED" --report-file "$REPORT_REORDERED" >/dev/null
grep -Fq "verified_objects=3" "$REPORT_REORDERED"
grep -Fq "status=synthetic_rehearsal_passed" "$REPORT_REORDERED"

# Test 11 (Finding 3): Path and symlink confinement inside fixture and restore roots.
SENTINEL_FILE="$TMP_ROOT/outside-sentinel.txt"
printf 'SENTINEL_UNTOUCHED_V1\n' > "$SENTINEL_FILE"
SENTINEL_HASH="$(sha256_file "$SENTINEL_FILE")"

assert_confined_failure() {
  local expected_err="$1"
  local fix_dir="$2"
  local rep_file="$TMP_ROOT/blocked-report.md"
  rm -f "$rep_file"
  local iso_tmp="$TMP_ROOT/confined-tmp"
  rm -rf "$iso_tmp"
  mkdir -p "$iso_tmp"
  assert_fails_with "$expected_err" \
    env TMPDIR="$iso_tmp" /bin/bash "$VERIFY_SCRIPT" --mode synthetic-mock --fixture-dir "$fix_dir" --report-file "$rep_file"
  if [ -e "$rep_file" ]; then
    echo "FAIL: invalid fixture produced a report: $rep_file" >&2
    exit 1
  fi
  if [ "$(sha256_file "$SENTINEL_FILE")" != "$SENTINEL_HASH" ]; then
    echo "FAIL: sentinel file was modified" >&2
    exit 1
  fi
  if [ -n "$(ls -A "$iso_tmp")" ]; then
    echo "FAIL: leaked temp directory in TMPDIR for $fix_dir" >&2
    ls -la "$iso_tmp" >&2
    exit 1
  fi
}

# 11a: Absolute path in manifest.
FIX_ABS="$TMP_ROOT/fix-abs"
make_fixture "$FIX_ABS"
printf '%s  %s\n' "$SENTINEL_HASH" "$SENTINEL_FILE" >> "$FIX_ABS/uploads.sha256"
assert_confined_failure "disallowed path" "$FIX_ABS"

# 11b: Parent-directory traversal in manifest.
FIX_TRAV="$TMP_ROOT/fix-trav"
make_fixture "$FIX_TRAV"
printf '%s  uploads/vessels/../../outside-sentinel.txt\n' "$SENTINEL_HASH" >> "$FIX_TRAV/uploads.sha256"
assert_confined_failure "disallowed path" "$FIX_TRAV"

# 11c: Ambiguous aliases (./ and //).
FIX_DOTSLASH="$TMP_ROOT/fix-dotslash"
make_fixture "$FIX_DOTSLASH"
sed 's|uploads/vessels/vessel-photo.jpg|./uploads/vessels/vessel-photo.jpg|' "$FIX_DOTSLASH/uploads.sha256" > "$FIX_DOTSLASH/uploads.sha256.tmp"
mv "$FIX_DOTSLASH/uploads.sha256.tmp" "$FIX_DOTSLASH/uploads.sha256"
assert_confined_failure "disallowed path" "$FIX_DOTSLASH"

FIX_DBLSLASH="$TMP_ROOT/fix-dblslash"
make_fixture "$FIX_DBLSLASH"
sed 's|uploads/vessels/vessel-photo.jpg|uploads//vessels/vessel-photo.jpg|' "$FIX_DBLSLASH/uploads.sha256" > "$FIX_DBLSLASH/uploads.sha256.tmp"
mv "$FIX_DBLSLASH/uploads.sha256.tmp" "$FIX_DBLSLASH/uploads.sha256"
assert_confined_failure "disallowed path" "$FIX_DBLSLASH"

# 11d: Unrecognized path not in allowlist.
FIX_UNREC="$TMP_ROOT/fix-unrec"
make_fixture "$FIX_UNREC"
printf 'EXTRA_FILE\n' > "$FIX_UNREC/uploads/vessels/extra.txt"
printf '%s  uploads/vessels/extra.txt\n' "$(sha256_file "$FIX_UNREC/uploads/vessels/extra.txt")" >> "$FIX_UNREC/uploads.sha256"
assert_confined_failure "not in allowlist" "$FIX_UNREC"

# 11e: Symlinked file pointing outside fixture.
FIX_SYMLINK_FILE="$TMP_ROOT/fix-symlink-file"
make_fixture "$FIX_SYMLINK_FILE"
rm -f "$FIX_SYMLINK_FILE/uploads/vessels/vessel-photo.jpg"
ln -s "$SENTINEL_FILE" "$FIX_SYMLINK_FILE/uploads/vessels/vessel-photo.jpg"
printf '%s  uploads/vessels/vessel-photo.jpg\n' "$SENTINEL_HASH" > "$FIX_SYMLINK_FILE/uploads.sha256.tmp"
grep -Fv '  uploads/vessels/vessel-photo.jpg' "$FIX_SYMLINK_FILE/uploads.sha256" >> "$FIX_SYMLINK_FILE/uploads.sha256.tmp"
mv "$FIX_SYMLINK_FILE/uploads.sha256.tmp" "$FIX_SYMLINK_FILE/uploads.sha256"
assert_confined_failure "symlink" "$FIX_SYMLINK_FILE"

# 11f: Symlinked intermediate directory.
EXT_DIR="$TMP_ROOT/ext-vessels"
mkdir -p "$EXT_DIR"
printf 'EXTERNAL_VESSEL_BYTES\n' > "$EXT_DIR/vessel-photo.jpg"
FIX_SYMLINK_DIR="$TMP_ROOT/fix-symlink-dir"
make_fixture "$FIX_SYMLINK_DIR"
rm -rf "$FIX_SYMLINK_DIR/uploads/vessels"
ln -s "$EXT_DIR" "$FIX_SYMLINK_DIR/uploads/vessels"
printf '%s  uploads/vessels/vessel-photo.jpg\n' "$(sha256_file "$EXT_DIR/vessel-photo.jpg")" > "$FIX_SYMLINK_DIR/uploads.sha256.tmp"
grep -Fv '  uploads/vessels/vessel-photo.jpg' "$FIX_SYMLINK_DIR/uploads.sha256" >> "$FIX_SYMLINK_DIR/uploads.sha256.tmp"
mv "$FIX_SYMLINK_DIR/uploads.sha256.tmp" "$FIX_SYMLINK_DIR/uploads.sha256"
assert_confined_failure "symlink" "$FIX_SYMLINK_DIR"

# 11g: Symlinked uploads root directory.
EXT_UPLOADS="$TMP_ROOT/ext-uploads"
mkdir -p "$EXT_UPLOADS/vessels" "$EXT_UPLOADS/permits" "$EXT_UPLOADS/sonar"
FIX_SYMLINK_ROOT="$TMP_ROOT/fix-symlink-root"
make_fixture "$FIX_SYMLINK_ROOT"
cp -R "$FIX_SYMLINK_ROOT/uploads/." "$EXT_UPLOADS/"
rm -rf "$FIX_SYMLINK_ROOT/uploads"
ln -s "$EXT_UPLOADS" "$FIX_SYMLINK_ROOT/uploads"
assert_confined_failure "symlink" "$FIX_SYMLINK_ROOT"

echo "All 11 recovery-verify test groups passed."
