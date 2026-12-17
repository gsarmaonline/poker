#!/usr/bin/env bash
# End-to-end test of the poker CLI: real git worktrees, real containers.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
tmp="$(cd "$(mktemp -d)" && pwd -P)"
export POKER_HOME="$tmp/home" POKER_PORT="${POKER_PORT:-18089}" POKER_PROXY_NAME=poker-e2e-proxy
proj=pokere2e
cleanup() {
  docker rm -f $POKER_PROXY_NAME >/dev/null 2>&1
  for p in feature-auth ui main shared; do
    ids=$(docker ps -aq --filter "label=com.docker.compose.project=poker-initapp--$p")
    [ -n "$ids" ] && docker rm -f $ids >/dev/null 2>&1
    docker network rm "poker-initapp--$p" "poker-initapp--${p}_default" >/dev/null 2>&1
    ids=$(docker ps -aq --filter "label=dev.poker.env=poker-$proj--$p")
    [ -n "$ids" ] && docker rm -f $ids >/dev/null 2>&1
    ids=$(docker ps -aq --filter "label=com.docker.compose.project=poker-$proj--$p")
    [ -n "$ids" ] && docker rm -f $ids >/dev/null 2>&1
    vols=$(docker volume ls -q --filter "label=com.docker.compose.project=poker-$proj--$p")
    [ -n "$vols" ] && docker volume rm $vols >/dev/null 2>&1
    docker network rm "poker-$proj--$p" "poker-$proj--${p}_default" >/dev/null 2>&1
  done
  docker image rm poker-$proj--main-web poker-$proj--feature-auth-web >/dev/null 2>&1
  rm -rf "$tmp"
}
trap cleanup EXIT
(cd "$here/.." && go build -o "$tmp/poker" ./cmd/poker) || exit 1
poker() { "$tmp/poker" "$@"; }
failed=0
check() { # name, expected substring, actual
  if [[ "$3" == *"$2"* ]]; then echo "  PASS  $1"
  else echo "  FAIL  $1"; echo "        want: $2"; echo "        got:  $3"; failed=1; fi
}
get() { # host, expected: retries while the container comes up
  local out
  for _ in $(seq 15); do
    out=$(curl -s -m 2 -H "Host: $1" "http://127.0.0.1:$POKER_PORT/")
    [[ "$out" == *"$2"* ]] && break; sleep 1
  done; echo "$out"
}
psql_db() { docker exec "poker-$proj--shared-postgres-1" psql -XtA -U dev -d "$1" -c "$2" 2>&1; }
psql_in() { psql_db myapp "$1"; }
app_sql() { # env, database, sql: run from inside that environment's web container
  docker exec "poker-$proj--$1-web-1" psql -XtA -d "$2" -c "$3" 2>&1; }

echo "== init, then up, with no editing"
mkdir "$tmp/initapp" && cd "$tmp/initapp"
cat > compose.yaml <<'YAML'
services:
  web:
    image: python:3.12-alpine
    working_dir: /app
    ports: ["39124:3000"]
    volumes: ["./:/app"]
    command: python -m http.server 3000
YAML
echo "hello from init" > index.html
git init -q -b main .
check "init writes the web port" "web: 3000" "$(poker init)"
check "init won't overwrite poker.yaml" "already exists" "$(poker init 2>&1)"
poker up >/dev/null 2>&1
check "up works with the generated config" "hello from init" "$(get initapp.poker.localhost "hello from init")"
poker rm main >/dev/null 2>&1

mkdir "$tmp/app" && cd "$tmp/app"
cat > compose.yaml <<'YAML'
services:
  web:
    build: .
    container_name: would-collide
    ports: ["39123:3000"]
    volumes: ["scratch:/scratch"]
    depends_on: [postgres]
  postgres:
    image: postgres:17-alpine
    environment:
      POSTGRES_USER: dev
      POSTGRES_PASSWORD: devpass
      POSTGRES_DB: myapp
    healthcheck:
      test: ["CMD", "pg_isready", "-h", "127.0.0.1", "-U", "dev"]
      interval: 1s
      retries: 30
volumes:
  scratch:
YAML
cat > Dockerfile <<'DOCKER'
FROM postgres:17-alpine
ENTRYPOINT []
ENV PGUSER=dev PGPASSWORD=devpass PGHOST=postgres PGSSLMODE=disable
RUN apk add --no-cache busybox-extras
COPY index.html /www/index.html
CMD ["httpd", "-f", "-p", "3000", "-h", "/www"]
DOCKER
cat > poker.yaml <<YAML
project: $proj
expose:
  web: 3000
copy: [.env]
databases:
  app: {service: postgres, name: myapp}
  analytics: {service: postgres, name: analytics, mode: shared}
YAML
echo "hello from main" > index.html
echo ".env" > .gitignore
echo "SECRET=1" > .env
git init -q -b main . && git add . && git -c user.email=e2e@example.invalid -c user.name=e2e commit -qm init

echo "== main"
poker up || exit 1
check "main is served on its hostname" "hello from main" "$(get $proj.poker.localhost "hello from main")"
psql_in "create table t(v text); insert into t values ('keep-me')" >/dev/null
psql_in "create database analytics" >/dev/null
docker exec poker-$proj--main-web-1 sh -c 'echo main > /scratch/owner'
# Hold a connection to main's database open while the branch forks it.
docker exec -d poker-$proj--main-web-1 psql -d myapp -c "select pg_sleep(600)"
sleep 1

echo "== branch"
git branch feature/auth
git switch -q feature/auth
echo "hello from auth" > index.html
git -c user.email=e2e@example.invalid -c user.name=e2e commit -qam auth
git switch -q main
poker add feature/auth || exit 1
wt="$tmp/app-feature-auth"
check "branch is served on its hostname" "hello from auth" "$(get feature-auth.$proj.poker.localhost "hello from auth")"
check "main is unaffected" "hello from main" "$(get $proj.poker.localhost "hello from main")"
check "copy: brings over ignored files" "SECRET=1" "$(cat "$wt/.env")"
check "named volumes are per environment" "empty" "$(docker exec poker-$proj--feature-auth-web-1 sh -c 'cat /scratch/owner 2>/dev/null || echo empty')"
sleep 1
echo "== fork"
fork=$(app_sql feature-auth myapp "select current_database()")
check "branch connecting to myapp lands in its fork" "myapp_feature_auth_poker_" "$fork"
check "main connecting to myapp lands in myapp" "myapp" "$(app_sql main myapp 'select current_database()')"
check "fork has main's data, copied while main was connected" "keep-me" "$(app_sql feature-auth myapp 'select v from t')"
app_sql feature-auth myapp "alter table t add column branch_only int" >/dev/null
check "branch migration doesn't touch main" "0" "$(psql_in "select count(*) from information_schema.columns where column_name='branch_only'")"
psql_in "create table after_fork()" >/dev/null
check "main's later changes don't reach the fork" "f" "$(app_sql feature-auth myapp "select to_regclass('after_fork') is not null")"
app_sql feature-auth analytics "create table from_branch()" >/dev/null
check "a shared database on the same server stays shared" "t" "$(psql_db analytics "select to_regclass('from_branch') is not null")"
check "branch can't reach databases that aren't configured" "no route" "$(app_sql feature-auth template1 'select 1')"
check "ls shows database modes" "analytics=shared,app=fork" "$(poker ls)"
check "only one postgres is running" "1" "$(docker ps -q --filter label=com.docker.compose.service=postgres --filter label=com.docker.compose.project=poker-$proj--shared | wc -l | tr -d ' ')"
check "unknown hostname is a 404" "no environment is serving" "$(curl -s -H "Host: nope.$proj.poker.localhost" http://127.0.0.1:$POKER_PORT/)"
out="$(poker ls)"
check "ls shows main" "http://$proj.poker.localhost:$POKER_PORT" "$out"
check "ls shows the branch" "http://feature-auth.$proj.poker.localhost:$POKER_PORT" "$out"
check "up is idempotent" "http://feature-auth" "$(cd "$wt" && poker up 2>&1)"
sleep 1
check "...and doesn't re-fork over the branch's data" "1" "$(app_sql feature-auth myapp "select count(*) from information_schema.columns where column_name='branch_only'")"

echo "== --db override"
poker add ui --db app=shared >/dev/null 2>&1
check "--db app=shared uses main's database" "myapp" "$(app_sql ui myapp 'select current_database()')"
poker rm ui >/dev/null 2>&1
check "removing it leaves main's database alone" "keep-me" "$(psql_in 'select v from t')"

echo "== rm only drops what poker marked"
psql_in "comment on database \"$fork\" is 'someone else''s'" >/dev/null
check "up refuses a fork name it doesn't own" "refusing to touch it" "$(cd "$wt" && poker up 2>&1)"
cp "$POKER_HOME/envs/$proj--feature-auth.json" "$tmp/state.bak"
psql_in "create database bystander" >/dev/null
sed -i.orig "s/\"fork\": \"$fork\"/\"fork\": \"bystander\"/" "$POKER_HOME/envs/$proj--feature-auth.json"
rm "$POKER_HOME/envs/$proj--feature-auth.json.orig"
check "rm won't drop an unmarked database, even if state names it" "leaving database bystander in place" "$(poker rm feature-auth 2>&1)"
check "...it still exists" "1" "$(psql_in "select count(*) from pg_database where datname='bystander'")"
# Restore a normal environment for the remaining tests.
psql_in "drop database \"$fork\" with (force)" >/dev/null
poker add feature/auth >/dev/null 2>&1
check "environment can be recreated" "hello from auth" "$(get feature-auth.$proj.poker.localhost "hello from auth")"

echo "== edited config"
sed -i.orig 's/name: myapp}/name: analytics_typo}/' poker.yaml && rm poker.yaml.orig

echo "== port conflict"
docker rm -f $POKER_PROXY_NAME >/dev/null
python3 -m http.server 18097 --bind ::1 -d "$tmp/app" >/dev/null 2>&1 & squatter=$!
sleep 1
check "refuses a port something else is using" "already listening on port 18097" "$(POKER_PORT=18097 poker up 2>&1)"
kill $squatter; wait $squatter 2>/dev/null
poker up >/dev/null 2>&1
check "remembers POKER_PORT" ":18089" "$(env -u POKER_PORT "$tmp/poker" ls)"

echo "== proxy replacement"
docker rm -f $POKER_PROXY_NAME >/dev/null
export POKER_PORT=18089
poker up >/dev/null 2>&1
check "a new proxy reconnects to existing environments" "hello from auth" "$(get feature-auth.$proj.poker.localhost "hello from auth")"

echo "== rm"
echo "unsaved work" > "$wt/notes.txt"
check "rm refuses a dirty worktree" "uncommitted changes" "$(poker rm feature-auth 2>&1)"
check "...and leaves the file" "unsaved work" "$(cat "$wt/notes.txt")"
check "...and leaves it running" "hello from auth" "$(get feature-auth.$proj.poker.localhost "hello from auth")"
rm "$wt/notes.txt"
poker rm feature-auth || failed=1
check "worktree is gone" "gone" "$([ -e "$wt" ] && echo present || echo gone)"
check "branch is kept" "feature/auth" "$(git branch --list feature/auth)"
check "containers are gone" "0" "$(docker ps -aq --filter label=com.docker.compose.project=poker-$proj--feature-auth | wc -l | tr -d ' ')"
check "volumes are gone" "0" "$(docker volume ls -q --filter label=com.docker.compose.project=poker-$proj--feature-auth | wc -l | tr -d ' ')"
check "network is gone" "gone" "$(docker network inspect poker-$proj--feature-auth >/dev/null 2>&1 && echo present || echo gone)"
check "fork is dropped" "0" "$(psql_in "select count(*) from pg_database where datname='$fork'")"
check "editing poker.yaml didn't change what rm dropped" "keep-me" "$(psql_in 'select v from t')"
check "main still serves" "hello from main" "$(get $proj.poker.localhost "hello from main")"
poker rm main || failed=1
check "rm main never removes the main worktree" "hello from main" "$(cat "$tmp/app/index.html")"
check "rm main leaves shared data" "keep-me" "$(psql_in 'select v from t')"

echo; ((failed)) && echo "SOME CHECKS FAILED" || echo "ALL CHECKS PASSED"
exit $failed
