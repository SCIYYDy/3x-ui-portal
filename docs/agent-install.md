# 3x-ui-portal — AI Agent Deployment & Configuration Runbook

> **Audience**: Autonomous coding / ops AI agents (**Claude Code**, **Codex**, **Cursor**, **OpenClaw**, **Antigravity**, etc.).
> **Goal**: Safely deploy and verify [`SCIYYDy/3x-ui-portal`](https://github.com/SCIYYDy/3x-ui-portal) alongside an existing [`3x-ui`](https://github.com/MHSanaei/3x-ui) instance with **zero disruption** to running proxy traffic or upstream databases.
> **Language**: English | [简体中文](./agent-install.zh-CN.md)

---

## 0. User Parameters & Confirmation Policy

Before executing any modifying command, read the user-supplied parameters from their message:

- `TARGET_ENV`: SSH alias / `user@host` or `local` (default: inspect locally if omitted)
- `PORTAL_DOMAIN`: Public HTTPS domain for the portal (e.g. `portal.example.com`)
- `XUI_PANEL_URL`: Existing `3x-ui` panel URL including any sub-path (e.g. `http://127.0.0.1:2053/panel-path`)

> **If any parameter above is blank or ambiguous**:
> Run **Step 1 (Read-Only Discovery)** first, present a concise summary of what you found, and **ask the user to confirm** the missing values and the exact deployment plan before writing files or starting services.

---

## Strict Safety Guardrails (Mandatory)

1. **Zero Intrusion into `3x-ui`**:
   - **NEVER** modify, overwrite, stop, or restart an existing `3x-ui` service/container, its Xray core, its active proxy inbounds, or its SQLite database (`x-ui.db`).
   - `3x-ui-portal` talks to `3x-ui` **exclusively over the official REST API** (`v3.x` Bearer Token or `v2.x` Session Cookie).
2. **Loopback-Only Origin Binding**:
   - Bind `3x-ui-portal` to `127.0.0.1:8080` (never expose raw HTTP `0.0.0.0:8080` or the `3x-ui` admin port directly to the public internet).
   - Terminate TLS via Nginx or Caddy in front of `127.0.0.1:8080`.
3. **Strong Secrets & Redacted Output**:
   - Always generate a cryptographically random `PORTAL_JWT_SECRET` using `openssl rand -hex 32`. **Never** leave placeholder values from `.env.example`.
   - **Never** print raw API tokens, passwords, private keys, or `PORTAL_JWT_SECRET` in stdout, logs, or your final summary.
4. **Confirm Before Touching Shared Reverse Proxies**:
   - Show the exact Nginx/Caddy server block diff and obtain user confirmation before writing/reloading an existing reverse proxy.

---

## Step 1 — Read-Only Environment Discovery

Run **read-only** commands only to inventory the host:

```bash
# OS, kernel, and architecture
uname -a && cat /etc/os-release 2>/dev/null | head -n 5

# Available runtimes (Docker preferred; Go 1.26+ & Node.js 22+ for single-binary fallback)
command -v docker && docker compose version 2>/dev/null || true
command -v go && go version || true
command -v node && node -v && npm -v || true

# Check port availability (8080 for portal origin, 80/443 for TLS reverse proxy)
ss -ltnp 2>/dev/null | grep -E ':(80|443|8080)\b' || netstat -ltn 2>/dev/null | grep -E ':(80|443|8080)\b' || true

# Detect existing reverse proxies
command -v nginx && nginx -v 2>&1 || true
command -v caddy && caddy version 2>/dev/null || true

# Detect how 3x-ui is running (read-only)
systemctl status x-ui --no-pager 2>/dev/null | head -n 12 || true
docker ps --format 'table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}' 2>/dev/null | grep -iE '3x-ui|x-ui' || true
```

If `XUI_PANEL_URL` was not provided, inspect the `3x-ui` listening port/sub-path using read-only commands (`x-ui setting -show` on systemd or `docker exec <xui-container> /app/x-ui setting -show` — **never** restart `3x-ui`) and confirm with the user.

---

## Step 2 — Obtain Safe `3x-ui` API Credentials

1. **Preferred (`3x-ui v3.x` Bearer API Token — CSRF-free, non-disruptive)**:
   - On host-installed `3x-ui`:
     ```bash
     x-ui setting -getApiToken -tokenName portal -tokenScope admin
     ```
   - On Docker-installed `3x-ui`:
     ```bash
     docker exec <xui-container> /app/x-ui setting -getApiToken -tokenName portal -tokenScope admin
     ```
   - Configure:
     - `PORTAL_XUI_AUTH_MODE=bearer`
     - `PORTAL_XUI_API_TOKEN=<generated-token>`
     - `PORTAL_XUI_API_VERSION=auto` (or `v3`)
2. **Fallback (`3x-ui v2.x` or Session Authentication)**:
   - Ask the user for their `3x-ui` panel credentials (or leave `PORTAL_XUI_*` blank so the user can enter them directly in the web Admin Console at `/admin/settings` after `/setup`).
   - Configure:
     - `PORTAL_XUI_AUTH_MODE=session`
     - `PORTAL_XUI_USERNAME=<username>`
     - `PORTAL_XUI_PASSWORD=<password>`
     - `PORTAL_XUI_API_VERSION=auto` (or `v2`)
3. If the `3x-ui` panel uses a self-signed HTTPS certificate, set `PORTAL_XUI_INSECURE=true`.

---

## Step 3 — Deploy `3x-ui-portal`

Choose **Path A (Docker Compose — Recommended)** when Docker + Docker Compose are available; otherwise use **Path B (Single Static Binary + `systemd`)**.

### Verify Real Environment Variables (Exact Match with `internal/config/config.go`)

| Variable | Recommended Value | Notes |
| --- | --- | --- |
| `PORTAL_LISTEN` | `:8080` (Docker) or `127.0.0.1:8080` (systemd) | Origin HTTP listen address |
| `PORTAL_DATA_DIR` | `/data` (Docker) or `/var/lib/3x-ui-portal` (systemd) | Stores `portal.db` & `downloads/` |
| `PORTAL_PUBLIC_BASE_URL` | `https://<PORTAL_DOMAIN>` | Used to construct `/sub/:token` & invite links |
| `PORTAL_JWT_SECRET` | `$(openssl rand -hex 32)` | Strong 64-char hex signing secret |
| `PORTAL_COOKIE_SECURE` | `true` | Required when served over HTTPS |
| `PORTAL_TRUST_PROXY` | `true` | Trusts `CF-Connecting-IP` / `X-Forwarded-For` / `X-Real-IP` |
| `PORTAL_SYNC_INTERVAL` | `60` | Multi-inbound traffic sync interval in seconds (min `5`) |
| `PORTAL_PROBE_INTERVAL` | `120` | Single-node health probe interval in seconds (min `10`) |
| `PORTAL_ADMIN_USER` / `PORTAL_ADMIN_PASS` | *(leave blank)* | Leaving blank enables secure first-run web wizard at `/setup` |
| `PORTAL_XUI_BASE_URL` | `<XUI_PANEL_URL>` | Supports sub-paths, e.g. `http://127.0.0.1:2053/panel-path` |
| `PORTAL_XUI_AUTH_MODE` | `bearer` or `session` | Prefer `bearer` on `3x-ui v3.x` |
| `PORTAL_XUI_API_TOKEN` | *(redacted)* | Required when `PORTAL_XUI_AUTH_MODE=bearer` |
| `PORTAL_XUI_API_VERSION` | `auto` | `auto` \| `v3` \| `v2` |
| `PORTAL_XUI_INSECURE` | `false` | Set `true` only for self-signed `3x-ui` panel TLS |

---

### Path A — Docker Compose Deployment (Preferred)

```bash
mkdir -p /opt/3x-ui-portal
cd /opt/3x-ui-portal
git clone https://github.com/SCIYYDy/3x-ui-portal.git .
```

Create `.env` (`chmod 600 .env`) with `openssl rand -hex 32` for `PORTAL_JWT_SECRET`, leaving `PORTAL_ADMIN_USER` and `PORTAL_ADMIN_PASS` blank so the user finishes admin setup via `/setup`.

Create a clean `docker-compose.override.yml` to enforce loopback-only binding (`127.0.0.1:8080:8080`) and clean `3x-ui` reachability:

- **Note on `/data` permissions**: The official `Dockerfile` runs as non-root user `portal` (UID `10001`). Always keep the named volume `portal_data:/data` from `docker-compose.yml` (or `chown -R 10001:10001` if a host bind mount is explicitly requested).
- **Note on reaching host `127.0.0.1` `3x-ui` from Docker**:
  - If `3x-ui` runs in a Docker container on a shared bridge network, attach `3x-ui-portal` to that network and use `http://<xui-container>:<port><subpath>`.
  - If `3x-ui` listens on host `127.0.0.1`, add `extra_hosts: ["host.docker.internal:host-gateway"]` (if `3x-ui` listens on `0.0.0.0`) or `network_mode: host` (with `PORTAL_LISTEN=127.0.0.1:8080`, removing `ports:`) so `http://127.0.0.1:<port>` works without reconfiguring `3x-ui`.

Example `docker-compose.override.yml` (standard bridge + loopback binding):

```yaml
services:
  3x-ui-portal:
    ports: !override
      - "127.0.0.1:8080:8080"
```

Build and start:

```bash
docker compose up -d --build
docker compose ps
```

---

### Path B — Single Static Binary + `systemd` Fallback (No Docker)

Requires **Go 1.26+** and **Node.js 22+**:

```bash
mkdir -p /opt/3x-ui-portal
cd /opt/3x-ui-portal
git clone https://github.com/SCIYYDy/3x-ui-portal.git .
make all
install -m 0755 bin/3x-ui-portal /usr/local/bin/3x-ui-portal
```

Create dedicated non-root system user, data directory, and secure env file:

```bash
id -u portal >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin portal
mkdir -p /var/lib/3x-ui-portal/downloads
chown -R portal:portal /var/lib/3x-ui-portal

install -m 0600 -o root -g portal /dev/null /etc/3x-ui-portal.env
# Populate /etc/3x-ui-portal.env with:
#   PORTAL_LISTEN=127.0.0.1:8080
#   PORTAL_DATA_DIR=/var/lib/3x-ui-portal
#   PORTAL_PUBLIC_BASE_URL=https://<PORTAL_DOMAIN>
#   PORTAL_JWT_SECRET=<openssl rand -hex 32>
#   PORTAL_COOKIE_SECURE=true
#   PORTAL_TRUST_PROXY=true
#   PORTAL_SYNC_INTERVAL=60
#   PORTAL_PROBE_INTERVAL=120
#   PORTAL_XUI_BASE_URL=<XUI_PANEL_URL>
#   PORTAL_XUI_AUTH_MODE=bearer
#   PORTAL_XUI_API_TOKEN=<token>
#   PORTAL_XUI_API_VERSION=auto
```

Create `/etc/systemd/system/3x-ui-portal.service`:

```ini
[Unit]
Description=3x-ui-portal Self-Hosted Team Portal
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=portal
Group=portal
EnvironmentFile=/etc/3x-ui-portal.env
ExecStart=/usr/local/bin/3x-ui-portal
Restart=on-failure
RestartSec=5s
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ReadWritePaths=/var/lib/3x-ui-portal

[Install]
WantedBy=multi-user.target
```

Enable and start:

```bash
systemctl daemon-reload
systemctl enable --now 3x-ui-portal
systemctl status 3x-ui-portal --no-pager
```

---

## Step 4 — HTTPS Reverse Proxy Configuration (Confirm Before Applying)

Detect whether **Nginx** or **Caddy** is active, show the exact config snippet to the user, and apply only after confirmation.

### Nginx Minimal Config (`/etc/nginx/sites-available/3x-ui-portal.conf`)

```nginx
server {
    listen 443 ssl http2;
    server_name portal.example.com;

    # Point to your existing TLS certificate (e.g. Certbot / acme.sh)
    ssl_certificate     /etc/letsencrypt/live/portal.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/portal.example.com/privkey.pem;

    # Match 3x-ui-portal's 512 MB client installer upload cap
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

Validate & reload: `nginx -t && systemctl reload nginx`.

### Caddy Minimal Config (`/etc/caddy/Caddyfile`)

```caddyfile
portal.example.com {
    reverse_proxy 127.0.0.1:8080 {
        header_up X-Real-IP {remote_host}
    }
}
```

Validate & reload: `caddy validate --config /etc/caddy/Caddyfile && systemctl reload caddy`.

---

## Step 5 — End-to-End Verification & Handover

Run these verification checks and report the results (never echo secrets):

```bash
# 1. Local origin health check (must return HTTP 200 {"status":"ok"})
curl -fsS http://127.0.0.1:8080/healthz && echo ""

# 2. Setup wizard readiness (must return HTTP 200 JSON)
curl -fsS http://127.0.0.1:8080/api/setup/status && echo ""

# 3. Public HTTPS check (if TLS reverse proxy was configured)
curl -fsSI "https://${PORTAL_DOMAIN}/healthz" | head -n 5

# 4. Confirm existing 3x-ui service was untouched and remains healthy
# (Check service/container uptime & listening status without modifying it)
```

### Final Handover Output Template

Provide the user with:
1. **First-Run Setup URL**: `https://<PORTAL_DOMAIN>/setup` (create the initial admin account, then verify `3x-ui` connectivity in **Admin Console → Settings**, create a zero-payment team plan, and issue invite codes).
2. **Service Status**: Confirmed `/healthz` `200 OK`, HTTPS reachable, and existing `3x-ui` untouched.
3. **Common Operations**:
   - Docker: `cd /opt/3x-ui-portal && docker compose logs -f --tail=100` / `git pull && docker compose up -d --build`
   - systemd: `journalctl -u 3x-ui-portal -f` / `systemctl restart 3x-ui-portal`
4. **One-Command Clean Rollback / Removal** (zero impact on `3x-ui`):
   - Docker:
     ```bash
     cd /opt/3x-ui-portal && docker compose down -v
     ```
   - systemd:
     ```bash
     systemctl disable --now 3x-ui-portal && rm -f /etc/systemd/system/3x-ui-portal.service /usr/local/bin/3x-ui-portal /etc/3x-ui-portal.env && systemctl daemon-reload
     ```
   - Remove the reverse proxy snippet and reload Nginx/Caddy.
