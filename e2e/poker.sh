#!/usr/bin/env bash
# End-to-end test of the poker CLI: real git worktrees, real containers.
set -uo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
tmp="$(cd "$(mktemp -d)" && pwd -P)"
export POKER_HOME="$tmp/home" POKER_PORT="${POKER_PORT:-18089}" POKER_PROXY_NAME=poker-e2e-proxy
proj=pokere2e
cleanup() {
  docker rm -f $POKER_PROXY_NAME >/dev/null 2>&1
  for p in main feature-auth shared; do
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
psql_in() { docker exec "poker-$proj--shared-postgres-1" psql -XtA -U dev -d myapp -c "$1" 2>&1; }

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
FROM alpine:3.20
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
  app: {service: postgres, mode: shared}
YAML
echo "hello from main" > index.html
echo ".env" > .gitignore
echo "SECRET=1" > .env
git init -q -b main . && git add . && git -c user.email=e2e@example.invalid -c user.name=e2e commit -qm init

echo "== main"
poker up || exit 1
check "main is served on its hostname" "hello from main" "$(get $proj.poker.localhost "hello from main")"
psql_in "create table t(v text); insert into t values ('keep-me')" >/dev/null
docker exec poker-$proj--main-web-1 sh -c 'echo main > /scratch/owner'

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
check "branch reaches shared postgres by service name" "open" "$(docker exec poker-$proj--feature-auth-web-1 sh -c 'nc -z -w 3 postgres 5432 && echo open')"
check "only one postgres is running" "1" "$(docker ps -q --filter label=com.docker.compose.service=postgres --filter label=com.docker.compose.project=poker-$proj--shared | wc -l | tr -d ' ')"
check "unknown hostname is a 404" "no environment is serving" "$(curl -s -H "Host: nope.$proj.poker.localhost" http://127.0.0.1:$POKER_PORT/)"
out="$(poker ls)"
check "ls shows main" "http://$proj.poker.localhost:$POKER_PORT" "$out"
check "ls shows the branch" "http://feature-auth.$proj.poker.localhost:$POKER_PORT" "$out"
check "up is idempotent" "http://feature-auth" "$(cd "$wt" && poker up 2>&1)"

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
check "shared data survives" "keep-me" "$(psql_in 'select v from t')"
check "main still serves" "hello from main" "$(get $proj.poker.localhost "hello from main")"
poker rm main || failed=1
check "rm main never removes the main worktree" "hello from main" "$(cat "$tmp/app/index.html")"
check "rm main leaves shared data" "keep-me" "$(psql_in 'select v from t')"

echo; ((failed)) && echo "SOME CHECKS FAILED" || echo "ALL CHECKS PASSED"
exit $failed
