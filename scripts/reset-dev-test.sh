#!/usr/bin/env bash
# Isolate the real reset script from the network. Only this container resolves the private name.
set -euo pipefail
cd "$(dirname "$0")"
{
cat <<'DRILL'
set -euo pipefail
cd /tmp
initdb -D cluster -A trust >/dev/null
pg_ctl -D cluster -l /tmp/db.log -w start
for db in pierkeeper_dev staging production; do
  createdb "$db"
  psql -Xq -d "$db" -c "CREATE TABLE sample AS SELECT 652 AS marker"
done
cat >reset.sh <<'RESET'
DRILL
cat reset-dev.sh
cat <<'DRILL'
RESET
export RAILWAY_ENVIRONMENT_ID=isolated RAILWAY_GIT_BRANCH=development PGPASSWORD=unused
for site in production staging dev; do
  if RAILWAY_ENVIRONMENT_NAME=$site bash reset.sh reset-dev-wrong; then exit 1; fi
done
if RAILWAY_ENVIRONMENT_NAME=staging bash reset.sh reset-dev-isolated; then exit 1; fi
export RAILWAY_ENVIRONMENT_NAME=dev
if RAILWAY_GIT_BRANCH=dev bash reset.sh reset-dev-isolated; then exit 1; fi
bash reset.sh reset-dev-isolated
test "$(psql -XAt -d pierkeeper_dev -c "SELECT to_regclass('sample') IS NULL")" = t
retired=$(psql -XAt -d postgres -c "SELECT datname FROM pg_database WHERE datname LIKE 'retired_dev_%'")
for db in "$retired" staging production; do
  test "$(psql -XAt -d "$db" -c 'SELECT marker FROM sample')" = 652
done
pg_ctl -D cluster -w stop
echo "Dev reset preserved staging, production and archived dev markers."
DRILL
} | docker run --rm -i --network none --add-host harbor-db.railway.internal:127.0.0.1 --user postgres imresamu/postgis:16-3.4 bash -seu
