<div align="center">

# 3x-ui-portal

**A lightweight self-service team portal for [3x-ui](https://github.com/MHSanaei/3x-ui).**

[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Vue 3](https://img.shields.io/badge/Vue-3-4FC08D?logo=vuedotjs&logoColor=white)](https://vuejs.org/)
[![3X-UI](https://img.shields.io/badge/3X--UI-v3.x%20%26%20v2.x-1677ff)](https://github.com/MHSanaei/3x-ui)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](./LICENSE)

[简体中文](./README.md) | **English**

<br />

<img src="./docs/assets/demo-walkthrough.gif" alt="3x-ui-portal live walkthrough" width="100%" />

</div>

---

## Why 3x-ui-portal?

A self-service portal built for internal teams — whether attaching cleanly to an existing `3x-ui` node or spinning up a fresh `3x-ui` + portal stack from scratch — delivering a streamlined member experience without the bloat of commercial panels.

### 1. Ultra-Lightweight & Zero-Intrusion Foundation

| Single Static Binary | Docker Image (Full / gzip) | Resident Memory *(Measured)* | Idle CPU *(Measured)* |
| :---: | :---: | :---: | :---: |
| **12.0 MB** | **39.9 MB** *(10.4 MiB gzip)* | **~4.6–4.8 MiB** | **< 0.1%** |

<sub>Measured from this repository's `Dockerfile` (`alpine:3.21`, `linux/arm64`) after `/healthz` and Vue 3 SPA warmup via `docker stats --no-stream`; no external services required.</sub>

- **Effortless Setup, Zero External Dependencies** — Single static Go binary with embedded Vue 3 frontend and pure-Go SQLite. No MySQL, no Redis, and no SMTP server — deploy via Docker Compose or standalone binary in minutes.
- **Zero-Intrusion `3x-ui` Compatibility** — Talks exclusively through `3x-ui` v3.x / v2.x official REST APIs. Never touches `x-ui.db`, never disrupts running proxy nodes, and can be removed cleanly anytime.

### 2. Core Out-of-the-Box Features

- **One Link for Every Major Client** — A single universal subscription endpoint (`/sub/:token`) auto-detects [Clash Mi](https://github.com/KaringX/clashmi), Clash Verge Rev, Mihomo, v2rayN, Shadowrocket, v2rayNG, Hiddify, and more — no manual format conversion needed.
- **Invite-Code Self-Onboarding** — Issue invite codes with expiry and usage caps so members self-register and auto-provision accounts in `3x-ui` without any email/SMTP server.
- **Flexible Per-Member Plans** — Assign different traffic quotas, validity periods, device limits, bound inbounds, and automatic reset cycles to different team members, with per-inbound public host / preferred endpoint overrides and zero billing bloat.
- **Member & Multi-Inbound Traffic Governance** — Aggregates each member's total traffic across bound inbounds, auto-disables on quota exhaustion or expiry, and auto-resets + re-enables on schedule.
- **Hardware-Based Member Device Limits** — Limits the number of devices each member can use via client hardware IDs (HWID), with rate-limited self-service device unbinding to prevent sharing abuse and false positives behind CDNs or shared office Wi-Fi. Standard Clash Verge Rev does not send `X-HWID` by default; recommend [Clash Mi](https://github.com/KaringX/clashmi) (enable the `X-HWID` toggle in subscription settings and refresh once).
- **On-Demand Markdown Tutorials & Client Installer Uploads** — Admins can upload and host multi-platform client installers directly in the portal (auto SHA256 verification and authenticated local direct downloads) and author/publish custom Markdown setup guides per platform so newcomers can download and get connected in one place.
- **Built-in Inbound Management & Live Probes** — Familiar `3X-UI`-style workflow with Light/Dark themes, direct Admin Inbound Management (`/admin/inbounds`), and real-time node online status lights.

---

## UI Showcase

### Side-by-Side Comparison with Upstream 3X-UI v3.12.0

<p align="center">
  <img src="./docs/assets/ui-compare-3xui.png" alt="3X-UI v3.12.0 vs 3x-ui-portal UI comparison" width="100%" />
</p>

### Member Self-Service (Light & Dark Themes)

<table>
  <tr>
    <td width="50%">
      <img src="./docs/assets/member-dashboard-light.png" alt="Member Dashboard Light Mode" width="100%" />
      <p align="center"><sub><b>Member Dashboard (Light)</b> — Quota progress, 3-button subscription bar, live green node probes & hardware devices</sub></p>
    </td>
    <td width="50%">
      <img src="./docs/assets/member-dashboard-dark.png" alt="Member Dashboard Dark Mode" width="100%" />
      <p align="center"><sub><b>Member Dashboard (Dark)</b> — Instant one-click Dark theme toggle</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="./docs/assets/admin-inbounds.png" alt="Admin Inbound Management" width="100%" />
      <p align="center"><sub><b>Admin Inbound Management (<code>/admin/inbounds</code>)</b> — Toggle, create, edit & reset 3x-ui inbounds directly</sub></p>
    </td>
    <td width="50%">
      <img src="./docs/assets/downloads-tutorials.png" alt="Client Downloads & Guides" width="100%" />
      <p align="center"><sub><b>Client Installer Upload & Download Center</b> — Authenticated local direct hosting with automatic SHA256 checksums</sub></p>
    </td>
  </tr>
</table>

---

## Quick Start

### 🤖 One-Click Deploy via AI Agent (Copy-Paste Prompt)

Copy the snippet below and paste it directly into **Claude Code**, **Codex**, **Cursor**, **OpenClaw**, or **Antigravity**:

```text
Please read and strictly follow https://raw.githubusercontent.com/SCIYYDy/3x-ui-portal/main/docs/agent-install.md to deploy and verify 3x-ui-portal.
- Deploy mode: [fresh 3x-ui + portal / attach to existing 3x-ui, or leave blank to auto-detect and confirm]
- Target environment (SSH alias / user@host / local): [leave blank for read-only discovery first]
- Portal HTTPS domain: [e.g. portal.example.com, or leave blank]
- Existing 3x-ui panel URL (attach mode only): [e.g. http://127.0.0.1:2053/panel-path, or leave blank]
```

> 📄 **Full Agent Runbook**: [Preview on GitHub](./docs/agent-install.md) · [Download Raw (`docs/agent-install.md`)](https://raw.githubusercontent.com/SCIYYDy/3x-ui-portal/main/docs/agent-install.md) · [中文版指南](./docs/agent-install.zh-CN.md)
>
> **Dual-Mode Support & Built-in Safety Guardrails**:
> - **Supports both workflows**: **Mode A** initializes a fresh `3x-ui` + `3x-ui-portal` stack from scratch (shared Docker Compose network or host fallback), while **Mode B** attaches zero-intrusively to an existing `3x-ui` instance.
> - Performs **read-only discovery first** and asks for confirmation on mode selection, missing parameters, or reverse proxy changes before writing anything.
> - In Mode B, **never modifies, stops, or restarts** existing `3x-ui`, proxy inbounds, or `x-ui.db`; in Mode A, locks down `3x-ui` with a random panel path, strong password, and non-public admin binding (never exposes default `admin/admin`).
> - Binds portal origin strictly to `127.0.0.1:8080`, generates a strong random `PORTAL_JWT_SECRET`, never prints raw secrets, verifies `/healthz`, and outputs a **mode-aware one-command rollback**.

---

### 🚀 Manual Quick Deploy

> 📘 **Production Deployment Guide**: [Step-by-Step Deployment Guide (Chinese, `docs/deployment-guide.md`)](./docs/deployment-guide.md) — covers both **Simple Mode** (bare IP direct subscription without a domain) and **Production Mode** (Cloudflare Free `Full (Strict)` + Nginx handshake rejection + UFW CF-only lockdown + self-hosted rulesets + direct/CF hybrid plans + HWID enforcement + lossless migration).

#### Option 1: Docker Compose (Recommended)

```bash
git clone https://github.com/SCIYYDy/3x-ui-portal.git && cd 3x-ui-portal
cp .env.example .env
# Edit .env (set a strong PORTAL_JWT_SECRET via `openssl rand -hex 32` and your PORTAL_PUBLIC_BASE_URL)
docker compose up -d --build
```

#### Option 2: Portable Single Static Binary

Requires **Go 1.26+** and **Node.js 22+**:

```bash
make all
# Produces a single 12.0 MB static binary at ./bin/3x-ui-portal with embedded frontend & SQLite
PORTAL_LISTEN=127.0.0.1:8080 PORTAL_DATA_DIR=./data ./bin/3x-ui-portal
```

#### First-Run Setup (2 Minutes)

1. Open `http://127.0.0.1:8080` (or `https://portal.example.com` behind your reverse proxy) — you will be guided to `/setup` to create the first admin account.
2. Go to **Admin Console → System Settings**, enter your `3x-ui` URL & API Token (or Session credentials), and click **Test Connection**.
3. Create plans tailored to different team members, upload client installers / tutorials, generate invite codes, and share them with your team.

---

## Full Feature Breakdown

For protocol coverage, HTTP subscription headers, auth modes, and technical parameters behind the highlights above, see the detailed matrix below:

| Module | Capabilities |
| --- | --- |
| **3x-ui v3.x & v2.x Compatibility** | Supports `3x-ui v3.x` (Bearer Token via `x-ui setting -getApiToken` / Session) and `v2.x` (Session Cookie with auto re-login), `auto` version detection, and custom sub-path URLs (e.g. `/panel-path`). |
| **Admin Inbound Management** | Full `/admin/inbounds` panel inside the portal: list, search, one-click enable/disable switch, create/edit (`VLESS` / `VMess` / `Trojan` / `Shadowsocks` over `WS` / `gRPC` / `XHTTP` / `TCP` with `TLS` / `REALITY` or raw JSON override; new REALITY inbounds default `minClientVer: "0.0.0"` for Xray 26.7.11+ / Mihomo compatibility while preserving configured values on edit), reset inbound traffic, and plan-reference protected deletion. Edits always preserve existing member clients. |
| **Per-Member Plans & Endpoint Overrides** | Create multiple plans for different members with custom traffic quota (GB), incremental traffic rate multiplier (`1.0–20.0`, 1 decimal place, transparent to members/clients), validity days, device limit (synced to 3x-ui `limitIp`), reset cycle (`monthly` / `every_30d` / `none`), and bound inbounds. Per-inbound **Display Alias, Public Host, Public Port, SNI, WS/XHTTP Host, WS Path, Flow, and TLS Override** handle Cloudflare preferred hosts or Nginx 443 front-ends cleanly. |
| **Invite-Code Self-Registration** | Zero email/SMTP required. Custom or batch-generated invite codes with plan binding, expiry, max uses, and audit logs. Atomic SQLite transactions prevent over-redemption; automatically rolls back if upstream `3x-ui` provisioning fails. |
| **Adaptive Unified Subscription (`/sub/:token`)** | Auto-detects `User-Agent` (`clash`, `mihomo`, `stash`, `flclash`, `verge` receive **Clash/Mihomo YAML** with `url-test`, split routing rules, and `support-x25519mlkem768: true` for REALITY nodes; others receive **V2Ray Base64**), plus `?format=clash\|v2ray`. Emits standard `Subscription-Userinfo`, `X-Traffic-Used`, `X-Traffic-Total`, `X-Traffic-Reset-Date`, `X-Expire-Date`, `Profile-Title`, and `Profile-Update-Interval` headers. Local browser QR rendering (zero third-party QR APIs) and one-click subscription/UUID rotation. |
| **Unified Clash Routing Rules & Self-Hosted Rulesets** | Managed in one priority-ordered card (**Settings → Clash Routing Rules**): **(1) Pre-rules** (quick-insert builder + batch editor with dynamic targets derived directly from real `proxy-groups`, strict server-side Mihomo syntax validation, automatic exact-duplicate removal, conflict rejection, and pre-save Clash YAML dry-run); **(2) Extensible self-hosted rule-providers (`/clash-rules/<name>.txt`)** shipping with [Loyalsoldier/clash-rules](https://github.com/Loyalsoldier/clash-rules) defaults plus custom `domain` / `ipcidr` / `classical` rulesets with ordering, enable/disable toggles, custom targets, URL sync, upload override, and cache cleanup on deletion; **(3) Built-in fallback chain** preview. |
| **Multi-Inbound Traffic Aggregation & Auto Reset** | Background syncer sums upload/download across all bound inbounds per member, automatically disables clients on quota exhaustion or expiry, and resets traffic + re-enables clients on schedule. |
| **Hardware-Based Member Device Limits (HWID)** | Extracts `X-HWID`, `X-Device-Model`, `X-Device-OS`, `X-Ver-OS`, `X-App-Version`, and real client IP (`CF-Connecting-IP` / `X-Forwarded-For`) to enforce hardware device limits accurately even behind Cloudflare or office NAT. Three modes (`off` / `track` / `strict`), rolling 7-day member self-unbind quota (default `2`), admin force-kick & audit logs, and automatic device wipe on subscription reset. Note: standard Clash Verge Rev does not send `X-HWID` by default (allowed without tracking in `track`, blocked in `strict`); recommend [Clash Mi](https://github.com/KaringX/clashmi) with `X-HWID` enabled in subscription settings. |
| **Single-Node Real-Time Health Probing** | Periodic TCP and TCP+TLS (with SNI, self-signed tolerant) probes across deduplicated endpoints, graded as `online` (`<1500ms`), `degraded` (`>=1500ms`), `offline`, or `unknown` with a 10-sample uptime history. Members see strictly sanitized status lights; admins see target details, raw errors, and an instant **Probe Now** button. |
| **Portal Branding & Tab Favicon** | Customize site name, announcement, public base URL, and browser tab icon (Tab Logo / Favicon; supports PNG / ICO / WebP / JPEG with magic-byte validation, persistent storage under data directory, and one-click restore to default); server-side `<title>` and `#portal-favicon` injection with `Cache-Control: no-store` eliminates refresh flicker, and accounts without an assigned plan see a dashboard warning with disabled copy/QR actions. |
| **Client Installer Uploads & Markdown Tutorials** | Upload client installers directly to `downloads/` (path-traversal protected, up to 512 MB, auto SHA256) with authenticated local direct downloads at `/api/downloads/:id/file`, plus external links and admin-authored, XSS-sanitized Markdown guides per platform (no hardcoded starter client tutorials pre-seeded). |
| **Host `nftables` Port-Scan Honeypot (Read-Only UI)** | Ships an interactive host script [`scripts/honeypot-nft.sh`](./scripts/honeypot-nft.sh) featuring pre-flight SSH / `3x-ui` / listening port safety checks (anti-lockout), isolated `table inet xui_honeypot`, dual-stack IPv4/IPv6 dynamic banning, optional Cloudflare origin whitelist, systemd/cron atomic JSON export, and clean one-command `uninstall`. Portal runs as non-root (UID `10001`), requires no extra privileges for the honeypot, and performs zero firewall write operations, rendering bait hits & top scanner IPs read-only (with clear setup guidance when not enabled). |

---

## Comparison

| Dimension | **3x-ui-portal** | Native `3x-ui` | Commercial Panels (Xboard / V2Board, etc.) |
| --- | :---: | :---: | :---: |
| **Target Audience** | Internal team self-service | Single-admin node ops | Commercial proxy resellers |
| **Payment / Billing / Recharge** | **Zero (strictly removed)** | None | Heavy built-in commerce stack |
| **Deployment Footprint** | **12.0 MB binary / 39.9 MB image / ~4.6–4.8 MiB RAM** *(measured)* | 1 binary + Xray | PHP/Node + MySQL + Redis + Queue + Cron |
| **Member Self-Service** | Invite signup, per-member plans, adaptive sub, hardware device limits, downloads & tutorials | Manual admin links only | Full storefront & ticket system |
| **3x-ui Intrusion** | **Zero (official REST API only)** | — | Replaces or deeply couples node daemon |
| **UI Experience** | **Familiar 3X-UI AntD 5 Light/Dark** | Native | Separate UI stack |

---

## Architecture & Security Design

```mermaid
flowchart LR
    Member["Team Member (Browser / Client App)"] -->|HTTPS| Proxy["Nginx / Caddy (TLS)"]
    Admin["Team Admin (Browser)"] -->|HTTPS| Proxy
    Proxy -->|"127.0.0.1:8080"| Portal["3x-ui-portal (Single Go Binary)"]

    subgraph PortalCore["3x-ui-portal Runtime"]
        Portal --- WebUI["Embedded Vue 3 SPA (AntD 5 Light/Dark)"]
        Portal --- SQLite["Pure-Go SQLite (portal.db) + downloads/"]
        Portal --- Syncer["Traffic Syncer (Quota / Expiry / Reset)"]
        Portal --- Prober["TCP / TLS Node Prober (Sanitized View)"]
    end

    Portal -->|"Official REST API (v3 Bearer / v2 Session)"| XUI["Existing 3x-ui (v3.x / v2.x)"]
    XUI --- Xray["Xray Core (Untouched Inbounds)"]
    Prober -.->|"Deduplicated TCP / TLS Check"| Xray
```

### Key Security Principles

- **Zero Direct `x-ui.db` Access**: Every operation flows through `3x-ui`'s official REST API (`v3` Bearer Token preferred, `v2` Session Cookie with automatic re-login fallback). Removing `3x-ui-portal` leaves your `3x-ui` server untouched.
- **Strict Data Sanitization**: Member node status APIs (`/api/member/nodes/status`) strip internal listen addresses, upstream URLs, and raw dial errors; Admin Settings never echoes raw `api_token` or `xui_password` back to the browser.
- **Zero External Leaks**: QR codes render 100% locally in the browser; installer downloads support local path-traversal-hardened hosting with SHA256 integrity verification.
- **Concurrency & Rate-Limit Protection**: Invite redemption and HWID device binding execute inside atomic SQLite transactions; login and registration endpoints enforce built-in per-IP rate limiting.

---

## Advanced Configuration & Development

### Environment Variables Reference

All runtime variables below match [`internal/config/config.go`](./internal/config/config.go) and [`.env.example`](./.env.example):

| Variable | Default | Description |
| --- | --- | --- |
| `PORTAL_LISTEN` | `:8080` | HTTP listen address (use `127.0.0.1:8080` behind a reverse proxy) |
| `PORTAL_DATA_DIR` | `./data` | Base persistent directory (Docker mounts `/data` named volume) |
| `PORTAL_DB_PATH` | `<PORTAL_DATA_DIR>/portal.db` | Custom SQLite database file path |
| `PORTAL_DOWNLOADS_DIR` | `<PORTAL_DATA_DIR>/downloads` | Custom directory for locally hosted client installers |
| `PORTAL_RULESETS_DIR` | `<PORTAL_DATA_DIR>/rulesets` | Custom cache directory for self-hosted Clash rulesets |
| `PORTAL_PUBLIC_BASE_URL` | *(auto-derived)* | Public portal URL (e.g. `https://portal.example.com`) for subscription & invite links |
| `PORTAL_JWT_SECRET` | *(auto-generated & persisted)* | Fixed JWT signing secret (generate via `openssl rand -hex 32`) |
| `PORTAL_SESSION_TTL_HOURS` | `6` | Login session TTL in hours (range `1`–`720`, default `6`) |
| `PORTAL_COOKIE_SECURE` | `false` | Set `true` when serving over HTTPS |
| `PORTAL_TRUST_PROXY` | `true` | Trust `CF-Connecting-IP`, `X-Forwarded-For`, and `X-Real-IP` headers |
| `PORTAL_SYNC_INTERVAL` | `60` | Background multi-inbound traffic sync & quota check interval in seconds (min `5`) |
| `PORTAL_PROBE_INTERVAL` | `120` | Single-node TCP/TLS probe interval in seconds (min `10`; also editable in Admin UI) |
| `PORTAL_TRAFFIC_SAMPLE_INTERVAL` | `300` | Host NIC traffic monitor sampling interval in seconds (default `300`, min `30`; also editable in Admin UI) |
| `PORTAL_ACCESS_LOG_PATH` | *(empty)* | Optional read-only Nginx/Caddy access log path for reverse-proxy source IP attribution |
| `PORTAL_CONNTRACK_MODE` | `auto` | Linux `nf_conntrack` destroy-event accounting mode: `auto` (auto-detect & graceful fallback; for Docker L3 use `user: "0:0"` + `cap_drop: [ALL]` + `cap_add: [NET_ADMIN, SETUID, SETGID]` so entrypoint drops to `portal` keeping `CAP_NET_ADMIN`, see [`docs/deployment-guide.md` §4.1](./docs/deployment-guide.md#41-宿主机网络模式编排docker-composeprodyml)) \| `off` |
| `PORTAL_HONEYPOT_STATUS_PATH` | `<PORTAL_DATA_DIR>/honeypot-status.json` | Read-only JSON snapshot path exported by host `scripts/honeypot-nft.sh` (requires no extra portal privileges; read-only display with zero firewall writes) |
| `PORTAL_ADMIN_USER` | *(empty)* | Optional first-startup admin username; leave blank to use `/setup` |
| `PORTAL_ADMIN_PASS` | *(empty)* | Optional first-startup admin password; leave blank to use `/setup` |
| `PORTAL_XUI_BASE_URL` | *(empty)* | Optional initial `3x-ui` base URL (supports sub-paths like `/panel-path`) |
| `PORTAL_XUI_AUTH_MODE` | `session` | `bearer` (`3x-ui v3.x` API Token) or `session` (username + password) |
| `PORTAL_XUI_API_TOKEN` | *(empty)* | `3x-ui v3.x` Bearer Token when `PORTAL_XUI_AUTH_MODE=bearer` |
| `PORTAL_XUI_USERNAME` | *(empty)* | `3x-ui` panel username when `PORTAL_XUI_AUTH_MODE=session` |
| `PORTAL_XUI_PASSWORD` | *(empty)* | `3x-ui` panel password when `PORTAL_XUI_AUTH_MODE=session` |
| `PORTAL_XUI_API_VERSION` | `auto` | `auto` \| `v3` \| `v2` |
| `PORTAL_XUI_INSECURE` | `false` | Set `true` to skip TLS verification for self-signed `3x-ui` panel certs |

<details>
<summary><b>Reverse Proxy Examples (Nginx & Caddy HTTPS)</b></summary>

#### Nginx

```nginx
server {
    listen 443 ssl http2;
    server_name portal.example.com;

    ssl_certificate     /etc/letsencrypt/live/portal.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/portal.example.com/privkey.pem;

    client_max_body_size 512m;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

#### Caddy

```caddyfile
portal.example.com {
    reverse_proxy 127.0.0.1:8080 {
        header_up X-Real-IP {remote_host}
    }
}
```

</details>

<details>
<summary><b>Local Development & Testing</b></summary>

Prerequisites: **Go 1.26+**, **Node.js 22+**.

```bash
# Run full unit + E2E test suite with race detector
go test -race -count=1 ./...

# Start backend in development mode
make dev

# Start Vue 3 frontend dev server (proxies API requests to :8080)
cd web && npm ci && npm run dev

# Build production single static binary (./bin/3x-ui-portal)
make all
```

</details>

### Roadmap

- [x] **Stage 1 MVP** — Invite-code self-registration, flexible per-member plans, endpoint overrides, adaptive Clash/V2Ray subscription, multi-inbound traffic sync, client installer uploads & Markdown tutorials
- [x] **Stage 2 Single-Node Enhancement** — Hardware-based member device limits (HWID) & self-unbind, real-time TCP/TLS node probing, `3X-UI`-style UI, and Admin Inbound Management (`/admin/inbounds`)
- [ ] **Stage 3 Multi-Node Federation** — Optional multi-`3x-ui` node registry & cross-node subscription aggregation

### License

Released under the [MIT License](./LICENSE).
