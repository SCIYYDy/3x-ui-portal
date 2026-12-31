#!/usr/bin/env bash
# ==============================================================================
# 3x-ui-portal Host nftables Interactive Port-Scan Honeypot Script
#
# Security Architecture:
#   - All packet filtering, port-scan trapping, and dynamic IP banning run in
#     the host Linux kernel via an isolated nftables table (`inet xui_honeypot`).
#   - 3x-ui-portal runs as non-root (UID 10001), requires no extra privileges
#     for the honeypot, performs zero firewall write operations, and only reads
#     the atomically exported JSON snapshot (`honeypot-status.json`).
#   - Pre-flight port safety checks prevent SSH/3x-ui self-lockout.
#
# Subcommands:
#   setup      Interactive (or --non-interactive / --dry-run) setup wizard
#   status     Display live honeypot status, bait port hits & top banned IPs
#   unban      Remove an IP from blacklist_v4 / blacklist_v6 and refresh JSON
#   allow      Add an IP/CIDR to permanent whitelist, unban & persist config
#   export     Export `nft -j list table inet xui_honeypot` to read-only JSON
#   uninstall  Cleanly remove ONLY `table inet xui_honeypot` and its units/files
# ==============================================================================
set -euo pipefail

# ------------------------------------------------------------------------------
# Constants & Overridable Paths / Commands (supports offline mock testing)
# ------------------------------------------------------------------------------
NFT_TABLE_FAMILY="inet"
NFT_TABLE_NAME="xui_honeypot"
NFT_TABLE_SPEC="${NFT_TABLE_FAMILY} ${NFT_TABLE_NAME}"

CONF_FILE="${HONEYPOT_CONF_FILE:-/etc/xui-honeypot.conf}"
NFT_FILE="${HONEYPOT_NFT_FILE:-/etc/nftables.d/xui-honeypot.nft}"
SYSTEMD_DIR="${HONEYPOT_SYSTEMD_DIR:-/etc/systemd/system}"
CRON_FILE="${HONEYPOT_CRON_FILE:-/etc/cron.d/xui-honeypot-export}"
PORTAL_SYSTEMD_DIR="${HONEYPOT_PORTAL_SYSTEMD_DIR:-/var/lib/3x-ui-portal}"
FALLBACK_DIR="${HONEYPOT_FALLBACK_DIR:-/var/lib/3x-ui-portal-honeypot}"
SCRIPT_INSTALL_PATH="${HONEYPOT_SCRIPT_INSTALL_PATH:-/usr/local/sbin/xui-honeypot}"

SS_CMD="${HONEYPOT_SS_CMD:-ss -ltnp}"
NETSTAT_CMD="${HONEYPOT_NETSTAT_CMD:-netstat -ltn}"
SSHD_CMD="${HONEYPOT_SSHD_CMD:-sshd -T}"
NFT_CMD="${HONEYPOT_NFT_CMD:-nft}"
DOCKER_CMD="${HONEYPOT_DOCKER_CMD:-docker}"
XUI_CMD="${HONEYPOT_XUI_CMD:-x-ui}"
SYSTEMCTL_CMD="${HONEYPOT_SYSTEMCTL_CMD:-systemctl}"
CURL_CMD="${HONEYPOT_CURL_CMD:-curl}"
PYTHON_CMD="${HONEYPOT_PYTHON_CMD:-python3}"
JQ_CMD="${HONEYPOT_JQ_CMD:-jq}"

DEFAULT_BAN_TIMEOUT="24h"
DEFAULT_MAX_ENTRIES="65536"
DEFAULT_EXPORT_INTERVAL="300"

# Candidate bait ports in presentation order
CANDIDATE_PORTS=(22 2053 54321 23 3306 3389 6379 443)

# Global detection state (Bash 3.2+ compatible indexed arrays)
REAL_SSH_PORTS=()
XUI_PORTS=()
LISTENING_PORTS=()
LISTENING_PROCS=()

# Colors (disabled automatically when stdout is not a TTY)
if [[ -t 1 ]]; then
  C_RESET=$'\033[0m'
  C_BOLD=$'\033[1m'
  C_RED=$'\033[0;31m'
  C_GREEN=$'\033[0;32m'
  C_YELLOW=$'\033[0;33m'
  C_BLUE=$'\033[0;34m'
  C_CYAN=$'\033[0;36m'
else
  C_RESET=""
  C_BOLD=""
  C_RED=""
  C_GREEN=""
  C_YELLOW=""
  C_BLUE=""
  C_CYAN=""
fi

# ------------------------------------------------------------------------------
# Logging & Helpers
# ------------------------------------------------------------------------------
log_info()  { printf '%s[INFO]%s %s\n'  "$C_BLUE"   "$C_RESET" "$*"; }
log_ok()    { printf '%s[OK]%s %s\n'    "$C_GREEN"  "$C_RESET" "$*"; }
log_warn()  { printf '%s[WARN]%s %s\n'  "$C_YELLOW" "$C_RESET" "$*"; }
log_err()   { printf '%s[ERROR]%s %s\n' "$C_RED"    "$C_RESET" "$*" >&2; }

require_root() {
  if [[ "${HONEYPOT_ALLOW_NON_ROOT:-0}" == "1" ]]; then
    return 0
  fi
  if [[ "$(id -u)" -ne 0 ]]; then
    log_err "此操作需要 root 权限，请使用 sudo 运行（或使用 setup --dry-run 进行只读预览）。"
    exit 1
  fi
}

trim() {
  local s="$1"
  s="${s#"${s%%[![:space:]]*}"}"
  s="${s%"${s##*[![:space:]]}"}"
  printf '%s' "$s"
}

to_lower() {
  printf '%s' "$1" | tr '[:upper:]' '[:lower:]'
}

port_service_name() {
  case "$1" in
    22)    printf 'SSH' ;;
    23)    printf 'Telnet' ;;
    80)    printf 'HTTP' ;;
    443)   printf 'HTTPS' ;;
    2053)  printf '3x-ui' ;;
    3306)  printf 'MySQL' ;;
    3389)  printf 'RDP' ;;
    5432)  printf 'PostgreSQL' ;;
    6379)  printf 'Redis' ;;
    8080)  printf 'HTTP-Alt' ;;
    54321) printf 'x-ui' ;;
    *)     printf 'TCP/%s' "$1" ;;
  esac
}

is_valid_port() {
  local p="$1"
  [[ "$p" =~ ^[0-9]+$ ]] && [[ "$p" -ge 1 && "$p" -le 65535 ]]
}

is_valid_ipv4() {
  local ip="$1"
  if [[ ! "$ip" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]; then
    return 1
  fi
  local IFS='.'
  local o1 o2 o3 o4
  read -r o1 o2 o3 o4 <<< "$ip"
  [[ "$o1" -le 255 && "$o2" -le 255 && "$o3" -le 255 && "$o4" -le 255 ]]
}

is_valid_ipv4_cidr() {
  local entry="$1"
  if [[ "$entry" == */* ]]; then
    local ip="${entry%/*}"
    local prefix="${entry#*/}"
    is_valid_ipv4 "$ip" && [[ "$prefix" =~ ^[0-9]+$ ]] && [[ "$prefix" -ge 0 && "$prefix" -le 32 ]]
  else
    is_valid_ipv4 "$entry"
  fi
}

is_valid_ipv6() {
  local ip="$1"
  # Reject whitespace, braces, quotes, semicolons, etc. Must contain at least one colon.
  [[ "$ip" == *:* ]] || return 1
  [[ "$ip" =~ ^[0-9A-Fa-f:]+$ ]] || return 1
  [[ "$ip" != *:::* ]] || return 1
  return 0
}

is_valid_ipv6_cidr() {
  local entry="$1"
  if [[ "$entry" == */* ]]; then
    local ip="${entry%/*}"
    local prefix="${entry#*/}"
    is_valid_ipv6 "$ip" && [[ "$prefix" =~ ^[0-9]+$ ]] && [[ "$prefix" -ge 0 && "$prefix" -le 128 ]]
  else
    is_valid_ipv6 "$entry"
  fi
}

ip_family() {
  local entry="$1"
  if is_valid_ipv4_cidr "$entry"; then
    printf 'v4'
  elif is_valid_ipv6_cidr "$entry"; then
    printf 'v6'
  else
    printf 'invalid'
  fi
}

parse_timeout_to_seconds() {
  local raw
  raw="$(to_lower "$(trim "$1")")"
  if [[ "$raw" =~ ^([0-9]+)s$ ]]; then
    printf '%s' "${BASH_REMATCH[1]}"
  elif [[ "$raw" =~ ^([0-9]+)m$ ]]; then
    printf '%s' "$(( BASH_REMATCH[1] * 60 ))"
  elif [[ "$raw" =~ ^([0-9]+)h$ ]]; then
    printf '%s' "$(( BASH_REMATCH[1] * 3600 ))"
  elif [[ "$raw" =~ ^([0-9]+)d$ ]]; then
    printf '%s' "$(( BASH_REMATCH[1] * 86400 ))"
  elif [[ "$raw" =~ ^[0-9]+$ ]]; then
    printf '%s' "$raw"
  else
    return 1
  fi
}

normalize_nft_timeout() {
  local raw
  raw="$(to_lower "$(trim "$1")")"
  if [[ "$raw" =~ ^[0-9]+[smhd]$ ]]; then
    printf '%s' "$raw"
  elif [[ "$raw" =~ ^[0-9]+$ ]]; then
    printf '%ss' "$raw"
  else
    return 1
  fi
}

array_contains() {
  local needle="$1"
  shift || true
  local item
  for item in "$@"; do
    if [[ "$item" == "$needle" ]]; then
      return 0
    fi
  done
  return 1
}

join_by() {
  local sep="$1"
  shift || true
  local out=""
  local item
  for item in "$@"; do
    if [[ -z "$out" ]]; then
      out="$item"
    else
      out="${out}${sep}${item}"
    fi
  done
  printf '%s' "$out"
}

run_shell_cmd() {
  # Execute configurable command string safely without eval (supports mock commands with args)
  local cmd_str="$1"
  shift || true
  local cmd_parts=()
  read -r -a cmd_parts <<< "$cmd_str"
  "${cmd_parts[@]}" "$@"
}

# ------------------------------------------------------------------------------
# Pre-flight Host Port Safety Detection (Anti-lockout Iron Law)
# ------------------------------------------------------------------------------
add_real_ssh_port() {
  local p="$1"
  if is_valid_port "$p"; then
    if [[ "${#REAL_SSH_PORTS[@]}" -eq 0 ]] || ! array_contains "$p" "${REAL_SSH_PORTS[@]}"; then
      REAL_SSH_PORTS+=("$p")
    fi
  fi
}

add_xui_port() {
  local p="$1"
  if is_valid_port "$p"; then
    if [[ "${#XUI_PORTS[@]}" -eq 0 ]] || ! array_contains "$p" "${XUI_PORTS[@]}"; then
      XUI_PORTS+=("$p")
    fi
  fi
}

record_listening_port() {
  local p="$1"
  local proc="$2"
  is_valid_port "$p" || return 0
  if [[ -z "$proc" ]]; then
    proc="unknown"
  fi
  local i
  for ((i = 0; i < ${#LISTENING_PORTS[@]}; i++)); do
    if [[ "${LISTENING_PORTS[$i]}" == "$p" ]]; then
      if [[ "${LISTENING_PROCS[$i]}" == "unknown" && "$proc" != "unknown" ]]; then
        LISTENING_PROCS[$i]="$proc"
      elif [[ "$proc" != "unknown" && ",${LISTENING_PROCS[$i]}," != *",${proc},"* ]]; then
        LISTENING_PROCS[$i]="${LISTENING_PROCS[$i]},${proc}"
      fi
      return 0
    fi
  done
  LISTENING_PORTS+=("$p")
  LISTENING_PROCS+=("$proc")
}

get_listening_proc() {
  local p="$1"
  local i
  for ((i = 0; i < ${#LISTENING_PORTS[@]}; i++)); do
    if [[ "${LISTENING_PORTS[$i]}" == "$p" ]]; then
      printf '%s' "${LISTENING_PROCS[$i]}"
      return 0
    fi
  done
  return 1
}

is_port_listening() {
  local p="$1"
  [[ "${#LISTENING_PORTS[@]}" -gt 0 ]] && array_contains "$p" "${LISTENING_PORTS[@]}"
}

is_real_ssh_port() {
  local p="$1"
  [[ "${#REAL_SSH_PORTS[@]}" -gt 0 ]] && array_contains "$p" "${REAL_SSH_PORTS[@]}"
}

is_xui_port() {
  local p="$1"
  [[ "${#XUI_PORTS[@]}" -gt 0 ]] && array_contains "$p" "${XUI_PORTS[@]}"
}

parse_ss_or_netstat_output() {
  awk '
    /LISTEN/ {
      local_addr = ""
      proc = ""
      if ($1 == "LISTEN") {
        local_addr = $4
      } else if ($2 == "LISTEN") {
        local_addr = $5
      } else {
        local_addr = $4
      }
      if (local_addr == "") next
      # Extract port after the last colon
      n = split(local_addr, parts, ":")
      port = parts[n]
      if (port !~ /^[0-9]+$/) next

      # Parse process name from ss: users:(("sshd",pid=123,fd=3))
      if (match($0, /users:\(\("[^"]+"/)) {
        s = substr($0, RSTART, RLENGTH)
        sub(/^users:\(\("/, "", s)
        sub(/"$/, "", s)
        proc = s
      } else if ($7 ~ /^[0-9]+\//) {
        s = $7
        sub(/^[0-9]+\//, "", s)
        proc = s
      }
      print port "\t" proc
    }
  '
}

detect_host_ports() {
  REAL_SSH_PORTS=()
  XUI_PORTS=()
  LISTENING_PORTS=()
  LISTENING_PROCS=()

  # 1. All currently listening TCP ports (ss -ltnp, fallback netstat -ltn)
  local ss_out=""
  if ss_out="$(run_shell_cmd "$SS_CMD" 2>/dev/null)" && [[ -n "$ss_out" ]]; then
    :
  elif ss_out="$(run_shell_cmd "$NETSTAT_CMD" 2>/dev/null)" && [[ -n "$ss_out" ]]; then
    :
  else
    ss_out=""
  fi

  if [[ -n "$ss_out" ]]; then
    local line port proc
    while IFS=$'\t' read -r port proc; do
      [[ -n "$port" ]] || continue
      record_listening_port "$port" "$proc"
      case "$(to_lower "$proc")" in
        *sshd*)
          add_real_ssh_port "$port"
          ;;
        *x-ui*)
          add_xui_port "$port"
          ;;
      esac
    done < <(printf '%s\n' "$ss_out" | parse_ss_or_netstat_output)
  fi

  # 2. Real SSH ports from sshd -T
  local sshd_out=""
  if sshd_out="$(run_shell_cmd "$SSHD_CMD" 2>/dev/null)" && [[ -n "$sshd_out" ]]; then
    local p
    while IFS= read -r p; do
      add_real_ssh_port "$p"
    done < <(printf '%s\n' "$sshd_out" | awk 'tolower($1) == "port" && $2 ~ /^[0-9]+$/ { print $2 }')
  fi

  # Fallback to /etc/ssh/sshd_config only if nothing was detected AND sshd cmd was not explicitly mocked
  if [[ "${#REAL_SSH_PORTS[@]}" -eq 0 && -z "${HONEYPOT_SSHD_CMD:-}" && -r /etc/ssh/sshd_config ]]; then
    local p
    while IFS= read -r p; do
      add_real_ssh_port "$p"
    done < <(awk 'tolower($1) == "port" && $2 ~ /^[0-9]+$/ { print $2 }' /etc/ssh/sshd_config 2>/dev/null || true)
  fi

  # Anti-lockout fail-safe: if SSH port still cannot be determined, assume 22 is SSH
  if [[ "${#REAL_SSH_PORTS[@]}" -eq 0 ]]; then
    add_real_ssh_port "22"
  fi

  # 3. 3x-ui panel ports: env override -> x-ui setting -show -> docker ps
  if [[ -n "${HONEYPOT_XUI_PORTS:-}" ]]; then
    local raw_p
    for raw_p in $(printf '%s' "$HONEYPOT_XUI_PORTS" | tr ',;' '  '); do
      add_xui_port "$raw_p"
    done
  fi

  local xui_out=""
  if xui_out="$(run_shell_cmd "$XUI_CMD" setting -show 2>/dev/null)" && [[ -n "$xui_out" ]]; then
    local xp
    while IFS= read -r xp; do
      add_xui_port "$xp"
    done < <(printf '%s\n' "$xui_out" | awk -F':' 'tolower($1) ~ /port/ { gsub(/[^0-9]/, "", $2); if ($2 != "") print $2 }')
  fi

  local docker_ps_out=""
  if docker_ps_out="$(run_shell_cmd "$DOCKER_CMD" ps --format '{{.Names}}\t{{.Image}}\t{{.Ports}}' 2>/dev/null)" && [[ -n "$docker_ps_out" ]]; then
    local dname dimg dports
    while IFS=$'\t' read -r dname dimg dports; do
      local low_name low_img
      low_name="$(to_lower "${dname:-}")"
      low_img="$(to_lower "${dimg:-}")"
      # Match 3x-ui / x-ui containers, explicitly excluding 3x-ui-portal
      if [[ "$low_name" == *portal* || "$low_img" == *portal* ]]; then
        continue
      fi
      if [[ "$low_name" == *x-ui* || "$low_img" == *x-ui* ]]; then
        local dp
        while IFS= read -r dp; do
          add_xui_port "$dp"
        done < <(printf '%s\n' "${dports:-}" | tr ',' '\n' | awk -F'->' 'NF >= 2 { n = split($1, a, ":"); p = a[n]; gsub(/[^0-9]/, "", p); if (p != "") print p }')
      fi
    done <<< "$docker_ps_out"
  fi
}

# Classify a single candidate port:
# Outputs: STATUS<TAB>REASON
# STATUS is one of: FORBIDDEN, RECOMMENDED, SKIP_IN_USE, SKIP_443
classify_candidate_port() {
  local port="$1"
  local proc=""
  proc="$(get_listening_proc "$port" 2>/dev/null || true)"

  if [[ "$port" == "22" ]]; then
    if is_real_ssh_port "22"; then
      printf 'FORBIDDEN\tSSH 服务仍运行在 22 端口，强制跳过以防锁死管理员！'
      return 0
    fi
    if is_port_listening "22"; then
      printf 'FORBIDDEN\t22 端口当前有进程监听 (%s)，强制跳过以防锁死！' "${proc:-unknown}"
      return 0
    fi
    printf 'RECOMMENDED\t安全可加入（推荐）— SSH 已迁至端口 %s 且 22 端口空闲' "$(join_by ',' "${REAL_SSH_PORTS[@]}")"
    return 0
  fi

  if is_real_ssh_port "$port"; then
    printf 'FORBIDDEN\t检测到该端口为真实 SSH 端口，强制跳过以防锁死！'
    return 0
  fi

  if [[ "$port" == "443" ]]; then
    if is_port_listening "443"; then
      printf 'SKIP_443\t默认跳过 — 正在监听 (%s)；避免误封直连代理 / ACME CA / CF，仅在确认 443 仅给 Cloudflare 回源且启用 CF 白名单时可选' "${proc:-unknown}"
    else
      printf 'SKIP_443\t默认跳过 — 避免误封直连代理 / ACME CA / CF，仅在确认 443 仅给 Cloudflare 回源且启用 CF 白名单时可选'
    fi
    return 0
  fi

  if is_xui_port "$port"; then
    if [[ -n "$proc" ]]; then
      printf 'SKIP_IN_USE\t默认跳过 — 检测到 3x-ui 面板占用 (进程: %s)' "$proc"
    else
      printf 'SKIP_IN_USE\t默认跳过 — 检测到 3x-ui 面板端口占用'
    fi
    return 0
  fi

  if is_port_listening "$port"; then
    printf 'SKIP_IN_USE\t默认跳过 — 当前有进程监听 (%s)' "${proc:-unknown}"
    return 0
  fi

  printf 'RECOMMENDED\t安全可加入（推荐）— 当前空闲'
}

print_detection_report() {
  printf '\n%s=== 宿主机端口安全前置检测报告 ===%s\n' "$C_BOLD" "$C_RESET"
  printf '  真实 SSH 端口（无条件放行，严禁作为诱饵）: %s%s%s\n' "$C_GREEN" "$(join_by ', ' "${REAL_SSH_PORTS[@]}")" "$C_RESET"
  if [[ "${#XUI_PORTS[@]}" -gt 0 ]]; then
    printf '  探测到的 3x-ui 面板端口: %s%s%s\n' "$C_CYAN" "$(join_by ', ' "${XUI_PORTS[@]}")" "$C_RESET"
  else
    printf '  探测到的 3x-ui 面板端口: 未检测到宿主机/容器映射\n'
  fi
  if [[ "${#LISTENING_PORTS[@]}" -gt 0 ]]; then
    local listen_summary=()
    local i
    for ((i = 0; i < ${#LISTENING_PORTS[@]}; i++)); do
      listen_summary+=("${LISTENING_PORTS[$i]}(${LISTENING_PROCS[$i]})")
    done
    printf '  当前监听 TCP 端口: %s\n' "$(join_by ', ' "${listen_summary[@]}")"
  else
    printf '  当前监听 TCP 端口: （未获取到监听列表）\n'
  fi

  printf '\n  %-7s %-9s %-14s %s\n' "端口" "常见服务" "检测判定" "说明"
  printf '  %-7s %-9s %-14s %s\n' "------" "--------" "------------" "----------------------------------------"
  local p status reason svc tag color
  for p in "${CANDIDATE_PORTS[@]}"; do
    svc="$(port_service_name "$p")"
    IFS=$'\t' read -r status reason <<< "$(classify_candidate_port "$p")"
    case "$status" in
      RECOMMENDED) tag="推荐加入"; color="$C_GREEN" ;;
      FORBIDDEN)   tag="强制跳过!"; color="$C_RED" ;;
      SKIP_IN_USE) tag="占用跳过"; color="$C_YELLOW" ;;
      SKIP_443)    tag="默认跳过"; color="$C_YELLOW" ;;
      *)           tag="$status";   color="$C_RESET" ;;
    esac
    printf '  %-7s %-9s %s%-14s%s %s\n' "$p" "$svc" "$color" "$tag" "$C_RESET" "$reason"
  done
  printf '\n'
}

# ------------------------------------------------------------------------------
# Portal Data Directory Auto-Discovery
# ------------------------------------------------------------------------------
# Outputs: PATH<TAB>SOURCE_MODE
# SOURCE_MODE is one of: explicit, docker, systemd, fallback
discover_status_file_path() {
  local explicit_path="${1:-}"
  if [[ -n "$explicit_path" ]]; then
    printf '%s\texplicit' "$explicit_path"
    return 0
  fi

  # Priority 2: Running 3x-ui-portal Docker container's /data mount Source
  local docker_ps_out=""
  if docker_ps_out="$(run_shell_cmd "$DOCKER_CMD" ps --format '{{.ID}}\t{{.Names}}\t{{.Image}}' 2>/dev/null)" && [[ -n "$docker_ps_out" ]]; then
    local cid cname cimg
    while IFS=$'\t' read -r cid cname cimg; do
      local low_name low_img
      low_name="$(to_lower "${cname:-}")"
      low_img="$(to_lower "${cimg:-}")"
      if [[ "$low_name" == *3x-ui-portal* || "$low_img" == *3x-ui-portal* ]]; then
        local mount_src=""
        mount_src="$(run_shell_cmd "$DOCKER_CMD" inspect --format '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Source}}{{end}}{{end}}' "$cid" 2>/dev/null || true)"
        mount_src="$(trim "$mount_src")"
        if [[ -n "$mount_src" ]]; then
          printf '%s/honeypot-status.json\tdocker' "${mount_src%/}"
          return 0
        fi
      fi
    done <<< "$docker_ps_out"
  fi

  # Priority 3: Host systemd data directory
  if [[ -d "$PORTAL_SYSTEMD_DIR" ]]; then
    printf '%s/honeypot-status.json\tsystemd' "${PORTAL_SYSTEMD_DIR%/}"
    return 0
  fi

  # Priority 4: Fallback standalone directory
  printf '%s/honeypot-status.json\tfallback' "${FALLBACK_DIR%/}"
}

# ------------------------------------------------------------------------------
# Whitelist Helpers (SSH Client IP + Cloudflare Official Ranges + Custom)
# ------------------------------------------------------------------------------
detect_ssh_client_ip() {
  local raw="${SSH_CONNECTION:-${SSH_CLIENT:-}}"
  if [[ -n "$raw" ]]; then
    local ip="${raw%% *}"
    if is_valid_ipv4 "$ip" || is_valid_ipv6 "$ip"; then
      printf '%s' "$ip"
      return 0
    fi
  fi
  return 1
}

fetch_cloudflare_ips() {
  local family="$1" # v4 or v6
  local file_override="" url=""
  if [[ "$family" == "v4" ]]; then
    file_override="${HONEYPOT_CF_V4_FILE:-}"
    url="https://www.cloudflare.com/ips-v4"
  else
    file_override="${HONEYPOT_CF_V6_FILE:-}"
    url="https://www.cloudflare.com/ips-v6"
  fi

  local content=""
  if [[ -n "$file_override" && -r "$file_override" ]]; then
    content="$(cat "$file_override")"
  else
    content="$(run_shell_cmd "$CURL_CMD" -fsSL --max-time 10 "$url" 2>/dev/null || true)"
  fi

  local line
  while IFS= read -r line; do
    line="$(trim "$line")"
    [[ -n "$line" ]] || continue
    if [[ "$family" == "v4" ]] && is_valid_ipv4_cidr "$line"; then
      printf '%s\n' "$line"
    elif [[ "$family" == "v6" ]] && is_valid_ipv6_cidr "$line"; then
      printf '%s\n' "$line"
    fi
  done <<< "$content"
}

# ------------------------------------------------------------------------------
# Configuration Persistence (/etc/xui-honeypot.conf)
# ------------------------------------------------------------------------------
load_config_if_exists() {
  CFG_BAIT_PORTS=""
  CFG_REAL_SSH_PORTS=""
  CFG_BAN_TIMEOUT="$DEFAULT_BAN_TIMEOUT"
  CFG_BAN_TIMEOUT_SECONDS="86400"
  CFG_MAX_ENTRIES="$DEFAULT_MAX_ENTRIES"
  CFG_EXPORT_INTERVAL="$DEFAULT_EXPORT_INTERVAL"
  CFG_CF_WHITELIST_ENABLED="false"
  CFG_CUSTOM_WHITELIST=""
  CFG_STATUS_FILE=""
  CFG_STATUS_MODE=""

  if [[ -r "$CONF_FILE" ]]; then
    local line key val
    while IFS= read -r line || [[ -n "$line" ]]; do
      line="$(trim "$line")"
      [[ -z "$line" || "$line" == \#* ]] && continue
      key="${line%%=*}"
      val="${line#*=}"
      val="${val#\"}"
      val="${val%\"}"
      case "$key" in
        BAIT_PORTS)              CFG_BAIT_PORTS="$val" ;;
        REAL_SSH_PORTS)          CFG_REAL_SSH_PORTS="$val" ;;
        BAN_TIMEOUT)             CFG_BAN_TIMEOUT="$val" ;;
        BAN_TIMEOUT_SECONDS)     CFG_BAN_TIMEOUT_SECONDS="$val" ;;
        MAX_ENTRIES)             CFG_MAX_ENTRIES="$val" ;;
        EXPORT_INTERVAL_SECONDS) CFG_EXPORT_INTERVAL="$val" ;;
        CF_WHITELIST_ENABLED)    CFG_CF_WHITELIST_ENABLED="$val" ;;
        CUSTOM_WHITELIST)        CFG_CUSTOM_WHITELIST="$val" ;;
        STATUS_FILE)             CFG_STATUS_FILE="$val" ;;
        STATUS_MODE)             CFG_STATUS_MODE="$val" ;;
      esac
    done < "$CONF_FILE"
  fi
}

write_config_file() {
  local bait_csv="$1"
  local ssh_csv="$2"
  local ban_timeout="$3"
  local ban_timeout_sec="$4"
  local max_entries="$5"
  local export_interval="$6"
  local cf_enabled="$7"
  local custom_wl_csv="$8"
  local status_file="$9"
  local status_mode="${10}"

  mkdir -p "$(dirname "$CONF_FILE")"
  local tmp="${CONF_FILE}.tmp.$$"
  cat > "$tmp" <<EOF
# 3x-ui-portal Host nftables Honeypot Configuration
# Generated at $(date -u +"%Y-%m-%dT%H:%M:%SZ")
BAIT_PORTS="${bait_csv}"
REAL_SSH_PORTS="${ssh_csv}"
BAN_TIMEOUT="${ban_timeout}"
BAN_TIMEOUT_SECONDS="${ban_timeout_sec}"
MAX_ENTRIES="${max_entries}"
EXPORT_INTERVAL_SECONDS="${export_interval}"
CF_WHITELIST_ENABLED="${cf_enabled}"
CUSTOM_WHITELIST="${custom_wl_csv}"
STATUS_FILE="${status_file}"
STATUS_MODE="${status_mode}"
EOF
  chmod 0600 "$tmp"
  mv -f "$tmp" "$CONF_FILE"
}

# ------------------------------------------------------------------------------
# nftables Ruleset Generation (Isolated table inet xui_honeypot)
# ------------------------------------------------------------------------------
generate_nft_ruleset() {
  local bait_csv="$1"
  local ssh_csv="$2"
  local ban_timeout="$3"
  local max_entries="$4"
  local wl_v4_csv="$5"
  local wl_v6_csv="$6"

  local bait_arr=()
  local p
  for p in $(printf '%s' "$bait_csv" | tr ',' ' '); do
    if is_valid_port "$p"; then
      bait_arr+=("$p")
    fi
  done

  local ssh_arr=()
  for p in $(printf '%s' "$ssh_csv" | tr ',' ' '); do
    if is_valid_port "$p"; then
      ssh_arr+=("$p")
    fi
  done
  if [[ "${#ssh_arr[@]}" -eq 0 ]]; then
    ssh_arr=(22)
  fi

  local wl4_arr=()
  local item
  for item in $(printf '%s' "$wl_v4_csv" | tr ',' ' '); do
    item="$(trim "$item")"
    if [[ -n "$item" ]] && is_valid_ipv4_cidr "$item"; then
      if [[ "${#wl4_arr[@]}" -eq 0 ]] || ! array_contains "$item" "${wl4_arr[@]}"; then
        wl4_arr+=("$item")
      fi
    fi
  done

  local wl6_arr=()
  for item in $(printf '%s' "$wl_v6_csv" | tr ',' ' '); do
    item="$(trim "$item")"
    if [[ -n "$item" ]] && is_valid_ipv6_cidr "$item"; then
      if [[ "${#wl6_arr[@]}" -eq 0 ]] || ! array_contains "$item" "${wl6_arr[@]}"; then
        wl6_arr+=("$item")
      fi
    fi
  done

  cat <<EOF
#!/usr/sbin/nft -f
# Managed by 3x-ui-portal scripts/honeypot-nft.sh
# Isolated host port-scan honeypot table; never touches other nftables tables or Docker rules.

add table ${NFT_TABLE_SPEC}
flush table ${NFT_TABLE_SPEC}

table ${NFT_TABLE_SPEC} {
    counter blocked_v4 {}
    counter blocked_v6 {}
EOF

  for p in "${bait_arr[@]}"; do
    printf '    counter bait_tcp_%s {}\n' "$p"
  done

  cat <<EOF

    set whitelist_v4 {
        type ipv4_addr
        flags interval
        auto-merge
EOF
  if [[ "${#wl4_arr[@]}" -gt 0 ]]; then
    printf '        elements = { %s }\n' "$(join_by ', ' "${wl4_arr[@]}")"
  fi
  cat <<EOF
    }

    set whitelist_v6 {
        type ipv6_addr
        flags interval
        auto-merge
EOF
  if [[ "${#wl6_arr[@]}" -gt 0 ]]; then
    printf '        elements = { %s }\n' "$(join_by ', ' "${wl6_arr[@]}")"
  fi
  cat <<EOF
    }

    set blacklist_v4 {
        type ipv4_addr
        flags dynamic, timeout
        counter
        size ${max_entries}
        timeout ${ban_timeout}
    }

    set blacklist_v6 {
        type ipv6_addr
        flags dynamic, timeout
        counter
        size ${max_entries}
        timeout ${ban_timeout}
    }

    chain input {
        type filter hook input priority -10; policy accept;

        # 1. Always accept loopback & established/related flows
        iifname "lo" accept
        ct state established,related accept

        # 2. Permanent IPv4 / IPv6 whitelists (SSH client IP, Cloudflare, custom)
        ip saddr @whitelist_v4 accept
        ip6 saddr @whitelist_v6 accept

        # 3. Unconditionally allow real SSH port(s) to prevent admin lockout
        tcp dport { $(join_by ', ' "${ssh_arr[@]}") } accept

        # 4. Silently drop already-blacklisted scanners and account dropped traffic
        ip saddr @blacklist_v4 counter name blocked_v4 drop
        ip6 saddr @blacklist_v6 counter name blocked_v6 drop

        # 5. Per-bait-port traps (strictly split by meta nfproto for inet table compatibility)
EOF

  for p in "${bait_arr[@]}"; do
    printf '        meta nfproto ipv4 tcp dport %s ct state new counter name bait_tcp_%s update @blacklist_v4 { ip saddr timeout %s } drop\n' "$p" "$p" "$ban_timeout"
    printf '        meta nfproto ipv6 tcp dport %s ct state new counter name bait_tcp_%s update @blacklist_v6 { ip6 saddr timeout %s } drop\n' "$p" "$p" "$ban_timeout"
  done

  cat <<'EOF'
    }
}
EOF
}

# ------------------------------------------------------------------------------
# Persistence: systemd service + export timer (fallback to cron)
# ------------------------------------------------------------------------------
install_script_copy() {
  local self_path
  self_path="$(cd "$(dirname "$0")" && pwd)/$(basename "$0")"
  if [[ "$self_path" != "$SCRIPT_INSTALL_PATH" ]]; then
    mkdir -p "$(dirname "$SCRIPT_INSTALL_PATH")"
    cp "$self_path" "$SCRIPT_INSTALL_PATH"
    chmod 0755 "$SCRIPT_INSTALL_PATH"
  fi
}

install_persistence() {
  local export_interval="$1"
  local use_systemd=0

  if [[ "${HONEYPOT_FORCE_CRON:-0}" == "1" ]]; then
    use_systemd=0
  elif [[ "${HONEYPOT_FORCE_SYSTEMD:-0}" == "1" ]]; then
    use_systemd=1
  elif command -v "${SYSTEMCTL_CMD%% *}" >/dev/null 2>&1 && [[ -d /run/systemd/system ]]; then
    use_systemd=1
  fi

  install_script_copy

  local nft_bin
  nft_bin="$(command -v "${NFT_CMD%% *}" 2>/dev/null || printf '/usr/sbin/nft')"

  if [[ "$use_systemd" -eq 1 ]]; then
    mkdir -p "$SYSTEMD_DIR"

    cat > "${SYSTEMD_DIR}/xui-honeypot.service" <<EOF
[Unit]
Description=3x-ui-portal Host nftables Port-Scan Honeypot
After=network-pre.target
Wants=network-pre.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=${nft_bin} -f ${NFT_FILE}
ExecReload=${nft_bin} -f ${NFT_FILE}
ExecStartPost=${SCRIPT_INSTALL_PATH} export

[Install]
WantedBy=multi-user.target
EOF

    cat > "${SYSTEMD_DIR}/xui-honeypot-export.service" <<EOF
[Unit]
Description=Export 3x-ui-portal nftables Honeypot Status JSON Snapshot

[Service]
Type=oneshot
ExecStart=${SCRIPT_INSTALL_PATH} export
EOF

    cat > "${SYSTEMD_DIR}/xui-honeypot-export.timer" <<EOF
[Unit]
Description=Periodic Export of 3x-ui-portal nftables Honeypot Status JSON

[Timer]
OnBootSec=1min
OnUnitActiveSec=${export_interval}s
AccuracySec=15s
Persistent=true

[Install]
WantedBy=timers.target
EOF

    run_shell_cmd "$SYSTEMCTL_CMD" daemon-reload
    run_shell_cmd "$SYSTEMCTL_CMD" enable xui-honeypot.service >/dev/null 2>&1 || true
    run_shell_cmd "$SYSTEMCTL_CMD" enable --now xui-honeypot-export.timer >/dev/null 2>&1 || true
    log_ok "已安装 systemd 持久化单元：xui-honeypot.service 与 xui-honeypot-export.timer（每 ${export_interval}s 导出）"
  else
    mkdir -p "$(dirname "$CRON_FILE")"
    local mins=$(( export_interval / 60 ))
    if [[ "$mins" -lt 1 ]]; then
      mins=1
    fi
    cat > "$CRON_FILE" <<EOF
SHELL=/bin/bash
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
@reboot root ${nft_bin} -f ${NFT_FILE} && ${SCRIPT_INSTALL_PATH} export >/dev/null 2>&1
*/${mins} * * * * root ${SCRIPT_INSTALL_PATH} export >/dev/null 2>&1
EOF
    chmod 0644 "$CRON_FILE"
    log_ok "未检测到 systemd，已自动回退安装 cron 持久化任务：${CRON_FILE}（每 ${mins} 分钟导出）"
  fi
}

# ------------------------------------------------------------------------------
# Subcommand: export (nft -j -> atomic read-only honeypot-status.json)
# ------------------------------------------------------------------------------
render_snapshot_with_python() {
  local host_name="$1"
  local ban_timeout_sec="$2"
  local max_entries="$3"
  local export_interval="$4"
  local cf_enabled="$5"

  local py_script
  py_script=$(cat <<'PYEOF'
import datetime
import json
import sys

host_name = sys.argv[1]
cfg_timeout_sec = int(sys.argv[2]) if sys.argv[2].isdigit() else 86400
cfg_max_entries = int(sys.argv[3]) if sys.argv[3].isdigit() else 65536
cfg_export_interval = int(sys.argv[4]) if sys.argv[4].isdigit() else 300
cf_enabled = sys.argv[5].lower() == "true"

SERVICE_MAP = {
    22: "SSH",
    23: "Telnet",
    80: "HTTP",
    443: "HTTPS",
    2053: "3x-ui",
    3306: "MySQL",
    3389: "RDP",
    5432: "PostgreSQL",
    6379: "Redis",
    8080: "HTTP-Alt",
    54321: "x-ui",
}

raw = sys.stdin.read().strip()
if not raw:
    sys.stderr.write("empty nft json input\n")
    sys.exit(1)

data = json.loads(raw)
items = data.get("nftables") or []

bait_ports = []
blocked_packets = 0
blocked_bytes = 0
whitelist_count = 0
ban_timeout_seconds = cfg_timeout_sec
max_entries = cfg_max_entries
banned_ips = []

def to_int(val, default=0):
    if val is None:
        return default
    try:
        return int(round(float(val)))
    except (ValueError, TypeError):
        return default

def parse_blacklist_elems(elems, family, default_timeout):
    out = []
    if not isinstance(elems, list):
        return out
    for item in elems:
        ip = ""
        timeout_s = default_timeout
        expires_s = 0
        hits = 0
        nbytes = 0
        if isinstance(item, str):
            ip = item
        elif isinstance(item, dict):
            elem = item.get("elem") if "elem" in item and isinstance(item["elem"], dict) else item
            val = elem.get("val")
            if isinstance(val, str):
                ip = val
            elif isinstance(val, dict) and "prefix" in val and isinstance(val["prefix"], dict):
                ip = f"{val['prefix'].get('addr', '')}/{val['prefix'].get('len', '')}"
            timeout_s = to_int(elem.get("timeout"), default_timeout)
            expires_s = to_int(elem.get("expires"), 0)
            counter = elem.get("counter")
            if isinstance(counter, dict):
                hits = max(0, to_int(counter.get("packets"), 0))
                nbytes = max(0, to_int(counter.get("bytes"), 0))
        if ip:
            out.append({
                "ip": ip,
                "family": family,
                "timeout_seconds": max(0, timeout_s),
                "expires_in_seconds": max(0, expires_s),
                "hits": hits,
                "bytes": nbytes,
            })
    return out

for obj in items:
    if not isinstance(obj, dict):
        continue
    if "counter" in obj and isinstance(obj["counter"], dict):
        c = obj["counter"]
        name = str(c.get("name", ""))
        pkts = max(0, to_int(c.get("packets"), 0))
        bts = max(0, to_int(c.get("bytes"), 0))
        if name.startswith("bait_tcp_"):
            port_str = name[len("bait_tcp_"):]
            if port_str.isdigit():
                port = int(port_str)
                bait_ports.append({
                    "port": port,
                    "proto": "tcp",
                    "service": SERVICE_MAP.get(port, f"TCP/{port}"),
                    "hits": pkts,
                    "bytes": bts,
                })
        elif name in ("blocked_v4", "blocked_v6"):
            blocked_packets += pkts
            blocked_bytes += bts
    elif "set" in obj and isinstance(obj["set"], dict):
        s = obj["set"]
        sname = str(s.get("name", ""))
        elems = s.get("elem") or []
        if sname in ("whitelist_v4", "whitelist_v6"):
            if isinstance(elems, list):
                whitelist_count += len(elems)
        elif sname == "blacklist_v4":
            if s.get("timeout") is not None:
                ban_timeout_seconds = max(0, to_int(s.get("timeout"), ban_timeout_seconds))
            if s.get("size") is not None:
                max_entries = max(0, to_int(s.get("size"), max_entries))
            banned_ips.extend(parse_blacklist_elems(elems, "ipv4", ban_timeout_seconds))
        elif sname == "blacklist_v6":
            t6 = to_int(s.get("timeout"), ban_timeout_seconds)
            if ban_timeout_seconds == 0 and t6 > 0:
                ban_timeout_seconds = t6
            banned_ips.extend(parse_blacklist_elems(elems, "ipv6", t6))

bait_ports.sort(key=lambda x: (-x["hits"], x["port"]))
dropped_packets_total = blocked_packets + sum(bp["hits"] for bp in bait_ports)
dropped_bytes_total = blocked_bytes + sum(bp["bytes"] for bp in bait_ports)

active_ban_count = len(banned_ips)
banned_ips.sort(key=lambda x: (-x["hits"], -x["expires_in_seconds"], x["ip"]))
banned_ips = banned_ips[:500]

generated_at = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")

snapshot = {
    "schema_version": 1,
    "enabled": True,
    "generated_at": generated_at,
    "host_hostname": host_name,
    "nft_table": "inet xui_honeypot",
    "ban_timeout_seconds": ban_timeout_seconds,
    "max_entries": max_entries,
    "export_interval_seconds": cfg_export_interval,
    "bait_ports": bait_ports,
    "whitelist_count": whitelist_count,
    "cf_whitelist_enabled": cf_enabled,
    "active_ban_count": active_ban_count,
    "dropped_packets_total": dropped_packets_total,
    "dropped_bytes_total": dropped_bytes_total,
    "banned_ips": banned_ips,
}

sys.stdout.write(json.dumps(snapshot, ensure_ascii=False, indent=2) + "\n")
PYEOF
)
  run_shell_cmd "$PYTHON_CMD" -c "$py_script" "$host_name" "$ban_timeout_sec" "$max_entries" "$export_interval" "$cf_enabled"
}

render_snapshot_with_jq() {
  local host_name="$1"
  local ban_timeout_sec="$2"
  local max_entries="$3"
  local export_interval="$4"
  local cf_enabled="$5"
  local generated_at
  generated_at="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"

  run_shell_cmd "$JQ_CMD" \
    --arg host_hostname "$host_name" \
    --arg generated_at "$generated_at" \
    --argjson cfg_timeout "$ban_timeout_sec" \
    --argjson cfg_max_entries "$max_entries" \
    --argjson cfg_export_interval "$export_interval" \
    --argjson cf_enabled "$cf_enabled" '
    def svc($p):
      if $p == 22 then "SSH"
      elif $p == 23 then "Telnet"
      elif $p == 80 then "HTTP"
      elif $p == 443 then "HTTPS"
      elif $p == 2053 then "3x-ui"
      elif $p == 3306 then "MySQL"
      elif $p == 3389 then "RDP"
      elif $p == 5432 then "PostgreSQL"
      elif $p == 6379 then "Redis"
      elif $p == 8080 then "HTTP-Alt"
      elif $p == 54321 then "x-ui"
      else "TCP/\($p)"
      end;
    def toint($d): if . == null then $d else (tonumber | round) end;
    def parse_bl($fam; $def_to):
      (.elem // []) | map(
        if type == "string" then
          {ip: ., family: $fam, timeout_seconds: $def_to, expires_in_seconds: 0, hits: 0, bytes: 0}
        elif type == "object" then
          (.elem // .) as $e |
          ($e.val | if type == "string" then . else "" end) as $ip |
          if $ip == "" then empty else {
            ip: $ip,
            family: $fam,
            timeout_seconds: (($e.timeout | toint($def_to)) | if . < 0 then 0 else . end),
            expires_in_seconds: (($e.expires | toint(0)) | if . < 0 then 0 else . end),
            hits: (($e.counter.packets? | toint(0)) | if . < 0 then 0 else . end),
            bytes: (($e.counter.bytes? | toint(0)) | if . < 0 then 0 else . end)
          } end
        else empty end
      );

    (.nftables // []) as $items |
    ([ $items[] | select(.counter?) | .counter | select(.name | startswith("bait_tcp_")) |
       ((.name | sub("^bait_tcp_"; "")) | tonumber) as $port |
       {
         port: $port,
         proto: "tcp",
         service: svc($port),
         hits: ((.packets | toint(0)) | if . < 0 then 0 else . end),
         bytes: ((.bytes | toint(0)) | if . < 0 then 0 else . end)
       }
    ] | sort_by([-(.hits), .port])) as $bait_ports |

    ([ $items[] | select(.counter?) | .counter | select(.name == "blocked_v4" or .name == "blocked_v6") ]) as $blocked |
    (($blocked | map(.packets | toint(0)) | add) // 0) as $blocked_pkts |
    (($blocked | map(.bytes | toint(0)) | add) // 0) as $blocked_bytes |

    ([ $items[] | select(.set?) | .set | select(.name == "whitelist_v4" or .name == "whitelist_v6") | (.elem // []) | length ] | add // 0) as $wl_count |

    ([ $items[] | select(.set?) | .set | select(.name == "blacklist_v4") ][0] // {}) as $bl4 |
    ([ $items[] | select(.set?) | .set | select(.name == "blacklist_v6") ][0] // {}) as $bl6 |

    (($bl4.timeout | toint($cfg_timeout)) | if . < 0 then 0 else . end) as $ban_to |
    (($bl4.size | toint($cfg_max_entries)) | if . < 0 then 0 else . end) as $max_ent |

    (($bl4 | parse_bl("ipv4"; $ban_to)) + ($bl6 | parse_bl("ipv6"; ($bl6.timeout | toint($ban_to))))) as $all_banned |
    ($all_banned | sort_by([-(.hits), -(.expires_in_seconds), .ip]) | .[0:500]) as $top_banned |

    {
      schema_version: 1,
      enabled: true,
      generated_at: $generated_at,
      host_hostname: $host_hostname,
      nft_table: "inet xui_honeypot",
      ban_timeout_seconds: $ban_to,
      max_entries: $max_ent,
      export_interval_seconds: $cfg_export_interval,
      bait_ports: $bait_ports,
      whitelist_count: $wl_count,
      cf_whitelist_enabled: $cf_enabled,
      active_ban_count: ($all_banned | length),
      dropped_packets_total: ($blocked_pkts + (($bait_ports | map(.hits) | add) // 0)),
      dropped_bytes_total: ($blocked_bytes + (($bait_ports | map(.bytes) | add) // 0)),
      banned_ips: $top_banned
    }
  '
}

cmd_export() {
  local override_status_file=""
  local quiet=0

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --status-file)
        override_status_file="${2:-}"
        shift 2
        ;;
      --quiet|-q)
        quiet=1
        shift
        ;;
      *)
        log_err "export 未知参数：$1"
        exit 1
        ;;
    esac
  done

  load_config_if_exists

  local target_file="$override_status_file"
  if [[ -z "$target_file" && -n "$CFG_STATUS_FILE" ]]; then
    target_file="$CFG_STATUS_FILE"
  fi
  if [[ -z "$target_file" ]]; then
    local discovered_mode=""
    IFS=$'\t' read -r target_file discovered_mode <<< "$(discover_status_file_path "")"
  fi

  local nft_json=""
  if ! nft_json="$(run_shell_cmd "$NFT_CMD" -j list table "${NFT_TABLE_FAMILY}" "${NFT_TABLE_NAME}" 2>/dev/null)"; then
    log_err "无法读取 nftables 表 ${NFT_TABLE_SPEC}（请确认已执行 setup 且具备 nft 权限）。"
    exit 1
  fi

  local host_name="${HONEYPOT_HOSTNAME:-}"
  if [[ -z "$host_name" ]]; then
    host_name="$(hostname 2>/dev/null || printf 'unknown-host')"
  fi

  local cf_bool="false"
  if [[ "$(to_lower "${CFG_CF_WHITELIST_ENABLED:-false}")" == "true" ]]; then
    cf_bool="true"
  fi

  local rendered=""
  if [[ "${HONEYPOT_PREFER_JQ:-0}" != "1" ]] && command -v "${PYTHON_CMD%% *}" >/dev/null 2>&1; then
    rendered="$(printf '%s' "$nft_json" | render_snapshot_with_python "$host_name" "${CFG_BAN_TIMEOUT_SECONDS:-86400}" "${CFG_MAX_ENTRIES:-65536}" "${CFG_EXPORT_INTERVAL:-300}" "$cf_bool")"
  elif command -v "${JQ_CMD%% *}" >/dev/null 2>&1; then
    rendered="$(printf '%s' "$nft_json" | render_snapshot_with_jq "$host_name" "${CFG_BAN_TIMEOUT_SECONDS:-86400}" "${CFG_MAX_ENTRIES:-65536}" "${CFG_EXPORT_INTERVAL:-300}" "$cf_bool")"
  else
    log_err "导出快照需要 python3 或 jq，当前宿主机两者均未安装。"
    exit 1
  fi

  mkdir -p "$(dirname "$target_file")"
  local tmp_file="${target_file}.tmp.$$"
  printf '%s\n' "$rendered" > "$tmp_file"
  chmod 0644 "$tmp_file"
  mv -f "$tmp_file" "$target_file"

  if [[ "$quiet" -eq 0 ]]; then
    log_ok "已原子导出蜜罐只读快照：${target_file}"
  fi
}

# ------------------------------------------------------------------------------
# Subcommand: status
# ------------------------------------------------------------------------------
cmd_status() {
  load_config_if_exists

  local nft_json=""
  if ! nft_json="$(run_shell_cmd "$NFT_CMD" -j list table "${NFT_TABLE_FAMILY}" "${NFT_TABLE_NAME}" 2>/dev/null)"; then
    log_warn "nftables 表 ${NFT_TABLE_SPEC} 当前不存在（蜜罐未启用）。"
    printf '请运行：sudo bash %s setup\n' "$0"
    exit 1
  fi

  local host_name="${HONEYPOT_HOSTNAME:-$(hostname 2>/dev/null || printf 'unknown-host')}"
  local cf_bool="false"
  [[ "$(to_lower "${CFG_CF_WHITELIST_ENABLED:-false}")" == "true" ]] && cf_bool="true"

  local rendered=""
  if [[ "${HONEYPOT_PREFER_JQ:-0}" != "1" ]] && command -v "${PYTHON_CMD%% *}" >/dev/null 2>&1; then
    rendered="$(printf '%s' "$nft_json" | render_snapshot_with_python "$host_name" "${CFG_BAN_TIMEOUT_SECONDS:-86400}" "${CFG_MAX_ENTRIES:-65536}" "${CFG_EXPORT_INTERVAL:-300}" "$cf_bool")"
  elif command -v "${JQ_CMD%% *}" >/dev/null 2>&1; then
    rendered="$(printf '%s' "$nft_json" | render_snapshot_with_jq "$host_name" "${CFG_BAN_TIMEOUT_SECONDS:-86400}" "${CFG_MAX_ENTRIES:-65536}" "${CFG_EXPORT_INTERVAL:-300}" "$cf_bool")"
  else
    log_err "status 子命令需要 python3 或 jq。"
    exit 1
  fi

  if command -v "${PYTHON_CMD%% *}" >/dev/null 2>&1; then
    local py_status
    py_status=$(cat <<'PYEOF'
import json
import sys

snap = json.load(sys.stdin)
status_file = sys.argv[1]

print("\n=== 3x-ui-portal 宿主机 nftables 端口扫描蜜罐状态 ===")
print(f"  规则表          : {snap['nft_table']}")
print(f"  宿主机          : {snap['host_hostname']}")
print(f"  封禁时长 / 上限 : {snap['ban_timeout_seconds']}s / {snap['max_entries']} 条")
print(f"  白名单条目数    : {snap['whitelist_count']} (Cloudflare 白名单: {'已启用' if snap['cf_whitelist_enabled'] else '未启用'})")
print(f"  当前封禁 IP 数  : {snap['active_ban_count']}")
print(f"  累计丢弃包 / 流 : {snap['dropped_packets_total']} packets / {snap['dropped_bytes_total']} bytes")
if status_file:
    print(f"  快照文件路径    : {status_file}")

print("\n[诱饵端口命中统计]")
if not snap["bait_ports"]:
    print("  （无诱饵端口）")
else:
    print(f"  {'端口':<8} {'服务':<10} {'命中次数':<12} {'丢弃字节'}")
    for bp in snap["bait_ports"]:
        print(f"  {bp['port']:<8} {bp['service']:<10} {bp['hits']:<12} {bp['bytes']}")

print("\n[Top 封禁扫描源 IP (前 20)]")
if not snap["banned_ips"]:
    print("  （当前黑名单为空）")
else:
    print(f"  {'#':<4} {'来源 IP':<40} {'协议族':<7} {'命中':<8} {'剩余(s)'}")
    for idx, item in enumerate(snap["banned_ips"][:20], 1):
        print(f"  {idx:<4} {item['ip']:<40} {item['family']:<7} {item['hits']:<8} {item['expires_in_seconds']}")
print("")
PYEOF
)
    printf '%s' "$rendered" | run_shell_cmd "$PYTHON_CMD" -c "$py_status" "${CFG_STATUS_FILE:-}"
  else
    printf '%s\n' "$rendered"
  fi
}

# ------------------------------------------------------------------------------
# Subcommand: unban <ip>
# ------------------------------------------------------------------------------
cmd_unban() {
  local ip="${1:-}"
  if [[ -z "$ip" ]]; then
    log_err "用法：$(basename "$0") unban <ip>"
    exit 1
  fi
  require_root

  local set_name=""
  if is_valid_ipv4 "$ip"; then
    set_name="blacklist_v4"
  elif is_valid_ipv6 "$ip"; then
    set_name="blacklist_v6"
  else
    log_err "无效的 IP 地址：${ip}"
    exit 1
  fi

  if ! run_shell_cmd "$NFT_CMD" delete element "${NFT_TABLE_FAMILY}" "${NFT_TABLE_NAME}" "$set_name" "{ ${ip} }"; then
    log_err "从 ${set_name} 解封 ${ip} 失败（该 IP 可能已过期或不在黑名单中）。"
    exit 1
  fi
  log_ok "已从 ${NFT_TABLE_SPEC} ${set_name} 解封：${ip}"
  cmd_export --quiet || log_warn "刷新只读快照失败，请稍后手动执行 export。"
}

# ------------------------------------------------------------------------------
# Subcommand: allow <ip/cidr>
# ------------------------------------------------------------------------------
cmd_allow() {
  local entry="${1:-}"
  if [[ -z "$entry" ]]; then
    log_err "用法：$(basename "$0") allow <ip/cidr>"
    exit 1
  fi
  require_root

  local fam
  fam="$(ip_family "$entry")"
  if [[ "$fam" == "invalid" ]]; then
    log_err "无效的 IP 或 CIDR：${entry}"
    exit 1
  fi

  local wl_set="whitelist_${fam}"
  local bl_set="blacklist_${fam}"

  # Live nftables update: add to whitelist and remove from blacklist (if single IP)
  if ! run_shell_cmd "$NFT_CMD" add element "${NFT_TABLE_FAMILY}" "${NFT_TABLE_NAME}" "$wl_set" "{ ${entry} }"; then
    log_err "向 ${wl_set} 添加白名单 ${entry} 失败。"
    exit 1
  fi

  if [[ "$entry" != */* ]]; then
    run_shell_cmd "$NFT_CMD" delete element "${NFT_TABLE_FAMILY}" "${NFT_TABLE_NAME}" "$bl_set" "{ ${entry} }" >/dev/null 2>&1 || true
  fi

  # Persist to conf & regenerate nft ruleset if config exists
  load_config_if_exists
  if [[ -r "$CONF_FILE" ]]; then
    local updated_custom="$CFG_CUSTOM_WHITELIST"
    if [[ ",${updated_custom}," != *",${entry},"* ]]; then
      if [[ -z "$updated_custom" ]]; then
        updated_custom="$entry"
      else
        updated_custom="${updated_custom},${entry}"
      fi
    fi

    write_config_file \
      "$CFG_BAIT_PORTS" \
      "$CFG_REAL_SSH_PORTS" \
      "$CFG_BAN_TIMEOUT" \
      "$CFG_BAN_TIMEOUT_SECONDS" \
      "$CFG_MAX_ENTRIES" \
      "$CFG_EXPORT_INTERVAL" \
      "$CFG_CF_WHITELIST_ENABLED" \
      "$updated_custom" \
      "$CFG_STATUS_FILE" \
      "$CFG_STATUS_MODE"

    # Rebuild persisted .nft file so reboot keeps the new whitelist entry
    local wl4_list=() wl6_list=()
    local item
    for item in $(printf '%s' "$updated_custom" | tr ',' ' '); do
      local f
      f="$(ip_family "$item")"
      if [[ "$f" == "v4" ]]; then
        wl4_list+=("$item")
      elif [[ "$f" == "v6" ]]; then
        wl6_list+=("$item")
      fi
    done

    if [[ "$(to_lower "${CFG_CF_WHITELIST_ENABLED:-false}")" == "true" ]]; then
      local cf_ip
      while IFS= read -r cf_ip; do
        [[ -n "$cf_ip" ]] && wl4_list+=("$cf_ip")
      done < <(fetch_cloudflare_ips v4)
      while IFS= read -r cf_ip; do
        [[ -n "$cf_ip" ]] && wl6_list+=("$cf_ip")
      done < <(fetch_cloudflare_ips v6)
    fi

    local tmp_nft="${NFT_FILE}.tmp.$$"
    mkdir -p "$(dirname "$NFT_FILE")"
    generate_nft_ruleset \
      "$CFG_BAIT_PORTS" \
      "$CFG_REAL_SSH_PORTS" \
      "$CFG_BAN_TIMEOUT" \
      "$CFG_MAX_ENTRIES" \
      "$(join_by ',' "${wl4_list[@]+"${wl4_list[@]}"}")" \
      "$(join_by ',' "${wl6_list[@]+"${wl6_list[@]}"}")" > "$tmp_nft"

    if run_shell_cmd "$NFT_CMD" -c -f "$tmp_nft" >/dev/null 2>&1; then
      chmod 0644 "$tmp_nft"
      mv -f "$tmp_nft" "$NFT_FILE"
    else
      rm -f "$tmp_nft"
      log_warn "持久化规则校验未通过，仅实时白名单已生效；请检查 ${NFT_FILE}。"
    fi
  fi

  log_ok "已将 ${entry} 加入永久白名单（并从黑名单移除）"
  cmd_export --quiet || log_warn "刷新只读快照失败，请稍后手动执行 export。"
}

# ------------------------------------------------------------------------------
# Subcommand: uninstall (cleanly removes ONLY table inet xui_honeypot & own files)
# ------------------------------------------------------------------------------
cmd_uninstall() {
  local assume_yes=0
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --yes|-y|--non-interactive)
        assume_yes=1
        shift
        ;;
      *)
        log_err "uninstall 未知参数：$1"
        exit 1
        ;;
    esac
  done

  require_root
  load_config_if_exists

  if [[ "$assume_yes" -eq 0 && -t 0 ]]; then
    printf '\n即将卸载 3x-ui-portal 宿主机端口扫描蜜罐：\n'
    printf '  - 仅删除 nftables 独立表: %s（绝不触碰其他表或 Docker 防火墙规则）\n' "$NFT_TABLE_SPEC"
    printf '  - 停用并移除: xui-honeypot.service / xui-honeypot-export.timer / cron\n'
    printf '  - 删除配置与规则文件: %s, %s\n' "$NFT_FILE" "$CONF_FILE"
    if [[ -n "$CFG_STATUS_FILE" ]]; then
      printf '  - 删除只读快照文件: %s\n' "$CFG_STATUS_FILE"
    fi
    local ans=""
    read -r -p "确认完整回滚卸载？[y/N]: " ans
    case "$(to_lower "$ans")" in
      y|yes) ;;
      *)
        log_info "已取消卸载。"
        return 0
        ;;
    esac
  fi

  # 1. Remove ONLY table inet xui_honeypot if it exists (never flush ruleset!)
  if run_shell_cmd "$NFT_CMD" list table "${NFT_TABLE_FAMILY}" "${NFT_TABLE_NAME}" >/dev/null 2>&1; then
    run_shell_cmd "$NFT_CMD" delete table "${NFT_TABLE_FAMILY}" "${NFT_TABLE_NAME}"
    log_ok "已删除 nftables 表：${NFT_TABLE_SPEC}"
  else
    log_info "nftables 表 ${NFT_TABLE_SPEC} 当前不存在，跳过删除。"
  fi

  # 2. Stop & remove systemd units if present
  if command -v "${SYSTEMCTL_CMD%% *}" >/dev/null 2>&1; then
    run_shell_cmd "$SYSTEMCTL_CMD" disable --now xui-honeypot-export.timer >/dev/null 2>&1 || true
    run_shell_cmd "$SYSTEMCTL_CMD" stop xui-honeypot-export.service >/dev/null 2>&1 || true
    run_shell_cmd "$SYSTEMCTL_CMD" disable --now xui-honeypot.service >/dev/null 2>&1 || true
  fi
  rm -f \
    "${SYSTEMD_DIR}/xui-honeypot.service" \
    "${SYSTEMD_DIR}/xui-honeypot-export.service" \
    "${SYSTEMD_DIR}/xui-honeypot-export.timer"
  if command -v "${SYSTEMCTL_CMD%% *}" >/dev/null 2>&1 && [[ -d /run/systemd/system ]]; then
    run_shell_cmd "$SYSTEMCTL_CMD" daemon-reload >/dev/null 2>&1 || true
  fi

  # 3. Remove cron & config/ruleset files
  rm -f "$CRON_FILE" "$NFT_FILE" "$CONF_FILE"

  # Remove installed copy if distinct from running script
  local self_path
  self_path="$(cd "$(dirname "$0")" && pwd)/$(basename "$0")"
  if [[ "$self_path" != "$SCRIPT_INSTALL_PATH" && -f "$SCRIPT_INSTALL_PATH" ]]; then
    rm -f "$SCRIPT_INSTALL_PATH"
  fi

  # 4. Remove exported status JSON so Portal transitions cleanly to not_configured
  if [[ -n "$CFG_STATUS_FILE" && "$(basename "$CFG_STATUS_FILE")" == "honeypot-status.json" && -f "$CFG_STATUS_FILE" ]]; then
    rm -f "$CFG_STATUS_FILE"
    log_ok "已移除只读快照文件：${CFG_STATUS_FILE}"
  fi

  log_ok "蜜罐已完整卸载并安全回滚（原有防火墙规则与 Docker 规则未受任何影响）。"
}

# ------------------------------------------------------------------------------
# Subcommand: setup (interactive wizard + --dry-run + --non-interactive)
# ------------------------------------------------------------------------------
cmd_setup() {
  local dry_run=0
  local non_interactive=0
  local explicit_ports=""
  local ban_timeout="$DEFAULT_BAN_TIMEOUT"
  local custom_wl_arg=""
  local cf_wl_opt=""
  local allow_443_cf_only=0
  local explicit_status_file=""
  local export_interval="$DEFAULT_EXPORT_INTERVAL"
  local max_entries="$DEFAULT_MAX_ENTRIES"
  local skip_persistence=0

  while [[ $# -gt 0 ]]; do
    case "$1" in
      --dry-run)
        dry_run=1
        shift
        ;;
      --non-interactive)
        non_interactive=1
        shift
        ;;
      --ports)
        explicit_ports="${2:-}"
        shift 2
        ;;
      --timeout)
        ban_timeout="${2:-}"
        shift 2
        ;;
      --whitelist)
        custom_wl_arg="${2:-}"
        shift 2
        ;;
      --cf-whitelist)
        cf_wl_opt="true"
        shift
        ;;
      --no-cf-whitelist)
        cf_wl_opt="false"
        shift
        ;;
      --allow-443-cf-only)
        allow_443_cf_only=1
        shift
        ;;
      --status-file)
        explicit_status_file="${2:-}"
        shift 2
        ;;
      --export-interval)
        export_interval="${2:-}"
        shift 2
        ;;
      --max-entries)
        max_entries="${2:-}"
        shift 2
        ;;
      --skip-persistence)
        skip_persistence=1
        shift
        ;;
      -h|--help)
        print_usage
        return 0
        ;;
      *)
        log_err "setup 未知参数：$1"
        exit 1
        ;;
    esac
  done

  if [[ "$dry_run" -eq 0 ]]; then
    require_root
  fi

  # Validate timeout & numeric parameters
  local norm_timeout ban_timeout_sec
  if ! norm_timeout="$(normalize_nft_timeout "$ban_timeout")"; then
    log_err "无效的封禁时长格式：${ban_timeout}（支持如 1h、24h、7d、3600s）"
    exit 1
  fi
  ban_timeout="$norm_timeout"
  ban_timeout_sec="$(parse_timeout_to_seconds "$ban_timeout")"

  if [[ ! "$export_interval" =~ ^[0-9]+$ || "$export_interval" -lt 30 ]]; then
    log_err "导出周期必须为 >= 30 的整数秒：${export_interval}"
    exit 1
  fi
  if [[ ! "$max_entries" =~ ^[0-9]+$ || "$max_entries" -lt 100 ]]; then
    log_err "黑名单容量上限必须为 >= 100 的整数：${max_entries}"
    exit 1
  fi

  # Step 1: Pre-flight host port safety detection
  detect_host_ports
  print_detection_report

  # Build recommended default bait ports
  local recommended_ports=()
  local p status reason
  for p in "${CANDIDATE_PORTS[@]}"; do
    IFS=$'\t' read -r status reason <<< "$(classify_candidate_port "$p")"
    if [[ "$status" == "RECOMMENDED" ]]; then
      recommended_ports+=("$p")
    fi
  done

  # Step 2: Select Cloudflare whitelist, ban timeout, custom whitelist & bait ports
  local cf_enabled="false"
  if [[ -n "$cf_wl_opt" ]]; then
    cf_enabled="$cf_wl_opt"
  elif [[ "$non_interactive" -eq 0 && "$dry_run" -eq 0 && -t 0 ]]; then
    local ans=""
    read -r -p "是否启用 Cloudflare 官方 IPv4/IPv6 回源段白名单？[y/N]: " ans
    case "$(to_lower "$ans")" in
      y|yes) cf_enabled="true" ;;
      *)     cf_enabled="false" ;;
    esac
  fi

  if [[ "$non_interactive" -eq 0 && "$dry_run" -eq 0 && -t 0 ]]; then
    printf '\n请选择扫描触发后的自动封禁时长：\n'
    printf '  1) 1h\n  2) 24h（默认推荐）\n  3) 7d\n'
    local t_choice=""
    read -r -p "输入序号或自定义时长 [默认 2]: " t_choice
    case "$(trim "$t_choice")" in
      ""|2) ban_timeout="24h" ;;
      1)    ban_timeout="1h" ;;
      3)    ban_timeout="7d" ;;
      *)
        if norm_timeout="$(normalize_nft_timeout "$t_choice")"; then
          ban_timeout="$norm_timeout"
        else
          log_warn "无效时长 '${t_choice}'，保持默认 ${ban_timeout}"
        fi
        ;;
    esac
    ban_timeout_sec="$(parse_timeout_to_seconds "$ban_timeout")"
  fi

  # Select bait ports
  local selected_ports=()
  if [[ -n "$explicit_ports" ]]; then
    local raw_p
    for raw_p in $(printf '%s' "$explicit_ports" | tr ',;' '  '); do
      raw_p="$(trim "$raw_p")"
      [[ -n "$raw_p" ]] || continue
      if ! is_valid_port "$raw_p"; then
        log_warn "忽略无效端口：${raw_p}"
        continue
      fi
      # Anti-lockout iron law: NEVER allow real SSH port or listening port 22
      if is_real_ssh_port "$raw_p"; then
        log_warn "安全拦截：端口 ${raw_p} 为宿主机真实 SSH 端口，已强制跳过！"
        continue
      fi
      if [[ "$raw_p" == "22" ]] && is_port_listening "22"; then
        log_warn "安全拦截：端口 22 当前正在监听，已强制跳过以防锁死！"
        continue
      fi
      if [[ "$raw_p" == "443" ]]; then
        if [[ "$allow_443_cf_only" -ne 1 || "$cf_enabled" != "true" ]]; then
          log_warn "安全跳过 443：必须同时确认 --allow-443-cf-only 且启用 --cf-whitelist 才允许将 443 纳入蜜罐！"
          continue
        fi
      fi
      if [[ "${#selected_ports[@]}" -eq 0 ]] || ! array_contains "$raw_p" "${selected_ports[@]}"; then
        selected_ports+=("$raw_p")
      fi
    done
  elif [[ "$non_interactive" -eq 0 && "$dry_run" -eq 0 && -t 0 ]]; then
    printf '\n请逐项确认要加入蜜罐的诱饵端口：\n'
    for p in "${CANDIDATE_PORTS[@]}"; do
      IFS=$'\t' read -r status reason <<< "$(classify_candidate_port "$p")"
      local svc
      svc="$(port_service_name "$p")"
      case "$status" in
        FORBIDDEN)
          log_warn "端口 ${p} (${svc})：${reason}"
          ;;
        RECOMMENDED)
          local ans=""
          read -r -p "  加入诱饵端口 ${p} (${svc})？[Y/n]: " ans
          case "$(to_lower "${ans:-y}")" in
            y|yes) selected_ports+=("$p") ;;
          esac
          ;;
        SKIP_IN_USE)
          log_warn "端口 ${p} (${svc})：${reason}（默认跳过）"
          local ans=""
          read -r -p "  仍要强制加入端口 ${p} 吗？（极不推荐）[y/N]: " ans
          case "$(to_lower "$ans")" in
            y|yes) selected_ports+=("$p") ;;
          esac
          ;;
        SKIP_443)
          log_warn "端口 443 (HTTPS)：${reason}"
          if [[ "$cf_enabled" == "true" ]]; then
            local ans=""
            read -r -p "  确认本机 443 仅给 Cloudflare 回源，将非 CF 访问 443 纳入蜜罐拦截？[y/N]: " ans
            case "$(to_lower "$ans")" in
              y|yes) selected_ports+=("443") ;;
            esac
          else
            log_info "  未启用 Cloudflare 白名单，自动跳过 443 端口。"
          fi
          ;;
      esac
    done

    local extra_ports=""
    read -r -p "可选：输入其他自定义 TCP 诱饵端口（逗号分隔，留空跳过）: " extra_ports
    if [[ -n "$extra_ports" ]]; then
      local ep
      for ep in $(printf '%s' "$extra_ports" | tr ',;' '  '); do
        ep="$(trim "$ep")"
        [[ -n "$ep" ]] || continue
        if ! is_valid_port "$ep"; then
          log_warn "忽略无效端口：${ep}"
          continue
        fi
        if is_real_ssh_port "$ep" || { [[ "$ep" == "22" ]] && is_port_listening "22"; }; then
          log_warn "安全拦截：端口 ${ep} 为真实 SSH 端口或 22 正在监听，已强制跳过！"
          continue
        fi
        if is_port_listening "$ep"; then
          log_warn "警告：自定义端口 ${ep} 当前已有进程监听 ($(get_listening_proc "$ep" || printf 'unknown'))，已跳过。"
          continue
        fi
        if [[ "${#selected_ports[@]}" -eq 0 ]] || ! array_contains "$ep" "${selected_ports[@]}"; then
          selected_ports+=("$ep")
        fi
      done
    fi
  else
    # Non-interactive or dry-run default: use all safely recommended ports
    if [[ "${#recommended_ports[@]}" -gt 0 ]]; then
      selected_ports=("${recommended_ports[@]}")
    fi
    if [[ "$allow_443_cf_only" -eq 1 && "$cf_enabled" == "true" ]]; then
      if [[ "${#selected_ports[@]}" -eq 0 ]] || ! array_contains "443" "${selected_ports[@]}"; then
        selected_ports+=("443")
      fi
    fi
  fi

  if [[ "${#selected_ports[@]}" -eq 0 ]]; then
    log_err "未选中任何安全的诱饵端口，已终止配置。"
    exit 1
  fi

  # Step 3: Build Whitelist (current SSH client IP + custom + optional Cloudflare)
  local custom_wl_items=()
  local wl_v4=()
  local wl_v6=()

  local ssh_client_ip=""
  if ssh_client_ip="$(detect_ssh_client_ip 2>/dev/null)"; then
    log_ok "自动将当前 SSH 客户端来源 IP 加入白名单：${ssh_client_ip}"
    custom_wl_items+=("$ssh_client_ip")
  fi

  if [[ "$non_interactive" -eq 0 && "$dry_run" -eq 0 && -t 0 && -z "$custom_wl_arg" ]]; then
    read -r -p "可选：输入自定义永久白名单 IP/CIDR（逗号分隔，如公司出口 IP，留空跳过）: " custom_wl_arg
  fi

  if [[ -n "$custom_wl_arg" ]]; then
    local w
    for w in $(printf '%s' "$custom_wl_arg" | tr ',;' '  '); do
      w="$(trim "$w")"
      [[ -n "$w" ]] || continue
      if [[ "$(ip_family "$w")" == "invalid" ]]; then
        log_warn "忽略无效白名单条目：${w}"
        continue
      fi
      if [[ "${#custom_wl_items[@]}" -eq 0 ]] || ! array_contains "$w" "${custom_wl_items[@]}"; then
        custom_wl_items+=("$w")
      fi
    done
  fi

  local item fam
  for item in "${custom_wl_items[@]+"${custom_wl_items[@]}"}"; do
    fam="$(ip_family "$item")"
    if [[ "$fam" == "v4" ]]; then
      wl_v4+=("$item")
    elif [[ "$fam" == "v6" ]]; then
      wl_v6+=("$item")
    fi
  done

  if [[ "$cf_enabled" == "true" ]]; then
    log_info "正在获取 Cloudflare 官方 IPv4/IPv6 回源段..."
    local cf_v4_cnt=0 cf_v6_cnt=0 cf_ip
    while IFS= read -r cf_ip; do
      [[ -n "$cf_ip" ]] || continue
      wl_v4+=("$cf_ip")
      cf_v4_cnt=$((cf_v4_cnt + 1))
    done < <(fetch_cloudflare_ips v4)
    while IFS= read -r cf_ip; do
      [[ -n "$cf_ip" ]] || continue
      wl_v6+=("$cf_ip")
      cf_v6_cnt=$((cf_v6_cnt + 1))
    done < <(fetch_cloudflare_ips v6)
    if [[ "$cf_v4_cnt" -eq 0 && "$cf_v6_cnt" -eq 0 ]]; then
      log_warn "未能获取到 Cloudflare 回源 IP 段（网络不可达或 mock 为空）。"
      # If 443 was selected solely under CF-origin-only guarantee, remove 443 for safety!
      if array_contains "443" "${selected_ports[@]}"; then
        log_warn "因 Cloudflare 白名单为空，为防止误封已自动从诱饵端口中移除 443！"
        local filtered_ports=()
        for p in "${selected_ports[@]}"; do
          [[ "$p" != "443" ]] && filtered_ports+=("$p")
        done
        selected_ports=("${filtered_ports[@]+"${filtered_ports[@]}"}")
      fi
    else
      log_ok "已加载 Cloudflare 回源段：IPv4 ${cf_v4_cnt} 段，IPv6 ${cf_v6_cnt} 段"
    fi
  fi

  if [[ "${#selected_ports[@]}" -eq 0 ]]; then
    log_err "安全过滤后无剩余诱饵端口，已终止。"
    exit 1
  fi

  # Step 4: Auto-discover Portal status JSON path
  local status_file="" status_mode=""
  IFS=$'\t' read -r status_file status_mode <<< "$(discover_status_file_path "$explicit_status_file")"
  log_info "Portal 只读快照目标路径：${status_file}（发现模式：${status_mode}）"

  local bait_csv ssh_csv custom_wl_csv wl4_csv wl6_csv
  bait_csv="$(join_by ',' "${selected_ports[@]}")"
  ssh_csv="$(join_by ',' "${REAL_SSH_PORTS[@]}")"
  custom_wl_csv="$(join_by ',' "${custom_wl_items[@]+"${custom_wl_items[@]}"}")"
  wl4_csv="$(join_by ',' "${wl_v4[@]+"${wl_v4[@]}"}")"
  wl6_csv="$(join_by ',' "${wl_v6[@]+"${wl_v6[@]}"}")"

  local ruleset
  ruleset="$(generate_nft_ruleset "$bait_csv" "$ssh_csv" "$ban_timeout" "$max_entries" "$wl4_csv" "$wl6_csv")"

  if [[ "$dry_run" -eq 1 ]]; then
    printf '\n%s=== [DRY-RUN] nftables 规则预览 (%s) ===%s\n' "$C_CYAN" "$NFT_FILE" "$C_RESET"
    printf '%s\n' "$ruleset"
    printf '%s=== [DRY-RUN] 配置摘要 ===%s\n' "$C_CYAN" "$C_RESET"
    printf '  诱饵端口      : %s\n' "$bait_csv"
    printf '  放行 SSH 端口 : %s\n' "$ssh_csv"
    printf '  封禁时长      : %s (%ss)\n' "$ban_timeout" "$ban_timeout_sec"
    printf '  CF 白名单     : %s\n' "$cf_enabled"
    printf '  快照路径      : %s (%s)\n' "$status_file" "$status_mode"
    printf '  Dry-run 模式未修改系统防火墙、配置文件或持久化服务。\n\n'
    return 0
  fi

  # Step 5: Write ruleset to temp file, validate with `nft -c -f`, then atomically apply with `nft -f`
  mkdir -p "$(dirname "$NFT_FILE")"
  local tmp_nft="${NFT_FILE}.tmp.$$"
  printf '%s\n' "$ruleset" > "$tmp_nft"
  chmod 0644 "$tmp_nft"

  log_info "正在执行 nftables 语法预校验 (nft -c -f)..."
  if ! run_shell_cmd "$NFT_CMD" -c -f "$tmp_nft"; then
    rm -f "$tmp_nft"
    log_err "nftables 规则语法校验失败，未对系统防火墙做任何修改！"
    exit 1
  fi
  mv -f "$tmp_nft" "$NFT_FILE"

  log_info "正在加载隔离表 ${NFT_TABLE_SPEC} (nft -f)..."
  if ! run_shell_cmd "$NFT_CMD" -f "$NFT_FILE"; then
    log_err "加载 nftables 规则失败！"
    exit 1
  fi
  log_ok "nftables 蜜罐规则已生效：${NFT_FILE}"

  # Persist configuration
  write_config_file \
    "$bait_csv" \
    "$ssh_csv" \
    "$ban_timeout" \
    "$ban_timeout_sec" \
    "$max_entries" \
    "$export_interval" \
    "$cf_enabled" \
    "$custom_wl_csv" \
    "$status_file" \
    "$status_mode"

  # Step 6: Install systemd or cron persistence
  if [[ "$skip_persistence" -eq 0 ]]; then
    install_persistence "$export_interval"
  fi

  # Step 7: Immediately export initial read-only JSON snapshot
  cmd_export --status-file "$status_file"

  printf '\n%s============================================================%s\n' "$C_GREEN" "$C_RESET"
  printf '%s  3x-ui-portal 宿主机 nftables 端口扫描蜜罐已启用！%s\n' "$C_GREEN" "$C_RESET"
  printf '%s============================================================%s\n' "$C_GREEN" "$C_RESET"
  printf '  诱饵端口      : %s\n' "$bait_csv"
  printf '  放行 SSH 端口 : %s\n' "$ssh_csv"
  printf '  封禁时长      : %s (上限 %s 条)\n' "$ban_timeout" "$max_entries"
  printf '  快照路径      : %s\n' "$status_file"
  printf '  查看状态      : sudo bash %s status\n' "$0"
  printf '  一键解封      : sudo bash %s unban <ip>\n' "$0"
  printf '  一键回滚卸载  : sudo bash %s uninstall\n' "$0"

  if [[ "$status_mode" == "fallback" ]]; then
    cat <<EOF

  [提示] 未自动探测到正在运行的 3x-ui-portal 容器或 /var/lib/3x-ui-portal 目录。
  若 3x-ui-portal 运行在 Docker 中，请在 docker-compose.override.yml 中只读挂载快照目录：

    services:
      3x-ui-portal:
        volumes:
          - ${FALLBACK_DIR}:/var/lib/3x-ui-portal-honeypot:ro
        environment:
          PORTAL_HONEYPOT_STATUS_PATH: /var/lib/3x-ui-portal-honeypot/honeypot-status.json

EOF
  fi
}

print_usage() {
  cat <<EOF
3x-ui-portal 宿主机 nftables 端口扫描蜜罐管理脚本

用法:
  $(basename "$0") [setup] [选项]
  $(basename "$0") status
  $(basename "$0") unban <ip>
  $(basename "$0") allow <ip/cidr>
  $(basename "$0") export [--status-file <path>] [--quiet]
  $(basename "$0") uninstall [--yes]

setup 常用选项:
  --dry-run                仅执行前置端口安全检测并预览 nftables 规则，不修改系统
  --non-interactive        非交互模式（自动采用安全推荐端口或显式 --ports）
  --ports <csv>            指定诱饵端口列表（仍强制受防自锁检测保护）
  --timeout <duration>     自动封禁时长（如 1h、24h、7d，默认 24h）
  --whitelist <csv>        自定义永久白名单 IP/CIDR（逗号分隔）
  --cf-whitelist           启用 Cloudflare 官方 IPv4/IPv6 回源段白名单
  --no-cf-whitelist        禁用 Cloudflare 白名单
  --allow-443-cf-only      确认 443 仅用于 Cloudflare 回源（需同时启用 --cf-whitelist）
  --status-file <path>     显式指定只读快照 JSON 输出路径
  --export-interval <sec>  定时导出间隔（秒，默认 300）
  --max-entries <num>      黑名单集合容量上限（默认 65536）
  --skip-persistence       跳过安装 systemd / cron 持久化单元
EOF
}

main() {
  local subcmd="${1:-setup}"
  case "$subcmd" in
    setup)
      shift || true
      cmd_setup "$@"
      ;;
    --*)
      # Allow `honeypot-nft.sh --dry-run` shorthand for setup
      cmd_setup "$@"
      ;;
    status)
      shift
      cmd_status "$@"
      ;;
    unban)
      shift
      cmd_unban "$@"
      ;;
    allow)
      shift
      cmd_allow "$@"
      ;;
    export)
      shift
      cmd_export "$@"
      ;;
    uninstall)
      shift
      cmd_uninstall "$@"
      ;;
    help|-h|--help)
      print_usage
      ;;
    *)
      log_err "未知子命令：$subcmd"
      print_usage >&2
      exit 1
      ;;
  esac
}

main "$@"
