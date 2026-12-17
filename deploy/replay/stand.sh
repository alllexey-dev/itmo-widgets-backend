#!/usr/bin/env bash
# The replay stand of the Go rewrite: the Kotlin and the Go backend side by side on copies of one database
# snapshot, compared request by request. docs/go-rewrite/replay.md has the details.
#
#   deploy/replay/stand.sh up [--snapshot empty|PATH] [--port-base N]   build both images, create the databases, wait
#                                                                      (REPLAY_KOTLIN_IMAGE names another Kotlin release)
#   deploy/replay/stand.sh run [--no-reset] [driver flags]             fresh databases, then every scenario
#   deploy/replay/stand.sh reset                                       fresh copies of the snapshot, backends restarted
#   deploy/replay/stand.sh bench [driver flags]                        latency of the main routes on both sides
#   deploy/replay/stand.sh rehearse                                    the rollback rehearsal on a scratch database
#   deploy/replay/stand.sh status | env | logs [service] | psql kotlin|go|snapshot
#   deploy/replay/stand.sh rebuild-fake                                rebuild and restart the fake after a change
#   deploy/replay/stand.sh rebuild-go                                  rebuild and restart the Go backend after a change
#   deploy/replay/stand.sh down [--keep-images]                        remove containers, network, volumes, images
#
# Every command takes --project NAME (or REPLAY_PROJECT); the default is iwb-replay-<directory of the checkout>, so
# stands of different worktrees never meet. The published ports are REPLAY_PORT_BASE + 0..4 (default derived from
# the project name); the state (keys, stand.env, reports) is in <checkout>/.replay/<project>, which git ignores.
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
compose_file="$root/deploy/replay/compose.yaml"
export DOCKER_HOST=${DOCKER_HOST:-unix://$HOME/.colima/default/docker.sock}

cmd=${1:-}
[ -n "$cmd" ] || { sed -n '2,18p' "$0" >&2; exit 2; }
shift

project=${REPLAY_PROJECT:-iwb-replay-$(basename "$root" | tr -c 'a-zA-Z0-9\n' '-' | tr 'A-Z' 'a-z')}
snapshot=empty
port_base=${REPLAY_PORT_BASE:-}
# The Kotlin release the Go backend is compared with; the last one before the rewrite.
kotlin_image=${REPLAY_KOTLIN_IMAGE:-ghcr.io/alllexey-dev/itmo-widgets-backend:v1.23.1}
keep_images=false
no_reset=false
rest=()
while [ $# -gt 0 ]; do
  case $1 in
    --project) project=$2; shift 2 ;;
    --snapshot) snapshot=$2; shift 2 ;;
    --port-base) port_base=$2; shift 2 ;;
    --keep-images) keep_images=true; shift ;;
    --no-reset) no_reset=true; shift ;;
    *) rest+=("$1"); shift ;;
  esac
done

state="$root/.replay/$project"
envfile="$state/stand.env"

log() { printf '[stand %s] %s\n' "$project" "$*" >&2; }
die() { log "error: $*"; exit 1; }

dc() { docker compose -p "$project" -f "$compose_file" --env-file "$envfile" "$@"; }

var() { sed -n "s/^$1=//p" "$envfile" | tail -n 1; }

set_var() {
  local name=$1 value=$2
  if grep -q "^$name=" "$envfile"; then
    local tmp
    tmp=$(mktemp)
    grep -v "^$name=" "$envfile" > "$tmp"
    cat "$tmp" > "$envfile"
    rm -f "$tmp"
  fi
  printf '%s=%s\n' "$name" "$value" >> "$envfile"
}

require_stand() { [ -f "$envfile" ] || die "no stand $project (run: deploy/replay/stand.sh up)"; }

psql_admin() { dc exec -T -e PGOPTIONS='-c client_min_messages=warning' db psql -v ON_ERROR_STOP=1 -U postgres -d replay_admin -qAt "$@"; }

port_free() { ! (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; }

wait_http() { # url, seconds
  local url=$1 deadline=$((SECONDS + $2))
  until [ "$(curl -s -o /dev/null -w '%{http_code}' --max-time 5 "$url" || true)" = 200 ]; do
    [ $SECONDS -lt $deadline ] || return 1
    sleep 1
  done
}

write_env() {
  mkdir -p "$state"
  local key=""
  [ -f "$envfile" ] && key=$(var REPLAY_IDENTITY_KEY)
  if [ -z "$port_base" ]; then
    # 20000-28990 in steps of 10, from the project name.
    port_base=$((20000 + ($(printf '%s' "$project" | cksum | cut -d' ' -f1) % 900) * 10))
  fi
  [ -n "$key" ] || key=$(cd "$root" && go run ./cmd/replay identity-key)
  cat > "$envfile" <<EOF
# Written by deploy/replay/stand.sh up; read by docker compose and by the driver.
REPLAY_PROJECT=$project
REPLAY_STATE=$state
REPLAY_COMPOSE_FILE=$compose_file
REPLAY_SNAPSHOT=$snapshot
REPLAY_PORT_BASE=$port_base
REPLAY_PORT_KOTLIN=$port_base
REPLAY_PORT_GO=$((port_base + 1))
REPLAY_PORT_DB=$((port_base + 2))
REPLAY_PORT_FAKE=$((port_base + 3))
REPLAY_PORT_REHEARSAL=$((port_base + 4))
REPLAY_DB_ADMIN_PASSWORD=replay
REPLAY_DB_PASSWORD=replay
REPLAY_IDENTITY_KEY=$key
REPLAY_KOTLIN_IMAGE=$kotlin_image
EOF
}

# The Kotlin side is the last Kotlin release: its sources left the repository with the Go rewrite. The jar is copied
# out of the published image (amd64 only; a jar runs anywhere) and kept in the state of the stand.
kotlin_jar() {
  local image=$1 dir="$state/kotlin"
  mkdir -p "$dir"
  # The image the release had (its deploy/Dockerfile). A file, not an inline one: the legacy builder reads only files.
  cat > "$dir/Dockerfile" <<'DOCKERFILE'
FROM eclipse-temurin:21-jre
WORKDIR /app
COPY --chown=10001:10001 app.jar app.jar
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["java", "-jar", "/app/app.jar"]
DOCKERFILE
  if [ -f "$dir/app.jar" ] && [ "$(cat "$dir/image" 2>/dev/null)" = "$image" ]; then
    return 0
  fi
  log "taking the Kotlin jar out of $image"
  docker pull -q --platform linux/amd64 "$image" >/dev/null || die "cannot pull $image"
  local id
  id=$(docker create --platform linux/amd64 "$image")
  docker cp "$id:/app/app.jar" "$dir/app.jar" >/dev/null || { docker rm "$id" >/dev/null; die "no /app/app.jar in $image"; }
  docker rm "$id" >/dev/null
  printf '%s\n' "$image" > "$dir/image"
}

trust_store() {
  [ -f "$state/cacerts" ] && return 0
  log "making the JVM trust store with the stand CA"
  # Without a password, as the JDK's own cacerts: the JVM opens its default trust store with no password, and a
  # PKCS12 store whose certificates are encrypted then reads as empty.
  docker run --rm -v "$state:/w" --entrypoint keytool eclipse-temurin:21-jre \
    -J-Dkeystore.pkcs12.certProtectionAlgorithm=NONE -J-Dkeystore.pkcs12.macAlgorithm=NONE \
    -importcert -noprompt -alias replay-stand-ca -file /w/ca.pem -keystore /w/cacerts -storetype PKCS12 \
    -storepass changeit >/dev/null
  chmod 644 "$state/cacerts"
}

restore_snapshot() {
  psql_admin -c 'DROP DATABASE IF EXISTS snapshot' -c 'CREATE DATABASE snapshot OWNER iw_app TEMPLATE template0'
  [ "$snapshot" = empty ] && return 0
  [ -f "$snapshot" ] || die "no snapshot file $snapshot"
  log "restoring $snapshot into the snapshot database"
  local magic
  magic=$(head -c 5 "$snapshot" | od -An -c | tr -d ' \n')
  case $snapshot in
    *.gz) gunzip -c "$snapshot" | dc exec -T -e PGOPTIONS='-c role=iw_app' db psql -q -U postgres -d snapshot -v ON_ERROR_STOP=0 ;;
    *)
      if [ "$magic" = PGDMP ]; then
        dc exec -T db pg_restore -U postgres -d snapshot --no-owner --no-privileges --role=iw_app < "$snapshot" || \
          log "pg_restore reported errors (see above)"
      else
        dc exec -T -e PGOPTIONS='-c role=iw_app' db psql -q -U postgres -d snapshot -v ON_ERROR_STOP=0 < "$snapshot"
      fi ;;
  esac
}

reset() {
  require_stand
  log "stopping the backends"
  dc --profile backends stop kotlin go >/dev/null 2>&1 || true
  dc --profile backends rm -f kotlin go >/dev/null 2>&1 || true
  local template=template0
  [ "$(var REPLAY_SNAPSHOT)" = empty ] || template=snapshot
  log "fresh databases kotlin and go from $template"
  psql_admin -c 'DROP DATABASE IF EXISTS kotlin' -c 'DROP DATABASE IF EXISTS go' \
    -c "CREATE DATABASE kotlin OWNER iw_app TEMPLATE $template" -c "CREATE DATABASE go OWNER iw_app TEMPLATE $template"
  set_var REPLAY_RESET_AT "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  # Keys a stand made before a new key file existed get it now (the backends mount every file of the state).
  (cd "$root" && go run ./cmd/replay keys -dir "$state")
  dc --profile backends up -d kotlin go
  log "waiting for both backends"
  wait_http "http://127.0.0.1:$(var REPLAY_PORT_GO)/api/health" 120 || { dc logs --tail 50 go; die "Go is not up"; }
  wait_http "http://127.0.0.1:$(var REPLAY_PORT_KOTLIN)/api/app/version-info" 240 || { dc logs --tail 80 kotlin; die "Kotlin is not up"; }
  # The answered Kotlin probe counts in stats_daily; one on Go too keeps the daily counters of the two equal.
  curl -fsS -o /dev/null "http://127.0.0.1:$(var REPLAY_PORT_GO)/api/app/version-info" || true
  log "both backends answer: kotlin 127.0.0.1:$(var REPLAY_PORT_KOTLIN), go 127.0.0.1:$(var REPLAY_PORT_GO)"
}

up() {
  if [ -f "$envfile" ] && dc ps -q db 2>/dev/null | grep -q .; then
    die "stand $project is up already (down first, or use reset)"
  fi
  write_env
  for p in 0 1 2 3 4; do
    port_free $((port_base + p)) || die "port $((port_base + p)) is taken: pass --port-base N"
  done
  (cd "$root" && go run ./cmd/replay keys -dir "$state")
  trust_store
  kotlin_jar "$kotlin_image"
  log "building the images (tool, kotlin, go)"
  dc --profile backends build fake kotlin go
  dc up -d --wait db
  dc up -d fake fwd
  psql_admin -c "DO \$\$ BEGIN IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'iw_app') THEN
    CREATE ROLE iw_app LOGIN PASSWORD 'replay'; END IF; END \$\$"
  wait_http "http://127.0.0.1:$(var REPLAY_PORT_FAKE)/_stand/health" 30 || die "the fake does not answer"
  restore_snapshot
  reset
  log "stand $project is up; state in $state"
}

down() {
  [ -f "$envfile" ] || die "no stand $project"
  dc --profile backends --profile rehearsal down -v --remove-orphans
  if [ "$keep_images" = false ]; then
    docker image rm -f "$project-tool:latest" "$project-kotlin:latest" "$project-go:latest" >/dev/null 2>&1 || true
  fi
  log "stand $project is down (state and reports kept in $state)"
}

driver() { (cd "$root" && go run ./cmd/replay "$@"); }

# The rollback rehearsal: the Go and the Kotlin image take turns on one scratch database, never at the same time
# (one Compose service, stopped and checked before the next image starts).
rehearse_start() { # image label
  local image=$1 label=$2
  if [ -n "$(dc --profile rehearsal ps -q rehearsal 2>/dev/null)" ]; then
    die "a rehearsal backend still exists; refusing to start a second one"
  fi
  REHEARSAL_IMAGE=$image dc --profile rehearsal up -d rehearsal >/dev/null
  if ! wait_http "http://127.0.0.1:$(var REPLAY_PORT_REHEARSAL)/api/app/version-info" 240; then
    dc --profile rehearsal logs rehearsal | tail -n 60
    die "$label did not come up on the scratch database"
  fi
}

rehearse_stop() { # label -> prints its log lines about migrations
  local label=$1 out="$state/rehearsal-$2.log"
  REHEARSAL_IMAGE=none dc --profile rehearsal logs --no-color rehearsal > "$out" 2>&1 || true
  REHEARSAL_IMAGE=none dc --profile rehearsal stop rehearsal >/dev/null
  REHEARSAL_IMAGE=none dc --profile rehearsal rm -f rehearsal >/dev/null
  [ -z "$(dc --profile rehearsal ps -aq rehearsal 2>/dev/null)" ] || die "the rehearsal backend did not go away"
  log "$label stopped; its migration lines:"
  grep -E 'Successfully|up to date|bootstrap|migrationsApplied|"level":"ERROR"' "$out" \
    | sed -E 's/^rehearsal-1 *\| //' | cut -c1-260 | sed 's/^/    /' >&2 || true
  log "$label: $(grep -c 'Migrating schema' "$out" || true) Flyway 'Migrating schema' lines"
}

history_rows() { dc exec -T db psql -U postgres -d rehearsal -qAt -c 'SELECT count(*) FROM flyway_schema_history'; }

rehearse_step() { # image label tag isu seen
  local image=$1 label=$2 tag=$3 isu=$4 seen=${5:-}
  log "--- $label starts on the scratch database"
  rehearse_start "$image" "$label"
  driver smoke -stand "$state" -url "http://127.0.0.1:$(var REPLAY_PORT_REHEARSAL)" -isu "$isu" -seen "$seen" \
    | sed 's/^/    /' >&2 || rehearse_failed=1
  rehearse_stop "$label" "$tag"
  log "flyway_schema_history rows: $(history_rows)"
}

rehearse() {
  require_stand
  local kotlin="$project-kotlin:latest" go="$project-go:latest"
  rehearse_failed=0
  for order in go-first kotlin-first; do
    log "=== rehearsal $order on an empty scratch database"
    psql_admin -c 'DROP DATABASE IF EXISTS rehearsal' -c 'CREATE DATABASE rehearsal OWNER iw_app TEMPLATE template0'
    if [ $order = go-first ]; then
      rehearse_step "$go" "Go" "$order-1-go" 399001
      rehearse_step "$kotlin" "Kotlin" "$order-2-kotlin" 399002 399001
      rehearse_step "$go" "Go again" "$order-3-go" 399003 399001,399002
    else
      rehearse_step "$kotlin" "Kotlin" "$order-1-kotlin" 399011
      rehearse_step "$go" "Go" "$order-2-go" 399012 399011
      rehearse_step "$kotlin" "Kotlin again" "$order-3-kotlin" 399013 399011,399012
    fi
  done
  psql_admin -c 'DROP DATABASE IF EXISTS rehearsal'
  [ "$rehearse_failed" = 0 ] || die "a smoke check failed (see FAIL above)"
  log "rehearsal done; full logs in $state/rehearsal-*.log"
}

case $cmd in
  up) up ;;
  down) down ;;
  reset) reset ;;
  run)
    require_stand
    [ "$no_reset" = true ] || reset
    driver run -stand "$state" ${rest[@]+"${rest[@]}"} ;;
  bench) require_stand; driver bench -stand "$state" ${rest[@]+"${rest[@]}"} ;;
  rehearse) rehearse ;;
  rebuild-fake) require_stand; dc build fake && dc up -d --force-recreate fake fwd ;;
  rebuild-go)
    require_stand
    # Without the key files the bind mounts would create directories in their place.
    (cd "$root" && go run ./cmd/replay keys -dir "$state")
    dc --profile backends build go && dc --profile backends up -d --force-recreate go
    wait_http "http://127.0.0.1:$(var REPLAY_PORT_GO)/api/health" 120 || { dc logs --tail 50 go; die "Go is not up"; }
    ;;
  status) require_stand; dc --profile backends --profile rehearsal ps ;;
  env) require_stand; cat "$envfile" | grep -v IDENTITY_KEY ;;
  logs) require_stand; dc --profile backends logs --no-color ${rest[@]+"${rest[@]}"} ;;
  psql) require_stand; dc exec db psql -U postgres -d "${rest[0]:-go}" ;;
  *) die "unknown command $cmd" ;;
esac
