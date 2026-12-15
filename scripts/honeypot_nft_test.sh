#!/usr/bin/env bash
# ==============================================================================
# Offline Automated Test Suite for scripts/honeypot-nft.sh
# Runs without root on macOS and Linux CI using mocked host commands.
# ==============================================================================
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SCRIPT="${REPO_ROOT}/scripts/honeypot-nft.sh"

PASS_COUNT=0
FAIL_COUNT=0

assert_eq() {
  local expected="$1" actual="$2" msg="$3"
  if [[ "$expected" == "$actual" ]]; then
    PASS_COUNT=$((PASS_COUNT + 1))
  else
    printf 'FAIL: %s\n  expected: %s\n  actual  : %s\n' "$msg" "$expected" "$actual" >&2
    FAIL_COUNT=$((FAIL_COUNT + 1))
  fi
}

assert_contains() {
  local haystack="$1" needle="$2" msg="$3"
  if printf '%s' "$haystack" | grep -Fq -- "$needle"; then
    PASS_COUNT=$((PASS_COUNT + 1))
  else
    printf 'FAIL: %s\n  expected to contain: %s\n' "$msg" "$needle" >&2
    FAIL_COUNT=$((FAIL_COUNT + 1))
  fi
}

assert_not_contains() {
  local haystack="$1" needle="$2" msg="$3"
  if printf '%s' "$haystack" | grep -Fq -- "$needle"; then
    printf 'FAIL: %s\n  expected NOT to contain: %s\n' "$msg" "$needle" >&2
    FAIL_COUNT=$((FAIL_COUNT + 1))
  else
    PASS_COUNT=$((PASS_COUNT + 1))
  fi
}

assert_file_exists() {
  local path="$1" msg="$2"
  if [[ -f "$path" ]]; then
    PASS_COUNT=$((PASS_COUNT + 1))
  else
    printf 'FAIL: %s (missing file: %s)\n' "$msg" "$path" >&2
    FAIL_COUNT=$((FAIL_COUNT + 1))
  fi
}

assert_file_absent() {
  local path="$1" msg="$2"
  if [[ ! -e "$path" ]]; then
    PASS_COUNT=$((PASS_COUNT + 1))
  else
    printf 'FAIL: %s (unexpected existing file: %s)\n' "$msg" "$path" >&2
    FAIL_COUNT=$((FAIL_COUNT + 1))
  fi
}

TMPDIR_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/honeypot-nft-test.XXXXXX")"
trap 'rm -rf "$TMPDIR_ROOT"' EXIT

echo "=== 1. Static syntax check ==="
bash -n "$SCRIPT"
PASS_COUNT=$((PASS_COUNT + 1))

# Shared realistic nft -j fixture (IPv4 + IPv6 + with counter + without counter legacy kernel)
NFT_JSON_FIXTURE="${TMPDIR_ROOT}/nft-list.json"
cat > "$NFT_JSON_FIXTURE" <<'EOF'
{
  "nftables": [
    {"metainfo": {"version": "1.0.9", "release_name": "Old Doc Yak #3", "json_schema_version": 1}},
    {"table": {"family": "inet", "name": "xui_honeypot", "handle": 42}},
    {"counter": {"family": "inet", "name": "blocked_v4", "table": "xui_honeypot", "handle": 1, "packets": 180, "bytes": 10800}},
    {"counter": {"family": "inet", "name": "blocked_v6", "table": "xui_honeypot", "handle": 2, "packets": 20, "bytes": 1600}},
    {"counter": {"family": "inet", "name": "bait_tcp_22", "table": "xui_honeypot", "handle": 3, "packets": 95, "bytes": 5700}},
    {"counter": {"family": "inet", "name": "bait_tcp_54321", "table": "xui_honeypot", "handle": 4, "packets": 14, "bytes": 840}},
    {"counter": {"family": "inet", "name": "bait_tcp_3306", "table": "xui_honeypot", "handle": 5, "packets": 0, "bytes": 0}},
    {
      "set": {
        "family": "inet",
        "name": "whitelist_v4",
        "table": "xui_honeypot",
        "type": "ipv4_addr",
        "flags": ["interval"],
        "elem": [
          "198.51.100.77",
          {"prefix": {"addr": "103.21.244.0", "len": 22}}
        ]
      }
    },
    {
      "set": {
        "family": "inet",
        "name": "whitelist_v6",
        "table": "xui_honeypot",
        "type": "ipv6_addr",
        "flags": ["interval"],
        "elem": [
          "2001:db8::9",
          {"prefix": {"addr": "2400:cb00::", "len": 32}}
        ]
      }
    },
    {
      "set": {
        "family": "inet",
        "name": "blacklist_v4",
        "table": "xui_honeypot",
        "type": "ipv4_addr",
        "flags": ["dynamic", "timeout"],
        "timeout": 86400,
        "size": 65536,
        "elem": [
          {"elem": {"val": "203.0.113.45", "timeout": 86400, "expires": 81200, "counter": {"packets": 40, "bytes": 2400}}},
          {"elem": {"val": "198.51.100.200", "timeout": 86400, "expires": 40000}}
        ]
      }
    },
    {
      "set": {
        "family": "inet",
        "name": "blacklist_v6",
        "table": "xui_honeypot",
        "type": "ipv6_addr",
        "flags": ["dynamic", "timeout"],
        "timeout": 86400,
        "size": 65536,
        "elem": [
          {"elem": {"val": "2001:db8:bad::1", "timeout": 86400, "expires": 72000, "counter": {"packets": 55, "bytes": 4400}}}
        ]
      }
    }
  ]
}
EOF

# Create reusable mock nft binary that records all invocations and returns fixture for `-j list table`
MOCK_NFT="${TMPDIR_ROOT}/mock-nft.sh"
NFT_LOG="${TMPDIR_ROOT}/nft.log"
cat > "$MOCK_NFT" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${NFT_LOG}"
if [[ "\${1:-}" == "-j" && "\${2:-}" == "list" ]]; then
  cat "${NFT_JSON_FIXTURE}"
  exit 0
fi
exit 0
EOF
chmod +x "$MOCK_NFT"

# Empty mock commands for clean isolation
MOCK_EMPTY="${TMPDIR_ROOT}/mock-empty.sh"
cat > "$MOCK_EMPTY" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
chmod +x "$MOCK_EMPTY"

echo "=== 2. Anti-lockout test: sshd on port 22 must be FORBIDDEN ==="
MOCK_SS_SSH22="${TMPDIR_ROOT}/mock-ss-ssh22.sh"
cat > "$MOCK_SS_SSH22" <<'EOF'
#!/usr/bin/env bash
cat <<'OUT'
State  Recv-Q Send-Q Local Address:Port Peer Address:Port Process
LISTEN 0      128    0.0.0.0:22         0.0.0.0:*         users:(("sshd",pid=901,fd=3))
LISTEN 0      4096   127.0.0.1:2053     0.0.0.0:*         users:(("x-ui",pid=1001,fd=7))
LISTEN 0      4096   *:443              *:*               users:(("nginx",pid=1100,fd=6))
OUT
EOF
chmod +x "$MOCK_SS_SSH22"

MOCK_SSHD_22="${TMPDIR_ROOT}/mock-sshd-22.sh"
cat > "$MOCK_SSHD_22" <<'EOF'
#!/usr/bin/env bash
echo "port 22"
EOF
chmod +x "$MOCK_SSHD_22"

DRY_OUT_22="$(
  HONEYPOT_SS_CMD="$MOCK_SS_SSH22" \
  HONEYPOT_SSHD_CMD="$MOCK_SSHD_22" \
  HONEYPOT_DOCKER_CMD="$MOCK_EMPTY" \
  HONEYPOT_XUI_CMD="$MOCK_EMPTY" \
  HONEYPOT_PORTAL_SYSTEMD_DIR="${TMPDIR_ROOT}/no-systemd-dir" \
  HONEYPOT_FALLBACK_DIR="${TMPDIR_ROOT}/fallback" \
  bash "$SCRIPT" setup --dry-run
)"

assert_contains "$DRY_OUT_22" "强制跳过" "port 22 marked forbidden when sshd listens on 22"
assert_contains "$DRY_OUT_22" "tcp dport { 22 } accept" "real SSH port 22 explicitly allowed before blacklist"
assert_not_contains "$DRY_OUT_22" "bait_tcp_22" "port 22 must NEVER become a bait port when sshd uses 22"
assert_not_contains "$DRY_OUT_22" "bait_tcp_2053" "occupied 3x-ui port 2053 must be skipped"
assert_not_contains "$DRY_OUT_22" "bait_tcp_443" "port 443 must be skipped by default"
assert_contains "$DRY_OUT_22" "bait_tcp_54321" "idle x-ui port 54321 recommended"
assert_contains "$DRY_OUT_22" "bait_tcp_3306" "idle MySQL port 3306 recommended"

# Even if caller explicitly forces --ports 22,3306, port 22 MUST still be blocked!
DRY_FORCED_22="$(
  HONEYPOT_SS_CMD="$MOCK_SS_SSH22" \
  HONEYPOT_SSHD_CMD="$MOCK_SSHD_22" \
  HONEYPOT_DOCKER_CMD="$MOCK_EMPTY" \
  HONEYPOT_XUI_CMD="$MOCK_EMPTY" \
  bash "$SCRIPT" setup --dry-run --ports 22,3306
)"
assert_not_contains "$DRY_FORCED_22" "bait_tcp_22" "explicit --ports 22 still blocked when sshd is on 22"
assert_contains "$DRY_FORCED_22" "bait_tcp_3306" "explicit --ports 3306 allowed"

echo "=== 3. SSH migrated to 22822 + 22 idle + Docker /data auto-discovery + CF whitelist ==="
MOCK_SS_22822="${TMPDIR_ROOT}/mock-ss-22822.sh"
cat > "$MOCK_SS_22822" <<'EOF'
#!/usr/bin/env bash
cat <<'OUT'
State  Recv-Q Send-Q Local Address:Port Peer Address:Port Process
LISTEN 0      128    0.0.0.0:22822      0.0.0.0:*         users:(("sshd",pid=902,fd=3))
LISTEN 0      128    [::]:22822         [::]:*            users:(("sshd",pid=902,fd=4))
LISTEN 0      4096   127.0.0.1:2053     0.0.0.0:*         users:(("x-ui",pid=1002,fd=7))
LISTEN 0      4096   *:443              *:*               users:(("nginx",pid=1101,fd=6))
OUT
EOF
chmod +x "$MOCK_SS_22822"

MOCK_SSHD_22822="${TMPDIR_ROOT}/mock-sshd-22822.sh"
cat > "$MOCK_SSHD_22822" <<'EOF'
#!/usr/bin/env bash
echo "port 22822"
EOF
chmod +x "$MOCK_SSHD_22822"

MOCK_DOCKER_DATA="${TMPDIR_ROOT}/docker-portal-data"
mkdir -p "$MOCK_DOCKER_DATA"
MOCK_DOCKER="${TMPDIR_ROOT}/mock-docker.sh"
cat > "$MOCK_DOCKER" <<EOF
#!/usr/bin/env bash
if [[ "\${1:-}" == "ps" ]]; then
  printf 'abc123def\t3x-ui-portal\t3x-ui-portal:latest\n'
  printf 'xyz987uvw\t3x-ui\tghcr.io/mhsanaei/3x-ui:latest\t127.0.0.1:2053->2053/tcp\n'
  exit 0
fi
if [[ "\${1:-}" == "inspect" ]]; then
  printf '%s\n' "${MOCK_DOCKER_DATA}"
  exit 0
fi
exit 0
EOF
chmod +x "$MOCK_DOCKER"

CF_V4_FILE="${TMPDIR_ROOT}/cf-v4.txt"
CF_V6_FILE="${TMPDIR_ROOT}/cf-v6.txt"
printf '103.21.244.0/22\n104.16.0.0/13\n' > "$CF_V4_FILE"
printf '2400:cb00::/32\n2606:4700::/32\n' > "$CF_V6_FILE"

TEST_CONF="${TMPDIR_ROOT}/etc/xui-honeypot.conf"
TEST_NFT="${TMPDIR_ROOT}/etc/nftables.d/xui-honeypot.nft"
TEST_SYSTEMD="${TMPDIR_ROOT}/etc/systemd/system"
TEST_CRON="${TMPDIR_ROOT}/etc/cron.d/xui-honeypot-export"
TEST_INSTALL_BIN="${TMPDIR_ROOT}/usr/local/sbin/xui-honeypot"
: > "$NFT_LOG"

SETUP_OUT="$(
  HONEYPOT_ALLOW_NON_ROOT=1 \
  HONEYPOT_SS_CMD="$MOCK_SS_22822" \
  HONEYPOT_SSHD_CMD="$MOCK_SSHD_22822" \
  HONEYPOT_NFT_CMD="$MOCK_NFT" \
  HONEYPOT_DOCKER_CMD="$MOCK_DOCKER" \
  HONEYPOT_XUI_CMD="$MOCK_EMPTY" \
  HONEYPOT_CF_V4_FILE="$CF_V4_FILE" \
  HONEYPOT_CF_V6_FILE="$CF_V6_FILE" \
  HONEYPOT_CONF_FILE="$TEST_CONF" \
  HONEYPOT_NFT_FILE="$TEST_NFT" \
  HONEYPOT_SYSTEMD_DIR="$TEST_SYSTEMD" \
  HONEYPOT_CRON_FILE="$TEST_CRON" \
  HONEYPOT_SCRIPT_INSTALL_PATH="$TEST_INSTALL_BIN" \
  HONEYPOT_FORCE_CRON=1 \
  HONEYPOT_HOSTNAME="vps-test-01" \
  SSH_CONNECTION="198.51.100.77 51234 203.0.113.10 22822" \
  bash "$SCRIPT" setup --non-interactive --cf-whitelist --timeout 7d --whitelist "192.0.2.5,2001:db8::9"
)"

assert_contains "$SETUP_OUT" "发现模式：docker" "auto-discovered Docker /data mount"
assert_file_exists "$TEST_NFT" "generated nftables ruleset file exists"
assert_file_exists "$TEST_CONF" "generated config file exists"
assert_file_exists "$TEST_CRON" "cron persistence fallback installed"
assert_file_exists "${MOCK_DOCKER_DATA}/honeypot-status.json" "exported snapshot written into Docker /data mount"

NFT_CONTENT="$(cat "$TEST_NFT")"
assert_contains "$NFT_CONTENT" "add table inet xui_honeypot" "uses atomic add table"
assert_contains "$NFT_CONTENT" "flush table inet xui_honeypot" "uses flush table instead of delete table"
assert_not_contains "$NFT_CONTENT" "delete table" "ruleset never uses delete table (first-load safe)"
assert_contains "$NFT_CONTENT" "198.51.100.77" "auto-whitelists current SSH client IP"
assert_contains "$NFT_CONTENT" "192.0.2.5" "includes custom IPv4 whitelist"
assert_contains "$NFT_CONTENT" "103.21.244.0/22" "includes Cloudflare IPv4 CIDR"
assert_contains "$NFT_CONTENT" "2001:db8::9" "includes custom IPv6 whitelist"
assert_contains "$NFT_CONTENT" "2400:cb00::/32" "includes Cloudflare IPv6 CIDR"
assert_contains "$NFT_CONTENT" "tcp dport { 22822 } accept" "unconditionally accepts real SSH port 22822"
assert_contains "$NFT_CONTENT" "meta nfproto ipv4 tcp dport 22 ct state new counter name bait_tcp_22 update @blacklist_v4 { ip saddr timeout 7d } drop" "IPv4 bait rule for idle port 22"
assert_contains "$NFT_CONTENT" "meta nfproto ipv6 tcp dport 22 ct state new counter name bait_tcp_22 update @blacklist_v6 { ip6 saddr timeout 7d } drop" "IPv6 bait rule for idle port 22"
assert_not_contains "$NFT_CONTENT" "bait_tcp_2053" "occupied 3x-ui port 2053 excluded"
assert_not_contains "$NFT_CONTENT" "bait_tcp_22822" "real SSH port 22822 excluded"
assert_not_contains "$NFT_CONTENT" "bait_tcp_443" "port 443 excluded without explicit CF-only opt-in"

# Verify rule ordering inside chain input: whitelist < ssh < blacklist < bait
LINE_WL="$(grep -n 'ip saddr @whitelist_v4 accept' "$TEST_NFT" | head -n1 | cut -d: -f1)"
LINE_SSH="$(grep -n 'tcp dport { 22822 } accept' "$TEST_NFT" | head -n1 | cut -d: -f1)"
LINE_BL="$(grep -n 'ip saddr @blacklist_v4 counter name blocked_v4 drop' "$TEST_NFT" | head -n1 | cut -d: -f1)"
LINE_BAIT="$(grep -n 'bait_tcp_22 update @blacklist_v4' "$TEST_NFT" | head -n1 | cut -d: -f1)"
if [[ "$LINE_WL" -lt "$LINE_SSH" && "$LINE_SSH" -lt "$LINE_BL" && "$LINE_BL" -lt "$LINE_BAIT" ]]; then
  PASS_COUNT=$((PASS_COUNT + 1))
else
  printf 'FAIL: rule ordering broken (wl=%s ssh=%s bl=%s bait=%s)\n' "$LINE_WL" "$LINE_SSH" "$LINE_BL" "$LINE_BAIT" >&2
  FAIL_COUNT=$((FAIL_COUNT + 1))
fi

# Verify `nft -c -f` ran before `nft -f`
NFT_CALL_1="$(sed -n '1p' "$NFT_LOG")"
NFT_CALL_2="$(sed -n '2p' "$NFT_LOG")"
assert_contains "$NFT_CALL_1" "-c -f" "nft syntax check (-c -f) executed before apply"
assert_contains "$NFT_CALL_2" "-f ${TEST_NFT}" "nft apply (-f) executed after syntax check"

echo "=== 4. Port 443 CF-only opt-in guardrail ==="
DRY_443_OK="$(
  HONEYPOT_SS_CMD="$MOCK_SS_22822" \
  HONEYPOT_SSHD_CMD="$MOCK_SSHD_22822" \
  HONEYPOT_DOCKER_CMD="$MOCK_EMPTY" \
  HONEYPOT_XUI_CMD="$MOCK_EMPTY" \
  HONEYPOT_CF_V4_FILE="$CF_V4_FILE" \
  HONEYPOT_CF_V6_FILE="$CF_V6_FILE" \
  bash "$SCRIPT" setup --dry-run --cf-whitelist --allow-443-cf-only
)"
assert_contains "$DRY_443_OK" "bait_tcp_443" "port 443 allowed when CF whitelist + --allow-443-cf-only both set"

DRY_443_NO_CF="$(
  HONEYPOT_SS_CMD="$MOCK_SS_22822" \
  HONEYPOT_SSHD_CMD="$MOCK_SSHD_22822" \
  HONEYPOT_DOCKER_CMD="$MOCK_EMPTY" \
  HONEYPOT_XUI_CMD="$MOCK_EMPTY" \
  bash "$SCRIPT" setup --dry-run --ports 22,443 --no-cf-whitelist --allow-443-cf-only
)"
assert_not_contains "$DRY_443_NO_CF" "bait_tcp_443" "port 443 rejected without CF whitelist"

echo "=== 5. Verify exported JSON schema (python3 & jq fallback) ==="
python3 - "${MOCK_DOCKER_DATA}/honeypot-status.json" <<'PYEOF'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    d = json.load(f)

assert d["schema_version"] == 1, d
assert d["enabled"] is True, d
assert d["host_hostname"] == "vps-test-01", d
assert d["nft_table"] == "inet xui_honeypot", d
assert d["ban_timeout_seconds"] == 86400, d
assert d["max_entries"] == 65536, d
assert d["export_interval_seconds"] == 300, d
assert d["whitelist_count"] == 4, d
assert d["cf_whitelist_enabled"] is True, d
assert d["active_ban_count"] == 3, d
# blocked_v4(180) + blocked_v6(20) + bait_22(95) + bait_54321(14) + bait_3306(0) = 309
assert d["dropped_packets_total"] == 309, d
assert d["dropped_bytes_total"] == 10800 + 1600 + 5700 + 840, d
assert len(d["bait_ports"]) == 3, d
assert d["bait_ports"][0]["port"] == 22 and d["bait_ports"][0]["hits"] == 95 and d["bait_ports"][0]["service"] == "SSH"
assert len(d["banned_ips"]) == 3, d
# Sorted by hits desc: ipv6 (55), ipv4 (40), legacy ipv4 without counter (0)
assert d["banned_ips"][0]["ip"] == "2001:db8:bad::1" and d["banned_ips"][0]["family"] == "ipv6" and d["banned_ips"][0]["hits"] == 55
assert d["banned_ips"][1]["ip"] == "203.0.113.45" and d["banned_ips"][1]["family"] == "ipv4" and d["banned_ips"][1]["hits"] == 40
assert d["banned_ips"][2]["ip"] == "198.51.100.200" and d["banned_ips"][2]["hits"] == 0 and d["banned_ips"][2]["bytes"] == 0
PYEOF
PASS_COUNT=$((PASS_COUNT + 1))

if command -v jq >/dev/null 2>&1; then
  JQ_OUT_JSON="${TMPDIR_ROOT}/honeypot-jq.json"
  HONEYPOT_PREFER_JQ=1 \
  HONEYPOT_NFT_CMD="$MOCK_NFT" \
  HONEYPOT_CONF_FILE="$TEST_CONF" \
  HONEYPOT_HOSTNAME="vps-jq-01" \
  bash "$SCRIPT" export --status-file "$JQ_OUT_JSON" --quiet
  python3 - "$JQ_OUT_JSON" <<'PYEOF'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    d = json.load(f)
assert d["schema_version"] == 1
assert d["host_hostname"] == "vps-jq-01"
assert d["active_ban_count"] == 3
assert d["dropped_packets_total"] == 309
assert d["banned_ips"][0]["ip"] == "2001:db8:bad::1"
assert d["banned_ips"][2]["ip"] == "198.51.100.200" and d["banned_ips"][2]["hits"] == 0
PYEOF
  PASS_COUNT=$((PASS_COUNT + 1))
fi

echo "=== 6. Subcommands: status, unban, allow, uninstall ==="
STATUS_OUT="$(
  HONEYPOT_NFT_CMD="$MOCK_NFT" \
  HONEYPOT_CONF_FILE="$TEST_CONF" \
  HONEYPOT_HOSTNAME="vps-test-01" \
  bash "$SCRIPT" status
)"
assert_contains "$STATUS_OUT" "inet xui_honeypot" "status displays nft table name"
assert_contains "$STATUS_OUT" "2001:db8:bad::1" "status displays top banned IPv6"
assert_contains "$STATUS_OUT" "203.0.113.45" "status displays top banned IPv4"

: > "$NFT_LOG"
HONEYPOT_ALLOW_NON_ROOT=1 \
HONEYPOT_NFT_CMD="$MOCK_NFT" \
HONEYPOT_CONF_FILE="$TEST_CONF" \
bash "$SCRIPT" unban 203.0.113.45 >/dev/null

HONEYPOT_ALLOW_NON_ROOT=1 \
HONEYPOT_NFT_CMD="$MOCK_NFT" \
HONEYPOT_CONF_FILE="$TEST_CONF" \
bash "$SCRIPT" unban 2001:db8:bad::1 >/dev/null

NFT_UNBAN_LOG="$(cat "$NFT_LOG")"
assert_contains "$NFT_UNBAN_LOG" "delete element inet xui_honeypot blacklist_v4 { 203.0.113.45 }" "unban IPv4 deletes from blacklist_v4"
assert_contains "$NFT_UNBAN_LOG" "delete element inet xui_honeypot blacklist_v6 { 2001:db8:bad::1 }" "unban IPv6 deletes from blacklist_v6"

: > "$NFT_LOG"
HONEYPOT_ALLOW_NON_ROOT=1 \
HONEYPOT_NFT_CMD="$MOCK_NFT" \
HONEYPOT_CONF_FILE="$TEST_CONF" \
HONEYPOT_NFT_FILE="$TEST_NFT" \
HONEYPOT_CF_V4_FILE="$CF_V4_FILE" \
HONEYPOT_CF_V6_FILE="$CF_V6_FILE" \
bash "$SCRIPT" allow 198.51.100.88 >/dev/null

NFT_ALLOW_LOG="$(cat "$NFT_LOG")"
assert_contains "$NFT_ALLOW_LOG" "add element inet xui_honeypot whitelist_v4 { 198.51.100.88 }" "allow adds to live whitelist_v4"
assert_contains "$NFT_ALLOW_LOG" "delete element inet xui_honeypot blacklist_v4 { 198.51.100.88 }" "allow removes from live blacklist_v4"
assert_contains "$(cat "$TEST_CONF")" "198.51.100.88" "allow persists IP in config"
assert_contains "$(cat "$TEST_NFT")" "198.51.100.88" "allow persists IP in nft ruleset"

# Place an unrelated file in Docker data dir to verify uninstall never touches unrelated files
touch "${MOCK_DOCKER_DATA}/portal.db"
: > "$NFT_LOG"
HONEYPOT_ALLOW_NON_ROOT=1 \
HONEYPOT_NFT_CMD="$MOCK_NFT" \
HONEYPOT_SYSTEMCTL_CMD="$MOCK_EMPTY" \
HONEYPOT_CONF_FILE="$TEST_CONF" \
HONEYPOT_NFT_FILE="$TEST_NFT" \
HONEYPOT_SYSTEMD_DIR="$TEST_SYSTEMD" \
HONEYPOT_CRON_FILE="$TEST_CRON" \
HONEYPOT_SCRIPT_INSTALL_PATH="$TEST_INSTALL_BIN" \
bash "$SCRIPT" uninstall --yes >/dev/null

NFT_UNINSTALL_LOG="$(cat "$NFT_LOG")"
assert_contains "$NFT_UNINSTALL_LOG" "delete table inet xui_honeypot" "uninstall deletes ONLY table inet xui_honeypot"
assert_not_contains "$NFT_UNINSTALL_LOG" "flush ruleset" "uninstall NEVER flushes entire ruleset"
assert_file_absent "$TEST_NFT" "uninstall removes nft ruleset file"
assert_file_absent "$TEST_CONF" "uninstall removes config file"
assert_file_absent "$TEST_CRON" "uninstall removes cron file"
assert_file_absent "${MOCK_DOCKER_DATA}/honeypot-status.json" "uninstall removes snapshot json"
assert_file_exists "${MOCK_DOCKER_DATA}/portal.db" "uninstall leaves portal.db untouched"

echo "----------------------------------------------"
echo "Passed: ${PASS_COUNT}, Failed: ${FAIL_COUNT}"
if [[ "$FAIL_COUNT" -ne 0 ]]; then
  exit 1
fi
echo "ALL HONEYPOT SCRIPT OFFLINE TESTS PASSED!"
