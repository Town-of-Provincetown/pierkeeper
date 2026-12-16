#!/usr/bin/env bash
# recovery-verify.sh: verifies recovery readiness in an isolated workspace.
# Runs an offline PostGIS container drill when Docker is available, or a
# deterministic synthetic mock restore verification without live infrastructure.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
DRILL_SCRIPT="$SCRIPT_DIR/recovery-drill.sh"

MODE="auto"
MAX_RTO_SECONDS=900
MAX_RPO_SECONDS=3600
FIXTURE_DIR=""
SIMULATE_RTO_SECONDS=""
SIMULATE_RPO_SECONDS=""
REPORT_FILE=""

TEMP_WORKSPACE=""
RESTORE_ROOT=""
TEMP_REPORT=""

cleanup() {
  if [ -n "$RESTORE_ROOT" ] && [ -d "$RESTORE_ROOT" ]; then
    rm -rf "$RESTORE_ROOT"
  fi
  if [ -n "$TEMP_WORKSPACE" ] && [ -d "$TEMP_WORKSPACE" ]; then
    rm -rf "$TEMP_WORKSPACE"
  fi
  if [ -n "$TEMP_REPORT" ] && [ -f "$TEMP_REPORT" ]; then
    rm -f "$TEMP_REPORT"
  fi
}
trap cleanup EXIT

usage() {
  cat <<'USAGE'
Usage: scripts/recovery-verify.sh [options]

Verify PierKeeper recovery readiness without touching live infrastructure or backups.

Options:
  --help                         Show this help message and exit 0.
  --mode <mode>                  Verification mode: auto, synthetic-mock, or postgis-drill (default: auto).
  --max-rto-seconds <int>        Maximum allowed recovery duration in seconds (rehearsal default: 900, pending Town approval).
  --max-rpo-seconds <int>        Maximum allowed transaction data lag in seconds (rehearsal default: 3600, pending Town approval).
  --fixture-dir <path>           External mutable synthetic workspace for fault injection.
  --simulate-rto-seconds <int>   Override measured RTO seconds for deterministic threshold tests.
  --simulate-rpo-seconds <int>   Override measured RPO seconds for deterministic threshold tests.
  --report-file <path>           Write sanitized verification report to this file.
USAGE
}

die() {
  echo "recovery-verify: error: $*" >&2
  exit 1
}

require_nonneg_int() {
  local flag="$1"
  local val="$2"
  case "$val" in
    "" | *[!0-9]*)
      die "$flag requires a non-negative integer (got: '$val')"
      ;;
  esac
}

require_arg_value() {
  local flag="$1"
  local count="$2"
  if [ "$count" -lt 2 ]; then
    die "missing value for $flag"
  fi
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --help|-h)
      usage
      exit 0
      ;;
    --mode)
      require_arg_value "$1" "$#"
      MODE="$2"
      shift 2
      ;;
    --max-rto-seconds)
      require_arg_value "$1" "$#"
      require_nonneg_int "$1" "$2"
      MAX_RTO_SECONDS="$2"
      shift 2
      ;;
    --max-rpo-seconds)
      require_arg_value "$1" "$#"
      require_nonneg_int "$1" "$2"
      MAX_RPO_SECONDS="$2"
      shift 2
      ;;
    --fixture-dir)
      require_arg_value "$1" "$#"
      FIXTURE_DIR="$2"
      shift 2
      ;;
    --simulate-rto-seconds)
      require_arg_value "$1" "$#"
      require_nonneg_int "$1" "$2"
      SIMULATE_RTO_SECONDS="$2"
      shift 2
      ;;
    --simulate-rpo-seconds)
      require_arg_value "$1" "$#"
      require_nonneg_int "$1" "$2"
      SIMULATE_RPO_SECONDS="$2"
      shift 2
      ;;
    --report-file)
      require_arg_value "$1" "$#"
      REPORT_FILE="$2"
      shift 2
      ;;
    *)
      die "unknown argument: $1"
      ;;
  esac
done

case "$MODE" in
  auto|synthetic-mock|postgis-drill) ;;
  *)
    die "invalid --mode '$MODE' (expected auto, synthetic-mock, or postgis-drill)"
    ;;
esac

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

docker_available() {
  if ! command -v docker >/dev/null 2>&1; then
    return 1
  fi
  if ! docker info >/dev/null 2>&1; then
    return 1
  fi
  return 0
}

# Build leak-guard patterns dynamically at runtime so source never contains literal secret shapes.
scan_for_leaks() {
  local target="$1"
  local label="$2"

  local p_sk="sk"
  local p_rk="rk"
  local p_pk="pk"
  local p_live="live"
  local p_test="test"
  local pat_stripe="((${p_sk}|${p_rk}|${p_pk})_(${p_live}|${p_test})_)[0-9A-Za-z]{8,}"

  local pem_d="-----"
  local pem_b="BEGIN"
  local pem_k="PRIVATE KEY"
  local pat_pem="${pem_d}${pem_b}( [A-Z]+)? ${pem_k}${pem_d}"

  local pg_a="post"
  local pg_b="gres"
  local pg_c="gresql"
  local pat_pg="(${pg_a}${pg_b}|${pg_a}${pg_c})://[^:/@[:space:]]+:[^@[:space:]]+@"

  local aws_a="AK"
  local aws_b="IA"
  local pat_aws="${aws_a}${aws_b}[0-9A-Z]{16}"

  local gh_a="gh"
  local gh_b="p_"
  local pat_gh="${gh_a}${gh_b}[0-9A-Za-z]{20,}"

  local pat_email="[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\\.[A-Za-z]{2,}"

  if grep -Eq -e "$pat_stripe" "$target"; then
    die "leak guard failed on $label: detected key-format secret"
  fi
  if grep -Eq -e "$pat_pem" "$target"; then
    die "leak guard failed on $label: detected private key header"
  fi
  if grep -Eq -e "$pat_pg" "$target"; then
    die "leak guard failed on $label: detected database URI with credentials"
  fi
  if grep -Eq -e "$pat_aws" "$target"; then
    die "leak guard failed on $label: detected access key identifier"
  fi
  if grep -Eq -e "$pat_gh" "$target"; then
    die "leak guard failed on $label: detected personal access token"
  fi
  if grep -Eq -e "$pat_email" "$target"; then
    die "leak guard failed on $label: detected personal email address"
  fi
}

seed_synthetic_workspace() {
  local ws="$1"
  mkdir -p "$ws/uploads/vessels" "$ws/uploads/permits" "$ws/uploads/sonar"

  cat > "$ws/db_archive.meta" <<'META'
archive_format=pg_dump_custom_synthetic
migration_version=0095
depth_raster_tiles=12
sonar_raster_tiles=8
newest_tx_utc=2026-12-16T01:00:00Z
backup_created_utc=2026-12-16T01:02:00Z
rpo_lag_seconds=120
META

  cat > "$ws/rls_check.txt" <<'RLS'
harbor_app_superuser=false
harbor_app_bypassrls=false
rls_enabled=true
rls_forced=true
cross_tenant_rows=0
RLS

  printf 'SYNTHETIC_VESSEL_PHOTO_BYTES_V1\n' > "$ws/uploads/vessels/vessel-photo.jpg"
  printf 'SYNTHETIC_PERMIT_DOCUMENT_BYTES_V1\n' > "$ws/uploads/permits/permit-doc.pdf"
  cat > "$ws/uploads/sonar/sonar-tiles.json" <<'SONAR'
{
  "survey_id": "00000000-0000-0000-0000-000000000001",
  "layer": "sonar",
  "tile_count": 8,
  "sample_tile": "14/4950/6102.png"
}
SONAR

  local h_photo h_permit h_sonar
  h_photo="$(sha256_file "$ws/uploads/vessels/vessel-photo.jpg")"
  h_permit="$(sha256_file "$ws/uploads/permits/permit-doc.pdf")"
  h_sonar="$(sha256_file "$ws/uploads/sonar/sonar-tiles.json")"

  {
    printf '%s  uploads/vessels/vessel-photo.jpg\n' "$h_photo"
    printf '%s  uploads/permits/permit-doc.pdf\n' "$h_permit"
    printf '%s  uploads/sonar/sonar-tiles.json\n' "$h_sonar"
  } > "$ws/uploads.sha256"
}

read_meta_value() {
  local file="$1"
  local key="$2"
  local line
  line="$(grep -E "^${key}=" "$file" | head -n 1 || true)"
  printf '%s' "${line#*=}"
}

validate_sonar_manifest() {
  local manifest="$1"
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$manifest" <<'PY' >/dev/null 2>&1
import json, sys

with open(sys.argv[1], "r", encoding="utf-8") as f:
    data = json.load(f)

if not isinstance(data, dict):
    sys.exit(1)
layer = data.get("layer")
tile_count = data.get("tile_count")
if not isinstance(layer, str) or not layer.strip():
    sys.exit(1)
if isinstance(tile_count, bool) or not isinstance(tile_count, int) or tile_count < 0:
    sys.exit(1)
PY
  elif command -v jq >/dev/null 2>&1; then
    jq -e '
      type == "object"
      and (.layer | type == "string" and (gsub("^\\s+|\\s+$"; "") | length > 0))
      and (.tile_count | type == "number" and (. == floor) and . >= 0)
    ' "$manifest" >/dev/null 2>&1
  else
    die "cannot validate sonar tile manifest JSON: python3 or jq is required"
  fi
}

emit_report() {
  local content_file="$1"
  scan_for_leaks "$content_file" "generated report"
  if [ -n "$REPORT_FILE" ]; then
    mkdir -p "$(dirname "$REPORT_FILE")"
    cp "$content_file" "$REPORT_FILE"
  fi
  cat "$content_file"
}

run_synthetic_mock() {
  local drill_note="$1"
  local start_epoch end_epoch measured_rto rto_seconds rpo_seconds
  start_epoch="$(date +%s)"

  local ws=""
  if [ -n "$FIXTURE_DIR" ]; then
    if [ ! -d "$FIXTURE_DIR" ]; then
      die "--fixture-dir does not exist: $FIXTURE_DIR"
    fi
    ws="$FIXTURE_DIR"
  else
    TEMP_WORKSPACE="$(mktemp -d)"
    ws="$TEMP_WORKSPACE"
    seed_synthetic_workspace "$ws"
  fi

  [ -f "$ws/db_archive.meta" ] || die "missing db_archive.meta in workspace $ws"
  [ -f "$ws/rls_check.txt" ] || die "missing rls_check.txt in workspace $ws"
  [ -f "$ws/uploads.sha256" ] || die "missing uploads.sha256 in workspace $ws"

  # Guard metadata and manifest files against accidental secret or PII injection.
  scan_for_leaks "$ws/db_archive.meta" "db_archive.meta"
  scan_for_leaks "$ws/rls_check.txt" "rls_check.txt"
  scan_for_leaks "$ws/uploads.sha256" "uploads.sha256"

  local newest_tx migration_ver depth_tiles sonar_tiles meta_rpo
  newest_tx="$(read_meta_value "$ws/db_archive.meta" "newest_tx_utc")"
  migration_ver="$(read_meta_value "$ws/db_archive.meta" "migration_version")"
  depth_tiles="$(read_meta_value "$ws/db_archive.meta" "depth_raster_tiles")"
  sonar_tiles="$(read_meta_value "$ws/db_archive.meta" "sonar_raster_tiles")"
  meta_rpo="$(read_meta_value "$ws/db_archive.meta" "rpo_lag_seconds")"

  [ -n "$newest_tx" ] || die "db_archive.meta missing newest_tx_utc"
  [ -n "$migration_ver" ] || die "db_archive.meta missing migration_version"
  [ -n "$depth_tiles" ] || die "db_archive.meta missing depth_raster_tiles"
  [ -n "$sonar_tiles" ] || die "db_archive.meta missing sonar_raster_tiles"
  require_nonneg_int "db_archive.meta rpo_lag_seconds" "$meta_rpo"

  # Verify harbor_app access-boundary / RLS invariants.
  local app_su app_bypass rls_en rls_force cross_rows
  app_su="$(read_meta_value "$ws/rls_check.txt" "harbor_app_superuser")"
  app_bypass="$(read_meta_value "$ws/rls_check.txt" "harbor_app_bypassrls")"
  rls_en="$(read_meta_value "$ws/rls_check.txt" "rls_enabled")"
  rls_force="$(read_meta_value "$ws/rls_check.txt" "rls_forced")"
  cross_rows="$(read_meta_value "$ws/rls_check.txt" "cross_tenant_rows")"

  [ "$app_su" = "false" ] || die "RLS boundary failed: harbor_app_superuser=$app_su"
  [ "$app_bypass" = "false" ] || die "RLS boundary failed: harbor_app_bypassrls=$app_bypass"
  [ "$rls_en" = "true" ] || die "RLS boundary failed: rls_enabled=$rls_en"
  [ "$rls_force" = "true" ] || die "RLS boundary failed: rls_forced=$rls_force"
  [ "$cross_rows" = "0" ] || die "RLS boundary failed: cross_tenant_rows=$cross_rows"

  # Phase 1: Validate the entire uploads.sha256 manifest and source confinement before copying anything.
  local seen_photo=0 seen_permit=0 seen_sonar=0
  local hash_photo="" hash_permit="" hash_sonar=""
  local line expected_hash rel_path

  while IFS= read -r line || [ -n "$line" ]; do
    [ -z "$line" ] && continue

    case "$line" in
      *"  "*)
        expected_hash="${line%%  *}"
        rel_path="${line#*  }"
        ;;
      *)
        die "malformed manifest line in uploads.sha256"
        ;;
    esac

    if [ -z "$expected_hash" ] || [ -z "$rel_path" ]; then
      die "malformed manifest line in uploads.sha256"
    fi
    case "$rel_path" in
      *[[:space:]]*)
        die "malformed manifest line in uploads.sha256"
        ;;
    esac

    if ! printf '%s\n' "$expected_hash" | grep -Eq '^[0-9a-f]{64}$'; then
      die "invalid SHA-256 digest in uploads.sha256"
    fi

    case "$rel_path" in
      /* | .. | ../* | */.. | */../* | . | ./* | */. | */./* | *//*)
        die "disallowed path in uploads.sha256"
        ;;
    esac

    case "$rel_path" in
      "uploads/vessels/vessel-photo.jpg")
        if [ "$seen_photo" -ne 0 ]; then
          die "duplicate manifest entry in uploads.sha256: $rel_path"
        fi
        seen_photo=1
        hash_photo="$expected_hash"
        ;;
      "uploads/permits/permit-doc.pdf")
        if [ "$seen_permit" -ne 0 ]; then
          die "duplicate manifest entry in uploads.sha256: $rel_path"
        fi
        seen_permit=1
        hash_permit="$expected_hash"
        ;;
      "uploads/sonar/sonar-tiles.json")
        if [ "$seen_sonar" -ne 0 ]; then
          die "duplicate manifest entry in uploads.sha256: $rel_path"
        fi
        seen_sonar=1
        hash_sonar="$expected_hash"
        ;;
      *)
        die "unrecognized manifest path in uploads.sha256 (not in allowlist)"
        ;;
    esac
  done < "$ws/uploads.sha256"

  [ "$seen_photo" -eq 1 ] || die "missing required manifest entry: uploads/vessels/vessel-photo.jpg"
  [ "$seen_permit" -eq 1 ] || die "missing required manifest entry: uploads/permits/permit-doc.pdf"
  [ "$seen_sonar" -eq 1 ] || die "missing required manifest entry: uploads/sonar/sonar-tiles.json"

  if [ -L "$ws/uploads" ] || [ ! -d "$ws/uploads" ]; then
    die "uploads root must be a real directory (not a symlink)"
  fi
  local uploads_real
  uploads_real="$(cd "$ws/uploads" && pwd -P)"

  local req_path req_hash req_subdir src_parent_real src_file actual_hash
  for req_path in \
    "uploads/vessels/vessel-photo.jpg" \
    "uploads/permits/permit-doc.pdf" \
    "uploads/sonar/sonar-tiles.json"; do
    case "$req_path" in
      "uploads/vessels/vessel-photo.jpg")
        req_hash="$hash_photo"
        req_subdir="uploads/vessels"
        ;;
      "uploads/permits/permit-doc.pdf")
        req_hash="$hash_permit"
        req_subdir="uploads/permits"
        ;;
      "uploads/sonar/sonar-tiles.json")
        req_hash="$hash_sonar"
        req_subdir="uploads/sonar"
        ;;
    esac

    if [ -L "$ws/$req_subdir" ] || [ ! -d "$ws/$req_subdir" ]; then
      die "upload subdirectory must be a real directory (not a symlink): $req_subdir"
    fi
    src_file="$ws/$req_path"
    if [ -L "$src_file" ]; then
      die "upload object must not be a symlink: $req_path"
    fi
    if [ ! -f "$src_file" ]; then
      die "missing upload object: $req_path"
    fi

    src_parent_real="$(cd "$ws/$req_subdir" && pwd -P)"
    case "$src_parent_real" in
      "$uploads_real"/*) ;;
      *)
        die "upload source escapes fixture uploads root: $req_path"
        ;;
    esac

    actual_hash="$(sha256_file "$src_file")"
    if [ "$actual_hash" != "$req_hash" ]; then
      die "checksum mismatch for $req_path (expected $req_hash, got $actual_hash)"
    fi
  done

  # Phase 2: Copy validated objects into a confined private restore root.
  RESTORE_ROOT="$(mktemp -d)"
  local restore_real
  restore_real="$(cd "$RESTORE_ROOT" && pwd -P)"
  local verified_count=0
  local dst_file dst_parent_real restored_hash
  for req_path in \
    "uploads/vessels/vessel-photo.jpg" \
    "uploads/permits/permit-doc.pdf" \
    "uploads/sonar/sonar-tiles.json"; do
    case "$req_path" in
      "uploads/vessels/vessel-photo.jpg")
        req_hash="$hash_photo"
        req_subdir="uploads/vessels"
        ;;
      "uploads/permits/permit-doc.pdf")
        req_hash="$hash_permit"
        req_subdir="uploads/permits"
        ;;
      "uploads/sonar/sonar-tiles.json")
        req_hash="$hash_sonar"
        req_subdir="uploads/sonar"
        ;;
    esac

    src_file="$ws/$req_path"
    dst_file="$RESTORE_ROOT/$req_path"
    mkdir -p "$RESTORE_ROOT/$req_subdir"
    if [ -L "$RESTORE_ROOT/uploads" ] || [ -L "$RESTORE_ROOT/$req_subdir" ]; then
      die "restore destination directory must not be a symlink: $req_subdir"
    fi
    dst_parent_real="$(cd "$RESTORE_ROOT/$req_subdir" && pwd -P)"
    case "$dst_parent_real" in
      "$restore_real"/*) ;;
      *)
        die "restore destination escapes restore root: $req_path"
        ;;
    esac

    cp "$src_file" "$dst_file"
    if [ -L "$dst_file" ]; then
      die "restored file must not be a symlink: $req_path"
    fi
    restored_hash="$(sha256_file "$dst_file")"
    if [ "$restored_hash" != "$req_hash" ]; then
      die "restored file retrieval checksum mismatch for $req_path"
    fi
    verified_count=$((verified_count + 1))
  done

  # Verify map / sonar survey tile manifest retrieval and JSON structure in restored workspace.
  local sonar_manifest="$RESTORE_ROOT/uploads/sonar/sonar-tiles.json"
  if [ ! -f "$sonar_manifest" ]; then
    die "missing restored sonar tile manifest: uploads/sonar/sonar-tiles.json"
  fi
  scan_for_leaks "$sonar_manifest" "sonar-tiles.json"
  if ! validate_sonar_manifest "$sonar_manifest"; then
    die "invalid sonar tile manifest structure"
  fi
  rm -rf "$RESTORE_ROOT"
  RESTORE_ROOT=""

  end_epoch="$(date +%s)"
  measured_rto=$((end_epoch - start_epoch))

  local rto_source rpo_source
  if [ -n "$SIMULATE_RTO_SECONDS" ]; then
    rto_seconds="$SIMULATE_RTO_SECONDS"
    rto_source="simulated_override"
  else
    rto_seconds="$measured_rto"
    rto_source="elapsed_rehearsal_time"
  fi

  if [ -n "$SIMULATE_RPO_SECONDS" ]; then
    rpo_seconds="$SIMULATE_RPO_SECONDS"
    rpo_source="simulated_override"
  else
    rpo_seconds="$meta_rpo"
    rpo_source="fixture_metadata"
  fi

  if [ "$rto_seconds" -gt "$MAX_RTO_SECONDS" ]; then
    die "RTO threshold exceeded: rto_seconds=$rto_seconds max_rto_seconds=$MAX_RTO_SECONDS"
  fi
  if [ "$rpo_seconds" -gt "$MAX_RPO_SECONDS" ]; then
    die "RPO threshold exceeded: rpo_seconds=$rpo_seconds max_rpo_seconds=$MAX_RPO_SECONDS"
  fi

  local verified_utc
  verified_utc="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  TEMP_REPORT="$(mktemp)"
  cat > "$TEMP_REPORT" <<REPORT
# Recovery Verification Report
verified_utc=$verified_utc
requested_mode=$MODE
executed_mode=synthetic-mock
verification_scope=synthetic-fixture-rehearsal
$drill_note
migration_version=$migration_ver
newest_tx_utc=$newest_tx
newest_tx_source=fixture_metadata
depth_raster_tiles=$depth_tiles
sonar_raster_tiles=$sonar_tiles
verified_objects=$verified_count
rls_boundary_check=passed (synthetic_fixture_metadata)
map_tile_manifest_check=passed (synthetic_fixture_restore)
file_retrieval_check=passed (synthetic_fixture_restore)
elapsed_drill_seconds=$measured_rto
rto_seconds=$rto_seconds
rto_source=$rto_source
max_rto_seconds=$MAX_RTO_SECONDS
rto_threshold_status=passed (rehearsal_threshold_pending_town_approval)
rpo_seconds=$rpo_seconds
rpo_source=$rpo_source
max_rpo_seconds=$MAX_RPO_SECONDS
rpo_threshold_status=passed (rehearsal_threshold_pending_town_approval)
threshold_policy=rehearsal_defaults_pending_town_approval (900s RTO, 3600s RPO)
leak_guard=passed
complete_recovery_verification=unverified (synthetic fixture rehearsal only; no live database or bucket restored)
status=synthetic_rehearsal_passed

## Summary
- Verified: synthetic fixture metadata, synthetic RLS metadata flags, and SHA-256 restore of 3 distinct objects.
- Unverified: live database restore, live RLS queries, live transaction lag, and live object storage retrieval.
REPORT

  emit_report "$TEMP_REPORT"
}

run_postgis_drill() {
  if ! docker_available; then
    die "docker daemon is unavailable; cannot run postgis-drill mode (run with --mode synthetic-mock or start Docker)"
  fi
  if [ ! -f "$DRILL_SCRIPT" ]; then
    die "missing recovery drill script: $DRILL_SCRIPT"
  fi

  local start_epoch end_epoch measured_rto rto_seconds rto_source rpo_seconds rpo_source rpo_threshold_status
  start_epoch="$(date +%s)"
  if ! /bin/bash "$DRILL_SCRIPT"; then
    die "postgis container drill failed"
  fi
  end_epoch="$(date +%s)"
  measured_rto=$((end_epoch - start_epoch))

  if [ -n "$SIMULATE_RTO_SECONDS" ]; then
    rto_seconds="$SIMULATE_RTO_SECONDS"
    rto_source="simulated_override"
  else
    rto_seconds="$measured_rto"
    rto_source="elapsed_drill_time"
  fi

  if [ "$rto_seconds" -gt "$MAX_RTO_SECONDS" ]; then
    die "RTO threshold exceeded: rto_seconds=$rto_seconds max_rto_seconds=$MAX_RTO_SECONDS"
  fi

  if [ -n "$SIMULATE_RPO_SECONDS" ]; then
    rpo_seconds="$SIMULATE_RPO_SECONDS"
    rpo_source="simulated_override"
    if [ "$rpo_seconds" -gt "$MAX_RPO_SECONDS" ]; then
      die "RPO threshold exceeded: rpo_seconds=$rpo_seconds max_rpo_seconds=$MAX_RPO_SECONDS"
    fi
    rpo_threshold_status="passed (simulated_override; rehearsal_threshold_pending_town_approval)"
  else
    rpo_seconds="unverified"
    rpo_source="unmeasured (postgis-drill does not measure transaction lag)"
    rpo_threshold_status="not_evaluated (rpo_seconds unverified; rehearsal_threshold_pending_town_approval)"
  fi

  local verified_utc
  verified_utc="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  TEMP_REPORT="$(mktemp)"
  cat > "$TEMP_REPORT" <<REPORT
# Recovery Verification Report
verified_utc=$verified_utc
requested_mode=$MODE
executed_mode=postgis-drill
verification_scope=postgis-component-drill
postgis_container_drill=passed (synthetic_container_drill)
rls_boundary_check=passed (synthetic_container_query)
map_tile_manifest_check=skipped (not exercised by postgis-drill)
file_retrieval_check=skipped (not exercised by postgis-drill)
verified_objects=unverified (not exercised by postgis-drill)
elapsed_drill_seconds=$measured_rto
rto_seconds=$rto_seconds
rto_source=$rto_source
max_rto_seconds=$MAX_RTO_SECONDS
rto_threshold_status=passed (rehearsal_threshold_pending_town_approval)
rpo_seconds=$rpo_seconds
rpo_source=$rpo_source
max_rpo_seconds=$MAX_RPO_SECONDS
rpo_threshold_status=$rpo_threshold_status
threshold_policy=rehearsal_defaults_pending_town_approval (900s RTO, 3600s RPO)
leak_guard=passed
complete_recovery_verification=unverified (component drill only; transaction lag, upload retrieval, and live backups not verified)
status=component_drill_passed

## Summary
- Verified: isolated PostGIS container drill with synthetic raster data and synthetic harbor_app RLS query.
- Skipped or unverified: transaction lag (RPO), upload manifest retrieval, and live production backup restore.
REPORT

  emit_report "$TEMP_REPORT"
}

case "$MODE" in
  synthetic-mock)
    run_synthetic_mock "postgis_container_drill=skipped (synthetic-mock mode)"
    ;;
  postgis-drill)
    run_postgis_drill
    ;;
  auto)
    if docker_available; then
      run_postgis_drill
    else
      run_synthetic_mock "postgis_container_drill=skipped (docker unavailable)"
    fi
    ;;
esac
