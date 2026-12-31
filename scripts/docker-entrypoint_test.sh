#!/bin/sh
set -eu

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
ENTRYPOINT="$SCRIPT_DIR/docker-entrypoint.sh"

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

MOCK_BIN="$TMP_DIR/bin"
mkdir -p "$MOCK_BIN"

LOG_FILE="$TMP_DIR/exec.log"
STDERR_FILE="$TMP_DIR/stderr.log"
STATUS_FILE="$TMP_DIR/proc_status"

cat > "$MOCK_BIN/id" <<'EOF'
#!/bin/sh
if [ "${1:-}" = "-u" ]; then
  printf '%s\n' "${MOCK_UID:-10001}"
  exit 0
fi
exit 1
EOF

cat > "$MOCK_BIN/setpriv" <<'EOF'
#!/bin/sh
printf 'SETPRIV:' >> "$MOCK_LOG"
for arg in "$@"; do
  printf ' [%s]' "$arg" >> "$MOCK_LOG"
done
printf '\n' >> "$MOCK_LOG"
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--" ]; then
    shift
    break
  fi
  shift
done
exec "$@"
EOF

cat > "$MOCK_BIN/mock-portal" <<'EOF'
#!/bin/sh
printf 'PORTAL: [%s]' "$0" >> "$MOCK_LOG"
for arg in "$@"; do
  printf ' [%s]' "$arg" >> "$MOCK_LOG"
done
printf '\n' >> "$MOCK_LOG"
EOF

chmod +x "$MOCK_BIN/id" "$MOCK_BIN/setpriv" "$MOCK_BIN/mock-portal"

PASS_COUNT=0

run_case() {
  case_name="$1"
  mock_uid="$2"
  cap_eff="$3"
  expected_setpriv="$4"
  expected_portal="$5"
  expect_stderr="$6"
  shift 6

  : > "$LOG_FILE"
  : > "$STDERR_FILE"

  if [ "$cap_eff" = "__MISSING__" ]; then
    rm -f "$STATUS_FILE"
  else
    cat > "$STATUS_FILE" <<EOF
Name:	sh
Uid:	0	0	0	0
CapInh:	0000000000000000
CapPrm:	${cap_eff}
CapEff:	${cap_eff}
CapBnd:	${cap_eff}
CapAmb:	0000000000000000
EOF
  fi

  PATH="$MOCK_BIN:$PATH" \
  MOCK_UID="$mock_uid" \
  MOCK_LOG="$LOG_FILE" \
  PORTAL_BIN="$MOCK_BIN/mock-portal" \
  PROC_STATUS_FILE="$STATUS_FILE" \
    "$ENTRYPOINT" "$@" 2>"$STDERR_FILE"

  actual_log="$(cat "$LOG_FILE")"
  actual_stderr="$(cat "$STDERR_FILE")"

  case "$expected_setpriv" in
    NONE)
      if grep -q '^SETPRIV:' "$LOG_FILE"; then
        printf 'FAIL [%s]: expected no setpriv call, got:\n%s\n' "$case_name" "$actual_log" >&2
        exit 1
      fi
      ;;
    *)
      if ! grep -Fqx "$expected_setpriv" "$LOG_FILE"; then
        printf 'FAIL [%s]: expected setpriv line:\n  %s\ngot:\n%s\n' "$case_name" "$expected_setpriv" "$actual_log" >&2
        exit 1
      fi
      ;;
  esac

  if ! grep -Fqx "$expected_portal" "$LOG_FILE"; then
    printf 'FAIL [%s]: expected portal line:\n  %s\ngot:\n%s\n' "$case_name" "$expected_portal" "$actual_log" >&2
    exit 1
  fi

  if [ "$expect_stderr" = "YES" ]; then
    if [ -z "$actual_stderr" ]; then
      printf 'FAIL [%s]: expected stderr warning, got empty stderr\n' "$case_name" >&2
      exit 1
    fi
  else
    if [ -n "$actual_stderr" ]; then
      printf 'FAIL [%s]: expected empty stderr, got: %s\n' "$case_name" "$actual_stderr" >&2
      exit 1
    fi
  fi

  PASS_COUNT=$((PASS_COUNT + 1))
}

SETPRIV_NET_ADMIN="SETPRIV: [--reuid=10001] [--regid=10001] [--clear-groups] [--inh-caps=+net_admin] [--ambient-caps=+net_admin] [--] [$MOCK_BIN/mock-portal]"
SETPRIV_NET_ADMIN_ARGS="SETPRIV: [--reuid=10001] [--regid=10001] [--clear-groups] [--inh-caps=+net_admin] [--ambient-caps=+net_admin] [--] [$MOCK_BIN/mock-portal] [--flag] [val]"
SETPRIV_DROP_ONLY="SETPRIV: [--reuid=10001] [--regid=10001] [--clear-groups] [--] [$MOCK_BIN/mock-portal]"
PORTAL_ONLY="PORTAL: [$MOCK_BIN/mock-portal]"
PORTAL_ARGS="PORTAL: [$MOCK_BIN/mock-portal] [--flag] [val]"

# 1. Non-root startup (default USER portal): direct exec, no setpriv, args preserved
run_case "nonroot-default" 10001 "0000000000000000" "NONE" "$PORTAL_ONLY" "NO" "$MOCK_BIN/mock-portal"
run_case "nonroot-with-args" 10001 "00000000000010c0" "NONE" "$PORTAL_ARGS" "NO" "$MOCK_BIN/mock-portal" --flag val

# 2. Root + NET_ADMIN + SETUID + SETGID (including 64-bit / high-bit masks)
run_case "root-min-caps-10c0" 0 "00000000000010c0" "$SETPRIV_NET_ADMIN" "$PORTAL_ONLY" "NO" "$MOCK_BIN/mock-portal"
run_case "root-default-docker-caps-a80435fb" 0 "00000000a80435fb" "$SETPRIV_NET_ADMIN" "$PORTAL_ONLY" "NO" "$MOCK_BIN/mock-portal"
run_case "root-41bit-mask-000001ffffffffff" 0 "000001ffffffffff" "$SETPRIV_NET_ADMIN" "$PORTAL_ONLY" "NO" "$MOCK_BIN/mock-portal"
run_case "root-64bit-all-uppercase" 0 "FFFFFFFFFFFFFFFF" "$SETPRIV_NET_ADMIN" "$PORTAL_ONLY" "NO" "$MOCK_BIN/mock-portal"
run_case "root-short-uppercase-10C0" 0 "10C0" "$SETPRIV_NET_ADMIN" "$PORTAL_ONLY" "NO" "$MOCK_BIN/mock-portal"
run_case "root-zero-args-uses-PORTAL_BIN" 0 "00000000000010c0" "$SETPRIV_NET_ADMIN" "$PORTAL_ONLY" "NO"
run_case "root-flag-first-prepends-PORTAL_BIN" 0 "00000000000010c0" "$SETPRIV_NET_ADMIN_ARGS" "$PORTAL_ARGS" "NO" --flag val

# 3. Root + SETUID + SETGID without NET_ADMIN (drops to uid=10001 with zero caps)
run_case "root-setuid-setgid-no-netadmin-00c0" 0 "00000000000000c0" "$SETPRIV_DROP_ONLY" "$PORTAL_ONLY" "NO" "$MOCK_BIN/mock-portal"
run_case "root-high-bits-no-netadmin-000001ff000000c0" 0 "000001ff000000c0" "$SETPRIV_DROP_ONLY" "$PORTAL_ONLY" "NO" "$MOCK_BIN/mock-portal"
run_case "root-bit13-no-bit12-20c0" 0 "00000000000020c0" "$SETPRIV_DROP_ONLY" "$PORTAL_ONLY" "NO" "$MOCK_BIN/mock-portal"

# 4. Root missing SETUID or SETGID (graceful fallback, stderr warning, no crash)
run_case "root-zero-caps-0000" 0 "0000000000000000" "NONE" "$PORTAL_ONLY" "YES" "$MOCK_BIN/mock-portal"
run_case "root-dac-override-only-1002" 0 "0000000000001002" "NONE" "$PORTAL_ONLY" "YES" "$MOCK_BIN/mock-portal"
run_case "root-missing-setgid-1080" 0 "0000000000001080" "NONE" "$PORTAL_ONLY" "YES" "$MOCK_BIN/mock-portal"
run_case "root-missing-setuid-1040" 0 "0000000000001040" "NONE" "$PORTAL_ONLY" "YES" "$MOCK_BIN/mock-portal"
run_case "root-missing-proc-status" 0 "__MISSING__" "NONE" "$PORTAL_ONLY" "YES" "$MOCK_BIN/mock-portal"

printf 'PASS: %d docker-entrypoint.sh test cases succeeded\n' "$PASS_COUNT"
