#!/usr/bin/env bash
# Run from a private maintenance job with dev web stopped. Keep the old database for recovery.
set -euo pipefail
if [[ ${RAILWAY_ENVIRONMENT_NAME:-} != dev || ${RAILWAY_GIT_BRANCH:-} != development ||
      -z ${RAILWAY_ENVIRONMENT_ID:-} || ${1:-} != "reset-dev-$RAILWAY_ENVIRONMENT_ID" ]]; then
  echo "Requires dev, its branch and reset-dev-<environment UUID>." >&2
  exit 1
fi
: "${PGPASSWORD:?Set the dev database owner password in the maintenance job}"
psql -X -v ON_ERROR_STOP=1 --host=harbor-db.railway.internal --username=postgres --port=5432 --dbname=postgres <<'SQL'
SELECT pg_advisory_lock(652);
-- A busy database stops the rename. Do not terminate any sessions.
SELECT format('ALTER DATABASE pierkeeper_dev RENAME TO %I',
              'retired_dev_' || to_char(clock_timestamp(), 'YYYYMMDDHH24MISS')) \gexec
CREATE DATABASE pierkeeper_dev TEMPLATE template0;
SQL
echo "Redeploy dev with a fresh bucket. The migration command seeds the empty database."
