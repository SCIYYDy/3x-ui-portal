#!/bin/sh
set -eu

PORTAL_BIN="${PORTAL_BIN:-/app/3x-ui-portal}"
PROC_STATUS_FILE="${PROC_STATUS_FILE:-/proc/self/status}"
PORTAL_UID="${PORTAL_UID:-10001}"
PORTAL_GID="${PORTAL_GID:-10001}"

if [ "$#" -eq 0 ]; then
  set -- "$PORTAL_BIN"
elif [ "${1#-}" != "$1" ]; then
  set -- "$PORTAL_BIN" "$@"
fi

# Non-root startup (default USER portal): exec directly without root or capability changes.
if [ "$(id -u)" != "0" ]; then
  exec "$@"
fi

cap_eff=""
if [ -r "$PROC_STATUS_FILE" ]; then
  cap_eff="$(awk '/^CapEff:/ { print $2; exit }' "$PROC_STATUS_FILE")"
fi

# Check only the lowest 16 bits (last 4 hex nibbles) to avoid 32/64-bit integer overflow in ash/awk:
#   bit 6  (0x0040) = CAP_SETGID
#   bit 7  (0x0080) = CAP_SETUID
#   bit 12 (0x1000) = CAP_NET_ADMIN
has_setuid=0
has_setgid=0
has_net_admin=0

padded="0000${cap_eff}"
tail4="${padded#"${padded%????}"}"
case "$tail4" in
  [0-9a-fA-F][0-9a-fA-F][0-9a-fA-F][0-9a-fA-F])
    n3="${tail4%???}"
    rest="${tail4#?}"
    rest2="${rest#?}"
    n1="${rest2%?}"
    case "$n1" in [4567cdefCDEF]) has_setgid=1 ;; esac
    case "$n1" in [89abcdefABCDEF]) has_setuid=1 ;; esac
    case "$n3" in [13579bdfBDF]) has_net_admin=1 ;; esac
    ;;
esac

if [ "$has_setuid" -eq 1 ] && [ "$has_setgid" -eq 1 ]; then
  if [ "$has_net_admin" -eq 1 ]; then
    exec setpriv \
      --reuid="$PORTAL_UID" \
      --regid="$PORTAL_GID" \
      --clear-groups \
      --inh-caps=+net_admin \
      --ambient-caps=+net_admin \
      -- "$@"
  fi
  exec setpriv \
    --reuid="$PORTAL_UID" \
    --regid="$PORTAL_GID" \
    --clear-groups \
    -- "$@"
fi

printf '3x-ui-portal entrypoint: warning: missing CAP_SETUID/CAP_SETGID (CapEff=%s); cannot drop privileges to uid=%s, continuing as root\n' \
  "${cap_eff:-unknown}" "$PORTAL_UID" >&2
exec "$@"
