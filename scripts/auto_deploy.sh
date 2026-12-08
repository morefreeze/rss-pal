#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
PROJECT_DIR="$(pwd)"
LOG_FILE="$PROJECT_DIR/scripts/deploy.log"
AUTO_DEPLOY_REEXEC="${AUTO_DEPLOY_REEXEC:-0}"
AUTO_DEPLOY_PREV_COMMIT="${AUTO_DEPLOY_PREV_COMMIT:-}"
AUTO_DEPLOY_CHANGED_FILES="${AUTO_DEPLOY_CHANGED_FILES:-}"

log() { echo "[$(date '+%Y-%m-%d %H:%M:%S')] $*" | tee -a "$LOG_FILE"; }

add_deploy_service() {
  local candidate="$1" existing
  for existing in "${DEPLOY_SERVICES[@]:-}"; do
    [ "$existing" = "$candidate" ] && return
  done
  DEPLOY_SERVICES+=("$candidate")
}

normalize_status_migrate_command() {
  # Only the existing migration service's one-line psql command may differ.
  # Any other Compose change retains the conservative full-service rollout.
  awk '
    /^  [^ ]/ { in_migrate = ($0 == "  status-migrate:") }
    in_migrate && /^    command: \["sh", "-ec", "psql -v ON_ERROR_STOP=1 -f \/migrations\// {
      commands++
      print "    command: <ordered migrations>"
      next
    }
    { print }
    END { if (commands != 1) exit 1 }
  '
}

only_status_migrate_command_changed() {
  local file="$1" before="$2" after="$3"
  local previous current previous_normalized current_normalized
  [ "$file" = docker-compose.yml ] && [ -n "$before" ] && [ -n "$after" ] || return 1
  previous=$(git show "$before:$file" 2>/dev/null) || return 1
  current=$(git show "$after:$file" 2>/dev/null) || return 1
  previous_normalized=$(printf '%s\n' "$previous" | normalize_status_migrate_command) || return 1
  current_normalized=$(printf '%s\n' "$current" | normalize_status_migrate_command) || return 1
  [ "$previous_normalized" = "$current_normalized" ]
}

select_deploy_services() {
  local changed_files="$1" before="${2:-}" after="${3:-}" file
  DEPLOY_ALL=false
  DEPLOY_BACKEND=false
  DEPLOY_SERVICES=()

  while IFS= read -r file; do
    [ -z "$file" ] && continue
    case "$file" in
      docker-compose*.yml)
        DEPLOY_BACKEND=true
        if only_status_migrate_command_changed "$file" "$before" "$after"; then
          add_deploy_service api
          add_deploy_service worker
        else
          DEPLOY_ALL=true
        fi
        ;;
      backend/*)
        DEPLOY_BACKEND=true
        add_deploy_service api
        add_deploy_service worker
        ;;
      frontend/*|extension/*|certs/*|nginx.prod.conf|rss-pal.nginx)
        add_deploy_service frontend
        ;;
      scripts/ensure_image_proxy_nginx.py)
        add_deploy_service frontend
        ;;
      status-monitor/*)
        add_deploy_service status-monitor
        ;;
    esac
  done <<EOF_CHANGED_FILES
$changed_files
EOF_CHANGED_FILES

  if [ "$DEPLOY_ALL" = "true" ]; then
    DEPLOY_SERVICES=()
  fi
}

prepare_frontend_nginx() {
  FRONTEND_FORCE_RECREATE=false
  FRONTEND_NGINX_VERIFY=false
  FRONTEND_NGINX_BACKUP=""
  # Production may bind this private single-host template over the image's
  # config. Keep its custom routes and upstreams; never copy nginx.conf over it.
  if [ ! -e "$PROJECT_DIR/nginx.prod.conf" ] && [ ! -L "$PROJECT_DIR/nginx.prod.conf" ]; then
    return 0
  fi
  FRONTEND_NGINX_BACKUP=$(python3 "$PROJECT_DIR/scripts/ensure_image_proxy_nginx.py" "$PROJECT_DIR/nginx.prod.conf") || return
  FRONTEND_NGINX_VERIFY=true
  if [ -n "$FRONTEND_NGINX_BACKUP" ]; then
    FRONTEND_FORCE_RECREATE=true
    add_deploy_service frontend
    log "Prepared mounted frontend routes; backup: $FRONTEND_NGINX_BACKUP"
  fi
}

verify_frontend_nginx() {
  $COMPOSE "${COMPOSE_FILES[@]}" exec -T frontend nginx -t || return
  # Inspect the configuration nginx actually parses, not the built image or
  # merely the host pathname (an existing bind can retain the replaced inode).
  $COMPOSE "${COMPOSE_FILES[@]}" exec -T frontend nginx -T |
    python3 "$PROJECT_DIR/scripts/ensure_image_proxy_nginx.py" --check-stdin
}

configure_outbound_proxy() {
  if [ "${RSS_PAL_DEPLOY_DIRECT:-0}" = "1" ]; then
    unset http_proxy https_proxy all_proxy HTTP_PROXY HTTPS_PROXY ALL_PROXY
    export no_proxy='*'
    export NO_PROXY='*'
    log "Using direct network for deployment (RSS_PAL_DEPLOY_DIRECT=1)"
    return
  fi

  if [ -n "${https_proxy:-${HTTPS_PROXY:-}}" ]; then
    log "Using existing outbound proxy settings"
    return
  fi

  local proxy="${DEPLOY_PROXY:-http://172.18.0.1:3128}"
  if curl -fsS --max-time 5 -x "$proxy" https://api.github.com/rate_limit >/dev/null 2>&1; then
    export http_proxy="$proxy"
    export https_proxy="$proxy"
    export HTTP_PROXY="$proxy"
    export HTTPS_PROXY="$proxy"
    export no_proxy="${no_proxy:-localhost,127.0.0.1,::1,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16}"
    export NO_PROXY="${NO_PROXY:-$no_proxy}"
    log "Using outbound proxy: $proxy"
  else
    log "No outbound proxy configured; continuing with direct network"
  fi
}

wait_for_outbound_proxy() {
  local proxy="${DEPLOY_PROXY:-http://172.18.0.1:3128}"
  local attempt

  # The SSH tunnel can need several seconds after systemd reports it active
  # before the remote proxy accepts traffic. Keep the wait bounded, but long
  # enough to cover that startup window on the Tencent host.
  for attempt in {1..15}; do
    if curl -fsS --connect-timeout 2 --max-time 5 -x "$proxy" https://api.github.com/rate_limit >/dev/null 2>&1; then
      log "Outbound proxy is ready: $proxy"
      return 0
    fi
    if [ "$attempt" -lt 15 ]; then
      sleep 1
    fi
  done

  log "ERROR: Outbound proxy did not become ready: $proxy"
  return 1
}

refresh_outbound_proxy() {
  if [ "${RSS_PAL_DEPLOY_DIRECT:-0}" = "1" ]; then
    log "Direct deployment mode; skipping rss-pal-oci-egress.service refresh"
    return
  fi

  # The systemd service can hold a stale forward (listener alive, TCP channel
  # dead) after network flaps, so refresh it before an ordinary proxied deploy.
  if systemctl cat rss-pal-oci-egress.service >/dev/null 2>&1; then
    if sudo -n systemctl restart rss-pal-oci-egress.service 2>/dev/null; then
      log "Restarted rss-pal-oci-egress.service (fresh egress tunnel)"
      if ! wait_for_outbound_proxy; then
        return 1
      fi
    else
      log "WARN: could not restart rss-pal-oci-egress.service (passwordless sudo unavailable?)"
    fi
  fi
}

configure_outbound_proxy

legacy_compose_supported() {
  local version="$1"
  if [[ ! "$version" =~ ([0-9]+)\.([0-9]+)\.([0-9]+) ]]; then
    return 1
  fi
  local major="${BASH_REMATCH[1]}"
  local minor="${BASH_REMATCH[2]}"
  local patch="${BASH_REMATCH[3]}"
  (( major > 1 || (major == 1 && (minor > 29 || (minor == 29 && patch >= 2))) ))
}

# Prefer the v2 plugin. Legacy Compose must be at least 1.29.2 because older
# releases do not support depends_on: condition: service_completed_successfully.
if docker compose version >/dev/null 2>&1; then
  COMPOSE="docker compose"
elif command -v docker-compose >/dev/null 2>&1; then
  LEGACY_COMPOSE_VERSION=$(docker-compose version --short 2>/dev/null || docker-compose version 2>/dev/null || true)
  if ! legacy_compose_supported "$LEGACY_COMPOSE_VERSION"; then
    log "ERROR: docker-compose must be version 1.29.2 or newer for status-migrate (found: ${LEGACY_COMPOSE_VERSION:-unknown})"
    exit 1
  fi
  COMPOSE="docker-compose"
else
  log "ERROR: neither 'docker-compose' nor 'docker compose' is available"
  exit 1
fi

log "=== Auto deploy started (compose=$COMPOSE) ==="

if ! refresh_outbound_proxy; then
  exit 1
fi

configure_compose_files() {
  # With no -f flags, Compose only auto-loads docker-compose.yml plus the
  # default override. Always include the newest OCI egress override explicitly.
  # Re-run this after git changes the checkout and after rollback so the file
  # set always describes the revision that will actually be deployed.
  COMPOSE_FILES=(-f docker-compose.yml)
  if [ -f docker-compose.override.yml ]; then
    COMPOSE_FILES+=(-f docker-compose.override.yml)
  fi
  EGRESS_FILE=$(ls docker-compose.override.oci-egress*.yml 2>/dev/null | sort -V | tail -1 || true)
  if [ -n "$EGRESS_FILE" ]; then
    COMPOSE_FILES+=(-f "$EGRESS_FILE")
    log "Including egress override: $EGRESS_FILE"
  fi
}

check_runtime_services() {
  local services service container_ids container_id runtime_state runtime_status failed=0
  if ! services=$($COMPOSE "${COMPOSE_FILES[@]}" config --services 2>/dev/null); then
    log "ERROR: could not enumerate configured Compose services"
    return 1
  fi
  if [ -z "$services" ]; then
    log "ERROR: Compose returned no configured services"
    return 1
  fi

  while IFS= read -r service; do
    [ -z "$service" ] && continue
    if [ "$service" = "status-migrate" ]; then
      continue
    fi
    if ! container_ids=$($COMPOSE "${COMPOSE_FILES[@]}" ps -a -q "$service" 2>/dev/null); then
      log "ERROR: could not query runtime service $service"
      return 1
    fi
    container_id="${container_ids%%$'\n'*}"
    if [ -z "$container_id" ]; then
      log "ERROR: runtime service $service has no container"
      failed=$((failed + 1))
      continue
    fi
    if ! runtime_state=$(docker inspect -f '{{.State.Status}} {{.State.ExitCode}}' "$container_id" 2>/dev/null); then
      log "ERROR: could not inspect runtime service $service"
      return 1
    fi
    runtime_status="${runtime_state%% *}"
    if [ "$runtime_status" != "running" ]; then
      log "ERROR: runtime service $service is $runtime_state"
      failed=$((failed + 1))
    fi
  done <<< "$services"

  if [ "$failed" -gt 0 ]; then
    log "ERROR: $failed runtime service(s) are missing or not running"
    return 1
  fi
}

deploy_runtime_services() {
  local service
  local independent_services=()
  local deploy_frontend=false
  local frontend_up=(up -d --no-deps)
  if [ "${FRONTEND_FORCE_RECREATE:-false}" = "true" ]; then
    frontend_up+=(--force-recreate)
  fi

  if [ "$DEPLOY_ALL" = "true" ]; then
    $COMPOSE "${COMPOSE_FILES[@]}" build || return
    $COMPOSE "${COMPOSE_FILES[@]}" "${frontend_up[@]}" frontend || return
    if [ "${FRONTEND_NGINX_VERIFY:-false}" = "true" ]; then
      verify_frontend_nginx || return
    fi
    $COMPOSE "${COMPOSE_FILES[@]}" up -d || return
    return
  fi

  $COMPOSE "${COMPOSE_FILES[@]}" build "${DEPLOY_SERVICES[@]}" || return

  for service in "${DEPLOY_SERVICES[@]}"; do
    if [ "$service" = "frontend" ]; then
      deploy_frontend=true
      break
    fi
  done
  if [ "$deploy_frontend" = "true" ]; then
    # Replace the frontend before dependency-aware backend startup so the old
    # frontend never observes an already-upgraded API contract.
    $COMPOSE "${COMPOSE_FILES[@]}" "${frontend_up[@]}" frontend || return
    if [ "${FRONTEND_NGINX_VERIFY:-false}" = "true" ]; then
      verify_frontend_nginx || return
    fi
  fi
  if [ "$deploy_frontend" != "true" ] && [ "${FRONTEND_NGINX_VERIFY:-false}" = "true" ]; then
    verify_frontend_nginx || return
  fi

  if [ "$DEPLOY_BACKEND" = "true" ]; then
    # api/worker intentionally bring up their dependencies so the one-shot
    # status migration completes before either backend process starts.
    $COMPOSE "${COMPOSE_FILES[@]}" up -d api worker || return
  fi

  for service in "${DEPLOY_SERVICES[@]}"; do
    case "$service" in
      api|worker|frontend) ;;
      *) independent_services+=("$service") ;;
    esac
  done
  if [ "${#independent_services[@]}" -gt 0 ]; then
    # Independent services must not recreate unchanged dependency chains.
    $COMPOSE "${COMPOSE_FILES[@]}" up -d --no-deps "${independent_services[@]}" || return
  fi
}

rollback_deployment() {
  log "Rolling back to $PREV_COMMIT..."
  if [ -n "${FRONTEND_NGINX_BACKUP:-}" ]; then
    # Restore before checking out the old revision, which may predate the
    # helper. Recreate again because restoration also replaces the inode.
    python3 "$PROJECT_DIR/scripts/ensure_image_proxy_nginx.py" --restore "$FRONTEND_NGINX_BACKUP" "$PROJECT_DIR/nginx.prod.conf" || return
    FRONTEND_FORCE_RECREATE=true
    FRONTEND_NGINX_VERIFY=false
  fi
  git checkout "$PREV_COMMIT"
  configure_compose_files
  if deploy_runtime_services 2>&1 | tee -a "$LOG_FILE"; then
    sleep 10
    log "Rollback complete. Staying on $(git rev-parse --short HEAD)"
  else
    log "Rollback rebuild failed. Staying on $(git rev-parse --short HEAD)"
  fi
}

# 1. Save current commit and pull latest main. A continuation keeps the
# original rollback target and changed-file set after re-execing a new script.
CONTINUATION="false"
if [ "$AUTO_DEPLOY_REEXEC" = "1" ]; then
  if [ -z "$AUTO_DEPLOY_PREV_COMMIT" ]; then
    log "ERROR: auto-deploy continuation is missing its rollback commit"
    exit 1
  fi
  PREV_COMMIT="$AUTO_DEPLOY_PREV_COMMIT"
  CHANGED_FILES="$AUTO_DEPLOY_CHANGED_FILES"
  CONTINUATION="true"
  log "Continuing deployment after auto_deploy.sh re-exec (rollback=$PREV_COMMIT)"
else
  PREV_COMMIT=$(git rev-parse HEAD)
  log "Current commit: $PREV_COMMIT"

  TARGET_COMMIT="${AUTO_DEPLOY_TARGET_COMMIT:-}"
  if [ -n "$TARGET_COMMIT" ]; then
    [[ "$TARGET_COMMIT" =~ ^[0-9a-f]{40}$ ]] || { log "ERROR: invalid deployment commit"; exit 1; }
    git cat-file -e "$TARGET_COMMIT^{commit}"
    log "Using verified Actions bundle commit: $TARGET_COMMIT (no network fetch)"
  else
    git fetch origin master
    TARGET_COMMIT=$(git rev-parse origin/master)
  fi
  git merge-base --is-ancestor HEAD "$TARGET_COMMIT" || { log "ERROR: deployment would rewind or diverge from HEAD"; exit 1; }
  BEHIND=$(git rev-list "HEAD..$TARGET_COMMIT" --count)
  CHANGED_FILES=$(git diff --name-only "HEAD..$TARGET_COMMIT")

  if [ "$BEHIND" = "0" ]; then
    log "Already up to date, nothing to do."
    exit 0
  fi

  log "Behind by $BEHIND commits, pulling..."
  git merge --ff-only "$TARGET_COMMIT"

  if printf '%s\n' "$CHANGED_FILES" | grep -Fxq 'scripts/auto_deploy.sh' && [ "$AUTO_DEPLOY_REEXEC" != "1" ]; then
    log "auto_deploy.sh changed; starting the merged script once"
    if env AUTO_DEPLOY_REEXEC=1 AUTO_DEPLOY_PREV_COMMIT="$PREV_COMMIT" AUTO_DEPLOY_CHANGED_FILES="$CHANGED_FILES" /bin/bash "$PROJECT_DIR/scripts/auto_deploy.sh"; then
      exit 0
    else
      REEXEC_STATUS=$?
      log "merged auto_deploy.sh failed with exit code $REEXEC_STATUS"
      if [ "$(git rev-parse HEAD)" != "$PREV_COMMIT" ]; then
        rollback_deployment
      fi
      exit "$REEXEC_STATUS"
    fi
  fi
fi

configure_compose_files
select_deploy_services "$CHANGED_FILES" "$PREV_COMMIT" "$(git rev-parse HEAD)"
if [ "$DEPLOY_ALL" = "true" ] || [ "${#DEPLOY_SERVICES[@]}" -gt 0 ]; then
  if ! prepare_frontend_nginx; then
    log "ERROR: mounted frontend nginx preparation failed before container changes"
    git checkout "$PREV_COMMIT"
    exit 1
  fi
fi
RUNTIME_CHANGED=false
if [ "$DEPLOY_ALL" = "true" ] || [ "${#DEPLOY_SERVICES[@]}" -gt 0 ]; then
  RUNTIME_CHANGED=true
fi

if [ "$RUNTIME_CHANGED" != "true" ]; then
  log "No runtime changes detected; repository sync complete."
  exit 0
fi

# 3. Rebuild and restart
if [ "$DEPLOY_ALL" = "true" ]; then
  log "Building and restarting all containers..."
else
  log "Building and restarting selected services: ${DEPLOY_SERVICES[*]}"
fi
if deploy_runtime_services 2>&1 | tee -a "$LOG_FILE"; then
  # 4. Health check: wait and verify containers are healthy
  log "Build succeeded, running health check..."
  sleep 15

  if [ "$DEPLOY_BACKEND" != "true" ]; then
    log "No backend changes; status-migrate check is not required"
  elif ! STATUS_MIGRATE_IDS=$($COMPOSE "${COMPOSE_FILES[@]}" ps -a -q status-migrate 2>/dev/null); then
    log "⚠️  could not query status-migrate after compose up, rolling back..."
    ROLLBACK=true
  else
    STATUS_MIGRATE_ID="${STATUS_MIGRATE_IDS%%$'\n'*}"
    if [ -z "$STATUS_MIGRATE_ID" ]; then
      log "⚠️  status-migrate container is missing after compose up, rolling back..."
      ROLLBACK=true
    elif ! STATUS_MIGRATE_EXIT_CODE=$(docker inspect -f '{{.State.ExitCode}}' "$STATUS_MIGRATE_ID" 2>/dev/null); then
      log "⚠️  could not inspect status-migrate after compose up, rolling back..."
      ROLLBACK=true
    elif [ "$STATUS_MIGRATE_EXIT_CODE" != "0" ]; then
      log "⚠️  status-migrate exited with code $STATUS_MIGRATE_EXIT_CODE, rolling back..."
      ROLLBACK=true
    elif $COMPOSE "${COMPOSE_FILES[@]}" rm -f status-migrate 2>&1 | tee -a "$LOG_FILE"; then
      log "status-migrate completed successfully and was removed"
    else
      log "⚠️  could not remove successful status-migrate container, rolling back..."
      ROLLBACK=true
    fi
  fi

  if [ "${ROLLBACK:-false}" != "true" ]; then
    if ! check_runtime_services; then
      log "⚠️  runtime service check failed after build, rolling back..."
      ROLLBACK=true
    else
      # Try hitting the API to confirm it's alive
      API_PORT=$(grep -oP 'SERVER_PORT=\K\d+' "$PROJECT_DIR/.env" 2>/dev/null || echo "8080")
      HEALTH=$(curl -sf -o /dev/null -w "%{http_code}" "http://localhost:$API_PORT/api/health" 2>/dev/null || echo "000")
      if [ "$HEALTH" = "200" ] || [ "$HEALTH" = "401" ]; then
        # Reclaim stale Docker images & build cache (older than 7 days) so repeated
        # deploys do not fill the root disk. Never prunes volumes.
        docker image prune -af --filter "until=168h" >/dev/null 2>&1 || true
        docker builder prune -af --filter "until=168h" >/dev/null 2>&1 || true
        log "✅ Deploy successful! New commit: $(git rev-parse --short HEAD)"
        exit 0
      else
        log "⚠️  Health check failed (HTTP $HEALTH), rolling back..."
        ROLLBACK=true
      fi
    fi
  fi
else
  log "⚠️  compose build failed, rolling back..."
  ROLLBACK=true
fi

# 5. Rollback if needed
if [ "${ROLLBACK:-false}" = "true" ]; then
  rollback_deployment
  exit 1
fi
