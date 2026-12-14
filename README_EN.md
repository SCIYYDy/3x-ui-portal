# 3x-ui-portal

[中文文档](./README.md)

A lightweight, self-hosted team portal for [3x-ui](https://github.com/MHSanaei/3x-ui) designed for small-to-medium internal teams (10–50 members). **Strictly non-commercial — zero payment, pricing, billing, or recharge fields.** Ships as a single static Go binary with an embedded Vue 3 frontend and pure-Go SQLite storage.

## Key Features

- **3x-ui v3.x & v2.x Compatibility**:
  - Works with both `3x-ui v3.x` (Bearer Token or Session) and `3x-ui v2.x` (Session Cookie with automatic re-login on expiry), featuring `auto` version detection and sub-path base URLs (e.g., `http://127.0.0.1:2053/panel-path`).
- **Zero-Payment Team Plans & Public Endpoint Overrides**:
  - Configure traffic quotas (GB), validity duration, device limits (synced to 3x-ui `limitIp`), traffic reset cycles (`monthly` / `every_30d` / `none`), and bound inbounds.
  - Per-inbound **Public Host, Public Port, SNI, WS/XHTTP Host, Display Alias, and TLS Override** support — seamlessly handles Cloudflare preferred hosts or Nginx 443 reverse proxies in front of local `127.0.0.1:18443` inbounds.
- **Invite-Code Self-Registration (No Email/SMTP Required)**:
  - Single custom or batch random invite code generation with plan binding, expiry, usage limits, and audit logs.
  - Concurrency-safe atomic SQLite transactions prevent invite over-consumption; automatically provisions 3x-ui clients and rolls back cleanly if upstream provisioning fails.
- **Adaptive Unified Subscription Endpoint (`/sub/:token`)**:
  - Auto-detects client `User-Agent` (`clash`, `mihomo`, `stash`, `flclash`, `verge` receive **Clash / Mihomo YAML** with `url-test` & split routing rules; others receive standard **V2Ray Base64**), with `?format=clash|v2ray` override support.
  - Supports `VLESS` (TCP/WS/gRPC/XHTTP + TLS/REALITY), `VMess`, `Trojan`, and `Shadowsocks`.
  - Emits standard `Subscription-Userinfo`, `Profile-Title`, and `Profile-Update-Interval` headers.
  - Members can copy links, one-click import into Clash/Shadowrocket, scan locally rendered QR codes (zero external QR API calls), and rotate their subscription token + 3x-ui UUID on demand.
- **Multi-Inbound Traffic Aggregation & Scheduled Reset**:
  - Background sync daemon aggregates traffic across all bound inbounds per user, automatically disables clients in 3x-ui on quota exhaustion or expiration, and resets traffic + re-enables users on scheduled reset dates.
- **Subscription-Layer HWID Device Management & Rate-Limited Self-Unbind**:
  - Parses `X-HWID`, `X-Device-Model`, `X-Device-OS`, `X-Ver-OS`, `X-App-Version`, `User-Agent`, and real client IP (`CF-Connecting-IP` / `X-Forwarded-For`) on `/sub/:token`, accurately enforcing device limits even behind Cloudflare or shared office Wi-Fi NAT.
  - Supports three configurable enforcement modes in Admin Settings: `off`, `track` (default: atomically enforces `device_limit` when `X-HWID` is sent while allowing legacy clients), and `strict` (requires `X-HWID` or returns `403`).
  - Members can view bound devices and self-unbind old devices within a configurable rolling 7-day quota (default `2`, set `0` to disable member self-unbind); admins can inspect devices & audit logs, force-unbind single devices, or clear all devices without quota limits. Resetting a subscription automatically clears bound HWID devices.
- **Single-Node Real-Time Health Probing**:
  - Background prober periodically checks deduplicated `host:port` endpoints derived from bound inbounds (preferring overridden `public_host:public_port`, falling back to `127.0.0.1:<port>` for wildcard listens) via TCP or TCP+TLS (with SNI, tolerating self-signed certs), grading nodes as `online` (`<1500ms`), `degraded` (`>=1500ms`), `offline`, or `unknown` with an in-memory 10-check uptime history.
  - Members see strictly sanitized status lights, latency, and uptime for their assigned plan only (never exposing internal addresses or raw dial errors); admins get full target/error details and an on-demand **Probe Now** trigger.
- **Local Client Installer Hosting & Built-in Markdown Tutorials**:
  - Upload client installers directly in the Admin UI (path-traversal protected, SHA256 computed) with unauthenticated direct downloads at `/api/downloads/:id/file` for bare-network onboarding, plus external link support.
  - Pre-seeded starter guides covering `v2rayN`, `Clash Verge Rev`, `Shadowrocket`, and `v2rayNG` / `Hiddify`, editable with live XSS-sanitized Markdown preview.

## Quick Start

### Docker Compose

```bash
cp .env.example .env
# Edit .env to match your environment
docker compose up -d --build
```

Open `http://127.0.0.1:8080`:
- If `PORTAL_ADMIN_USER` / `PORTAL_ADMIN_PASS` are left empty, `/setup` guides you through creating the initial admin account.
- Configure your 3x-ui connection in **Admin Console → Settings**, create a plan, and generate invite codes for your team.

### Single Binary from Source

Requirements: Go 1.26+, Node.js 22+.

```bash
make all
PORTAL_LISTEN=:8080 PORTAL_DATA_DIR=./data ./bin/3x-ui-portal
```

## Environment Variables

See [`.env.example`](./.env.example) for the complete list of supported variables (`PORTAL_LISTEN`, `PORTAL_DATA_DIR`, `PORTAL_PUBLIC_BASE_URL`, `PORTAL_JWT_SECRET`, `PORTAL_COOKIE_SECURE`, `PORTAL_SYNC_INTERVAL`, `PORTAL_PROBE_INTERVAL`, `PORTAL_ADMIN_USER`, `PORTAL_ADMIN_PASS`, `PORTAL_XUI_*`).

## Running Tests

```bash
go test -race -v ./...
```

## License

[MIT License](./LICENSE)
