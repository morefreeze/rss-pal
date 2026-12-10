#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR=$(cd "$(dirname "$0")/../.." && pwd)
DEPLOY_WRAPPER="$ROOT_DIR/deploy/tencent/rss-pal-deploy-from-actions"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

TEST_DIR=$(mktemp -d)
trap 'rm -rf "$TEST_DIR"' EXIT

mkdir -p "$TEST_DIR/bin" "$TEST_DIR/source/scripts"
printf '%s\n' \
  '#!/bin/bash' \
  'set -euo pipefail' \
  'printf "RAN\n" > "$PROBE_OUTPUT"' \
  >"$TEST_DIR/source/scripts/auto_deploy.sh"

git init -q --initial-branch=master "$TEST_DIR/source"
git -C "$TEST_DIR/source" add scripts/auto_deploy.sh
git -C "$TEST_DIR/source" -c user.name='RSS Pal Test' -c user.email='test@rss-pal.invalid' commit -qm init
git clone -q --bare "$TEST_DIR/source" "$TEST_DIR/remote.git"
git clone -q "$TEST_DIR/remote.git" "$TEST_DIR/repo"

printf '%s\n' \
  '#!/bin/bash' \
  'set -euo pipefail' \
  '[ -z "${SUDO_CALL_LOG:-}" ] || printf "%s\n" "$*" >> "$SUDO_CALL_LOG"' \
  '[ "$1" = "-H" ] && shift' \
  '[ "$1" = "-u" ] && shift 2' \
  'exec "$@"' \
  >"$TEST_DIR/bin/sudo"
chmod +x "$TEST_DIR/bin/sudo"

printf '%s\n' '#!/bin/bash' 'exit 0' >"$TEST_DIR/bin/flock"
chmod +x "$TEST_DIR/bin/flock"

printf '%s\n' \
  '#!/bin/bash' \
  'if [ "${1:-}" = "is-active" ] && [ "${2:-}" = "--quiet" ] && [ "${3:-}" = "mihomo.service" ]; then' \
  '  [ "${MIHOMO_ACTIVE:-0}" = "1" ]' \
  '  exit' \
  'fi' \
  'exit 1' \
  >"$TEST_DIR/bin/systemctl"
chmod +x "$TEST_DIR/bin/systemctl"

printf '%s\n' \
  '#!/bin/bash' \
  'if [ "${1:-}" = "link" ] && [ "${2:-}" = "show" ] && [ "${3:-}" = "dev" ] && [ "${4:-}" = "Mihomo" ]; then' \
  '  [ "${MIHOMO_TUN_LINK:-0}" = "1" ]' \
  '  exit' \
  'fi' \
  'exit 1' \
  >"$TEST_DIR/bin/ip"
chmod +x "$TEST_DIR/bin/ip"

sed \
  -e "s#^LOCK_FILE=.*#LOCK_FILE=$TEST_DIR/deploy.lock#" \
  -e "s#^REPO_DIR=.*#REPO_DIR=$TEST_DIR/repo#" \
  "$DEPLOY_WRAPPER" >"$TEST_DIR/wrapper"
chmod +x "$TEST_DIR/wrapper"

export PROBE_OUTPUT="$TEST_DIR/probe"

# 1. Inactive mihomo -> allowed
rm -f "$PROBE_OUTPUT"
MIHOMO_ACTIVE=0 PATH="$TEST_DIR/bin:$PATH" /bin/bash "$TEST_DIR/wrapper" >/dev/null
[ -f "$PROBE_OUTPUT" ] || fail "inactive mihomo must allow deployment"

# 2. Active mihomo + missing config -> fail closed
rm -f "$PROBE_OUTPUT" "$TEST_DIR/sudo-calls"
rc=0
MIHOMO_ACTIVE=1 MIHOMO_CONFIG="$TEST_DIR/missing.yaml" SUDO_CALL_LOG="$TEST_DIR/sudo-calls" \
  PATH="$TEST_DIR/bin:$PATH" /bin/bash "$TEST_DIR/wrapper" 2>"$TEST_DIR/err2" || rc=$?
[ "$rc" -ne 0 ] || fail "active mihomo with missing config must fail closed"
grep -Fq "Mihomo transparent proxy is active; refusing non-direct deployment" "$TEST_DIR/err2" || fail "missing transparent error message"
[ ! -s "$TEST_DIR/sudo-calls" ] || fail "fail-closed check must block before sudo"

# 3. Active mihomo + tun.enable: true -> blocked
printf 'mixed-port: 7890\ntun:\n  enable: true\n' >"$TEST_DIR/tun.yaml"
rm -f "$PROBE_OUTPUT" "$TEST_DIR/sudo-calls"
rc=0
MIHOMO_ACTIVE=1 MIHOMO_CONFIG="$TEST_DIR/tun.yaml" SUDO_CALL_LOG="$TEST_DIR/sudo-calls" \
  PATH="$TEST_DIR/bin:$PATH" /bin/bash "$TEST_DIR/wrapper" 2>"$TEST_DIR/err3" || rc=$?
[ "$rc" -ne 0 ] || fail "tun.enable: true must block deployment"
[ ! -s "$TEST_DIR/sudo-calls" ] || fail "tun.enable: true must block before sudo"

# 4. Active mihomo + tun.enable: false + TUN interface present -> blocked
printf 'mixed-port: 7890\ntun:\n  enable: false\n' >"$TEST_DIR/port.yaml"
rm -f "$PROBE_OUTPUT" "$TEST_DIR/sudo-calls"
rc=0
MIHOMO_ACTIVE=1 MIHOMO_TUN_LINK=1 MIHOMO_CONFIG="$TEST_DIR/port.yaml" SUDO_CALL_LOG="$TEST_DIR/sudo-calls" \
  PATH="$TEST_DIR/bin:$PATH" /bin/bash "$TEST_DIR/wrapper" 2>"$TEST_DIR/err4" || rc=$?
[ "$rc" -ne 0 ] || fail "live Mihomo TUN link must block deployment"
[ ! -s "$TEST_DIR/sudo-calls" ] || fail "live Mihomo TUN link must block before sudo"

# 5. Active mihomo + tun.enable: false + redir-port > 0 -> blocked
printf 'mixed-port: 7890\nredir-port: 7892\ntun:\n  enable: false\n' >"$TEST_DIR/redir.yaml"
rm -f "$PROBE_OUTPUT" "$TEST_DIR/sudo-calls"
rc=0
MIHOMO_ACTIVE=1 MIHOMO_TUN_LINK=0 MIHOMO_CONFIG="$TEST_DIR/redir.yaml" SUDO_CALL_LOG="$TEST_DIR/sudo-calls" \
  PATH="$TEST_DIR/bin:$PATH" /bin/bash "$TEST_DIR/wrapper" 2>"$TEST_DIR/err5" || rc=$?
[ "$rc" -ne 0 ] || fail "non-zero redir-port must block deployment"
[ ! -s "$TEST_DIR/sudo-calls" ] || fail "non-zero redir-port must block before sudo"

# 6. Active mihomo + tun.enable: false + no TUN link -> allowed
rm -f "$PROBE_OUTPUT"
MIHOMO_ACTIVE=1 MIHOMO_TUN_LINK=0 MIHOMO_CONFIG="$TEST_DIR/port.yaml" \
  PATH="$TEST_DIR/bin:$PATH" /bin/bash "$TEST_DIR/wrapper" >/dev/null
[ -f "$PROBE_OUTPUT" ] || fail "non-transparent port-proxy mihomo must allow deployment"

echo "PASS: deploy wrapper Mihomo transparent-vs-port-proxy guard verified (6/6 cases)"
