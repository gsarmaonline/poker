#!/usr/bin/env bash
# End-to-end test of pgproxy against real Postgres, with and without PgBouncer.
set -uo pipefail
cd "$(dirname "$0")"
export WORK="$(mktemp -d)"
dc() { docker compose "$@"; }
cleanup() { dc down -v --remove-orphans >/dev/null 2>&1; rm -rf "$WORK"; }
trap cleanup EXIT

(cd .. && CGO_ENABLED=0 GOOS=linux go build -o "$WORK/pgproxy" ./cmd/pgproxy) || exit 1
openssl req -x509 -newkey rsa:2048 -nodes -subj /CN=postgres -days 1 \
  -keyout "$WORK/key.pem" -out "$WORK/cert.pem" 2>/dev/null || exit 1

failed=0
check() { # name, expected substring, actual
  if [[ "$3" == *"$2"* ]]; then echo "  PASS  $1"
  else echo "  FAIL  $1"; echo "        want: $2"; echo "        got:  $3"; failed=1; fi
}
q() { local app=$1; shift; dc exec -T "$app" psql -XtA "$@" 2>&1; }
admin() { dc exec -T db psql -XtA -U dev -d myapp_base -v ON_ERROR_STOP=1 -c "$1"; }

suite() {
  export UPSTREAM=$1
  echo; echo "== upstream: $UPSTREAM"
  dc down -v --remove-orphans >/dev/null 2>&1
  dc up -d --wait >/dev/null 2>&1 || { echo "compose up failed"; dc logs; exit 1; }
  admin "create table users(name text); insert into users values ('alice');" >/dev/null
  admin "create database myapp_feature_a template myapp_base" >/dev/null
  admin "create database myapp_feature_b template myapp_base" >/dev/null
  sleep 2

  check "env a lands in its fork" myapp_feature_a "$(q app-a -c 'select current_database()')"
  check "env b lands in its fork" myapp_feature_b "$(q app-b -c 'select current_database()')"
  check "fork has base data" alice "$(q app-b -c 'select name from users')"
  q app-a -c 'alter table users add column age int' >/dev/null
  check "migration applies in a" age "$(q app-a -c "select column_name from information_schema.columns where table_name='users'")"
  check "migration invisible to b" 0 "$(q app-b -c "select count(*) from information_schema.columns where column_name='age'")"
  check "a cannot name b's database" "no route" "$(q app-a -d myapp_feature_b -c 'select 1')"
  check "wrong password rejected" "authentication failed" "$(dc exec -T -e PGPASSWORD=nope app-a psql -XtA -c 'select 1' 2>&1)"
  check "TLS" myapp_feature_a "$(q app-a -d 'dbname=myapp sslmode=require' -c 'select current_database()')"
  check "direct TLS (pg17)" myapp_feature_a "$(q app-a -d 'dbname=myapp sslmode=require sslnegotiation=direct' -c 'select current_database()')"
  local start=$SECONDS out
  out="$(dc exec -T app-a timeout -s INT 3 psql -XtA -c 'select pg_sleep(30)' 2>&1)"
  check "query cancellation" "canceling statement due to user request" "$out"
  check "cancellation was prompt" yes "$( ((SECONDS - start < 15)) && echo yes || echo "took $((SECONDS - start))s")"
  dc exec -T app-a sh -c 'pgbench -i -q >/dev/null 2>&1'
  check "20 concurrent clients" "number of failed transactions: 0" "$(dc exec -T app-a pgbench -c 20 -j 4 -T 5 -S 2>&1)"
}

suite db:5432
suite bouncer:5432
echo; ((failed)) && echo "SOME CHECKS FAILED" || echo "ALL CHECKS PASSED"
exit $failed
