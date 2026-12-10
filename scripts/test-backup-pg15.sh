#!/usr/bin/env bash
# Exercise the exact client stage used by both runtime images against PG15.
set -euo pipefail
repo_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
test_id="rss-pal-pg15-regression-$$"
test_dir=$(mktemp -d)
cleanup() {
  docker rm -f "$test_id" >/dev/null 2>&1 || true
  docker image rm "$test_id-api" "$test_id-worker" >/dev/null 2>&1 || true
  rm -rf "$test_dir"
}
trap cleanup EXIT
docker run --rm -d --name "$test_id" -e POSTGRES_PASSWORD=test-only \
  -e POSTGRES_DB=source postgres:15-alpine >/dev/null
ready=false
for attempt in {1..30}; do
  if docker exec "$test_id" pg_isready -U postgres -d source >/dev/null 2>&1; then ready=true; break; fi
  sleep 1
done
if [ "$ready" != true ]; then echo 'PG15 test database did not start' >&2; exit 1; fi
docker exec "$test_id" psql -U postgres -d source -v ON_ERROR_STOP=1 \
  -c "CREATE TABLE backup_probe (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, body text NOT NULL); INSERT INTO backup_probe(body) VALUES ('pg15-roundtrip');" >/dev/null
for target in api worker; do
  dockerfile=backend/Dockerfile
  if [ "$target" = worker ]; then dockerfile=backend/Dockerfile.worker; fi
  docker build --target backup-client -t "$test_id-$target" -f "$repo_dir/$dockerfile" "$repo_dir/backend"
  docker run --rm "$test_id-$target" pg_dump --version | grep -E '^pg_dump \(PostgreSQL\) 15\.'
  docker run --rm "$test_id-$target" pg_restore --version | grep -E '^pg_restore \(PostgreSQL\) 15\.'
  docker run --rm --network "container:$test_id" -e PGHOST=127.0.0.1 -e PGUSER=postgres \
    -e PGPASSWORD=test-only -e PGDATABASE=source "$test_id-$target" \
    pg_dump --format=custom --no-owner --no-privileges --no-password > "$test_dir/$target.dump"
  docker exec "$test_id" createdb -U postgres "restore_$target"
  docker run --rm -i --network "container:$test_id" -e PGHOST=127.0.0.1 -e PGUSER=postgres \
    -e PGPASSWORD=test-only "$test_id-$target" pg_restore \
    --dbname="restore_$target" --no-owner --no-privileges --exit-on-error < "$test_dir/$target.dump"
  restored=$(docker exec "$test_id" psql -U postgres -d "restore_$target" -Atc 'SELECT id::text || body FROM backup_probe')
  test "$restored" = '1pg15-roundtrip'
  echo "$target: PG15 dump/restore roundtrip passed"
done
