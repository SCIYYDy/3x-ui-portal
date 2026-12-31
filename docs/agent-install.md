# 3x-ui-portal — AI Agent Deployment & Configuration Runbook

> **Audience**: Autonomous coding / ops AI agents (**Claude Code**, **Codex**, **Cursor**, **OpenClaw**, **Antigravity**, etc.).
> **Goal**: Safely deploy and verify [`SCIYYDy/3x-ui-portal`](https://github.com/SCIYYDy/3x-ui-portal) in either of two modes:
> - **Mode A (Fresh Initialization)**: Install and harden a brand-new [`3x-ui`](https://github.com/MHSanaei/3x-ui) + `3x-ui-portal` stack from scratch.
> - **Mode B (Zero-Intrusion Attach)**: Attach `3x-ui-portal` alongside an existing `3x-ui` instance with **zero disruption** to running proxy traffic or `x-ui.db`.
>
> **Language**: English | [简体中文](./agent-install.zh-CN.md)

---

## 0. User Parameters & Confirmation Policy

Before executing any modifying command, read the user-supplied parameters from their message:

- `DEPLOY_MODE`: `fresh` (initialize new `3x-ui` + portal) or `attach` (zero-intrusion attach to existing `3x-ui`). Leave blank to auto-detect in Step 1 and confirm.
- `TARGET_ENV`: SSH alias / `user@host` or `local` (default: inspect locally if omitted).
- `PORTAL_DOMAIN`: Public HTTPS domain for the portal (e.g. `portal.example.com`).
- `XUI_PANEL_URL`: Existing `3x-ui` panel URL including any sub-path (attach mode only, e.g. `http://127.0.0.1:2053/panel-path`).

> **If any parameter above is blank, ambiguous, or conflicts with host state**:
> Run **Step 1 (Read-Only Discovery)** first, present a concise summary of what you found, and **ask the user to confirm** the deployment mode (`Mode A` vs `Mode B`), missing values, and exact plan before writing files or starting services.

---

## Strict Safety Guardrails (Mandatory)

1. **Mode B — Zero Intrusion into Existing `3x-ui`**:
   - **NEVER** modify, overwrite, stop, or restart an existing `3x-ui` service/container, its Xray core, its active proxy inbounds, or its SQLite database (`x-ui.db`).
   - `3x-ui-portal` talks to `3x-ui` **exclusively over the official REST API** (`v3.x` Bearer Token preferred, `v2.x` Session Cookie fallback).
   - If the user requested `Mode A` but Step 1 detects an existing `3x-ui`, **STOP immediately and ask for confirmation** — never overwrite an existing installation.
2. **Mode A — Hardened Fresh `3x-ui` Defaults**:
   - **NEVER** expose `3x-ui`'s default `admin` / `admin` credentials or raw panel port (`2053`) to the public internet (`0.0.0.0:2053`).
   - Always bind the `3x-ui` admin port strictly to `127.0.0.1` or an internal Docker bridge network, and initialize a random panel sub-path (`-webBasePath`) and strong credentials before exposing any service.
   - For no-Docker host installs, review the official `3x-ui` installation script/release from `https://github.com/MHSanaei/3x-ui` and obtain user confirmation before running it.
3. **Loopback-Only Portal Origin Binding**:
   - Bind `3x-ui-portal` strictly to `127.0.0.1:8080` (never expose raw HTTP `0.0.0.0:8080` to the public internet).
   - Terminate HTTPS TLS via Nginx or Caddy in front of `127.0.0.1:8080`.
4. **Strong Secrets & Zero Cleartext Echo**:
   - Always generate a cryptographically random `PORTAL_JWT_SECRET` using `openssl rand -hex 32`. **Never** keep placeholder values from `.env.example`.
   - **NEVER** print raw `3x-ui` passwords, API tokens, private keys, or `PORTAL_JWT_SECRET` to stdout, logs, or your final handover message.
5. **Confirm Before Touching Reverse Proxies / Certificates**:
   - Show the exact Nginx/Caddy server block (and any ACME/Certbot plan) and obtain explicit user confirmation before writing files or reloading services.

---

## Step 1 — Read-Only Environment Discovery & Mode Decision

Run **read-only** commands only to inventory the target host:

```bash
# OS, kernel, and CPU architecture
uname -a && cat /etc/os-release 2>/dev/null | head -n 5

# Available runtimes (Docker Compose preferred; Go 1.26+ & Node.js 22+ for single-binary fallback)
command -v docker && docker compose version 2>/dev/null || true
command -v go && go version || true
command -v node && node -v && npm -v || true

# Check port availability (8080 portal, 2053 default 3x-ui admin, 80/443 HTTPS proxy)
ss -ltnp 2>/dev/null | grep -E ':(80|443|2053|8080)\b' || netstat -ltn 2>/dev/null | grep -E ':(80|443|2053|8080)\b' || true

# Detect existing reverse proxies
command -v nginx && nginx -v 2>&1 || true
command -v caddy && caddy version 2>/dev/null || true

# Detect whether 3x-ui is already installed/running (strictly read-only)
systemctl status x-ui --no-pager 2>/dev/null | head -n 12 || true
docker ps -a --format 'table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}' 2>/dev/null | grep -iE '3x-ui|x-ui' || true
```

### Route to the Right Mode (Confirm with User)

| Discovery Result | Recommended Mode | Next Step |
| --- | --- | --- |
| **No `3x-ui` found** on host or Docker | **Mode A — Fresh `3x-ui` + `3x-ui-portal`** | Confirm with user, then follow **Mode A** below |
| **Existing `3x-ui` detected** (systemd or Docker) | **Mode B — Zero-Intrusion Attach** | Confirm with user, then skip straight to **Mode B** |
| User asked for Mode A, **but `3x-ui` already exists** | **Pause & Ask** | Never overwrite existing `3x-ui`; confirm whether to switch to **Mode B** |

---

## Mode A — Fresh Initialization from Scratch (`3x-ui` + `3x-ui-portal`)

Use this mode **only** when the target machine has no existing `3x-ui` installation and the user confirmed fresh initialization.

### Option A1 — Docker Compose Shared-Network Co-Orchestration (Recommended)

Runs official `ghcr.io/mhsanaei/3x-ui:latest` and `3x-ui-portal` together on a private bridge network (`portal_internal`). The `3x-ui` admin port (`2053`) is bound strictly to `127.0.0.1:2053` (or omitted for internal-only access) so it is never exposed publicly.

1. **Clone `3x-ui-portal`**:
   ```bash
   mkdir -p /opt/3x-ui-portal
   cd /opt/3x-ui-portal
   git clone https://github.com/SCIYYDy/3x-ui-portal.git .
   ```

2. **Create `/opt/3x-ui-portal/docker-compose.fresh.yml`**:
   ```yaml
   services:
     3x-ui:
       image: ghcr.io/mhsanaei/3x-ui:latest
       container_name: 3x-ui
       restart: unless-stopped
       environment:
         XRAY_VMESS_AEAD_FORCED: "false"
         XUI_ENABLE_FAIL2BAN: "true"
       ports:
         # Admin panel bound to loopback ONLY (reach via SSH tunnel if needed; never public 0.0.0.0:2053)
         # Remove this mapping entirely if you only want container-internal access from 3x-ui-portal.
         - "127.0.0.1:2053:2053"
         # Publish proxy inbound ports explicitly here as you create them (e.g. "8443:8443/tcp", "8443:8443/udp"),
         # OR use host networking with `x-ui setting -listenIP 127.0.0.1` if you need dynamic inbound ports.
       volumes:
         - xui_db:/etc/x-ui
         - xui_cert:/root/cert
       networks:
         - portal_internal

     3x-ui-portal:
       build: .
       image: 3x-ui-portal:latest
       container_name: 3x-ui-portal
       restart: unless-stopped
       depends_on:
         - 3x-ui
       ports:
         - "127.0.0.1:8080:8080"
       env_file:
         - .env
       environment:
         PORTAL_LISTEN: ":8080"
         PORTAL_DATA_DIR: "/data"
       volumes:
         # Must stay a named volume (or host dir chowned to 10001:10001 for non-root user `portal`)
         - portal_data:/data
       networks:
         - portal_internal

   volumes:
     xui_db:
     xui_cert:
     portal_data:

   networks:
     portal_internal:
       driver: bridge
   ```

3. **Start & immediately harden the fresh `3x-ui` container** (eliminating default `admin/admin` and setting a random panel sub-path before starting the portal):
   ```bash
   docker compose -f docker-compose.fresh.yml up -d 3x-ui
   sleep 3

   # Generate strong credentials & random sub-path without printing secrets to stdout
   XUI_USER="xuiadmin"
   XUI_PASS="$(openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | head -c 24)"
   XUI_PATH="panel-$(openssl rand -hex 6)"

   docker exec 3x-ui /app/x-ui setting \
     -username "${XUI_USER}" \
     -password "${XUI_PASS}" \
     -webBasePath "/${XUI_PATH}" >/dev/null

   # Restart ONLY this freshly created 3x-ui container so hardened settings take effect
   docker compose -f docker-compose.fresh.yml restart 3x-ui
   sleep 3

   # Mint a v3 Bearer API Token for 3x-ui-portal (capture directly into variable; do NOT echo)
   XUI_API_TOKEN="$(docker exec 3x-ui /app/x-ui setting -getApiToken -tokenName portal -tokenScope admin | tail -n 1 | tr -d '\r\n')"
   ```
   > **Credential hygiene**: If the user needs the fresh `3x-ui` admin login later, either let the user supply their own password interactively or store it inside a root-only `0600` file (e.g. `/root/.3x-ui-initial-creds`) and report only the file path — never print cleartext passwords or tokens in chat/logs.

4. **Write `chmod 600 /opt/3x-ui-portal/.env` and start `3x-ui-portal`**:
   ```bash
   JWT_SECRET="$(openssl rand -hex 32)"
   install -m 0600 /dev/null /opt/3x-ui-portal/.env
   cat > /opt/3x-ui-portal/.env <<EOF
   PORTAL_LISTEN=:8080
   PORTAL_DATA_DIR=/data
   PORTAL_PUBLIC_BASE_URL=https://${PORTAL_DOMAIN}
   PORTAL_JWT_SECRET=${JWT_SECRET}
   PORTAL_COOKIE_SECURE=true
   PORTAL_TRUST_PROXY=true
   PORTAL_SYNC_INTERVAL=60
   PORTAL_PROBE_INTERVAL=120
   PORTAL_XUI_BASE_URL=http://3x-ui:2053/${XUI_PATH}
   PORTAL_XUI_AUTH_MODE=bearer
   PORTAL_XUI_API_TOKEN=${XUI_API_TOKEN}
   PORTAL_XUI_API_VERSION=v3
   PORTAL_XUI_INSECURE=false
   EOF

   # Leave PORTAL_ADMIN_USER / PORTAL_ADMIN_PASS blank so the user creates the portal admin via /setup
   docker compose -f docker-compose.fresh.yml up -d --build 3x-ui-portal
   docker compose -f docker-compose.fresh.yml ps
   ```

> **Next step after Option A1**: Jump to **Step 4 — HTTPS Reverse Proxy Configuration**.

---

### Option A2 — No-Docker Fallback (Official Host `3x-ui` + Single Binary `3x-ui-portal` via `systemd`)

Use this fallback when Docker is unavailable (requires **Go 1.26+** and **Node.js 22+** to build `3x-ui-portal`).

1. **Install official `3x-ui` on the host (review & confirm first)**:
   - Official repository: `https://github.com/MHSanaei/3x-ui`
   - Download the official installer script (or official release tarball from GitHub Releases) to a temporary path, inspect it, and **ask the user to confirm** before executing:
     ```bash
     # Inspect before running (never blindly pipe unreviewed scripts)
     curl -fsSL https://raw.githubusercontent.com/MHSanaei/3x-ui/master/install.sh -o /tmp/install-3x-ui.sh
     less /tmp/install-3x-ui.sh
     # After user confirmation:
     bash /tmp/install-3x-ui.sh
     rm -f /tmp/install-3x-ui.sh
     ```
2. **Immediately lock down the fresh host `3x-ui` instance** (strong password, random sub-path, loopback-only listen IP):
   ```bash
   XUI_USER="xuiadmin"
   XUI_PASS="$(openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | head -c 24)"
   XUI_PATH="panel-$(openssl rand -hex 6)"

   x-ui setting \
     -username "${XUI_USER}" \
     -password "${XUI_PASS}" \
     -port 2053 \
     -webBasePath "/${XUI_PATH}" \
     -listenIP 127.0.0.1 >/dev/null

   systemctl restart x-ui
   XUI_API_TOKEN="$(x-ui setting -getApiToken -tokenName portal -tokenScope admin | tail -n 1 | tr -d '\r\n')"
   ```
3. **Build and deploy `3x-ui-portal` as a hardened `systemd` service**:
   - Follow **Option B2 (Single Static Binary + `systemd`)** below, setting:
     - `PORTAL_XUI_BASE_URL=http://127.0.0.1:2053/${XUI_PATH}`
     - `PORTAL_XUI_AUTH_MODE=bearer`
     - `PORTAL_XUI_API_TOKEN=${XUI_API_TOKEN}`
     - `PORTAL_XUI_API_VERSION=v3`

> **Next step after Option A2**: Jump to **Step 4 — HTTPS Reverse Proxy Configuration**.

---

## Mode B — Zero-Intrusion Attach to Existing `3x-ui`

Use this mode whenever `3x-ui` is already installed and running. **Do NOT modify, stop, or restart the existing `3x-ui` service, its Xray inbounds, or `x-ui.db`.**

### Step B1 — Read-Only Inspection & Safe API Credentials

If `XUI_PANEL_URL` was not provided, inspect the listening port and sub-path read-only (never restart `3x-ui`):
- Host systemd: `x-ui setting -show`
- Docker: `docker exec <xui-container> /app/x-ui setting -show`

Then obtain API credentials:

1. **Preferred (`3x-ui v3.x` Bearer API Token — CSRF-free, non-disruptive)**:
   - Host-installed `3x-ui`:
     ```bash
     x-ui setting -getApiToken -tokenName portal -tokenScope admin
     ```
   - Docker-installed `3x-ui`:
     ```bash
     docker exec <xui-container> /app/x-ui setting -getApiToken -tokenName portal -tokenScope admin
     ```
   - Configure:
     - `PORTAL_XUI_AUTH_MODE=bearer`
     - `PORTAL_XUI_API_TOKEN=<generated-token>` *(write directly to `0600` env file; never echo)*
     - `PORTAL_XUI_API_VERSION=auto` (or `v3`)
2. **Fallback (`3x-ui v2.x` or Session Authentication)**:
   - Ask the user for their `3x-ui` credentials, **or** leave `PORTAL_XUI_*` blank so the user enters them directly in the web Admin Console at `/admin/settings` after `/setup`.
   - Configure:
     - `PORTAL_XUI_AUTH_MODE=session`
     - `PORTAL_XUI_USERNAME=<username>`
     - `PORTAL_XUI_PASSWORD=<password>`
     - `PORTAL_XUI_API_VERSION=auto` (or `v2`)
3. If the existing `3x-ui` panel uses a self-signed HTTPS certificate, set `PORTAL_XUI_INSECURE=true`.

---

### Step B2 — Deploy `3x-ui-portal` Only

Choose **Option B1 (Docker Compose — Recommended)** when Docker + Docker Compose are available; otherwise use **Option B2 (Single Static Binary + `systemd`)**.

#### Option B1 — Docker Compose Deployment (Preferred)

```bash
mkdir -p /opt/3x-ui-portal
cd /opt/3x-ui-portal
git clone https://github.com/SCIYYDy/3x-ui-portal.git .
```

Create `.env` (`chmod 600 .env`) with `PORTAL_JWT_SECRET=$(openssl rand -hex 32)`, your `PORTAL_PUBLIC_BASE_URL`, and `PORTAL_XUI_*` settings, leaving `PORTAL_ADMIN_USER` and `PORTAL_ADMIN_PASS` blank so the user finishes admin setup via `/setup`.

Create `docker-compose.override.yml` to enforce loopback-only binding (`127.0.0.1:8080:8080`) and clean `3x-ui` reachability:

- **Note on `/data` permissions**: The official `Dockerfile` runs as non-root user `portal` (UID `10001`). Always keep the named volume `portal_data:/data` from `docker-compose.yml` (or `chown -R 10001:10001` if a host bind mount is explicitly requested).
- **Note on reaching existing `3x-ui` from Docker**:
  - If `3x-ui` runs in a Docker container on a shared bridge network, attach `3x-ui-portal` to that external network and use `http://<xui-container>:<port><subpath>`.
  - If `3x-ui` listens on host `127.0.0.1`, use `network_mode: host` (with `PORTAL_LISTEN=127.0.0.1:8080`, removing `ports:`) so `http://127.0.0.1:<port>` works without reconfiguring `3x-ui`.
  - If `3x-ui` listens on host `0.0.0.0`, you can keep bridge mode with `extra_hosts: ["host.docker.internal:host-gateway"]`.
- **Note on L3 Conntrack in Docker** (only if enabling `network_mode: host` + L3 host connection accounting): because the official image defaults to non-root `USER portal` (`10001`), adding `cap_add: [NET_ADMIN]` alone only sets `CapBnd` (`CapEff=0`), and `setcap +ep` must NOT be used on the binary (it causes `EPERM` when `NET_ADMIN` is absent). Configure `user: "0:0"`, `cap_drop: [ALL]`, and `cap_add: [NET_ADMIN, SETUID, SETGID]` so `/usr/local/bin/docker-entrypoint.sh` drops privileges via `setpriv` to `portal` (`10001:10001`) keeping only ambient `CAP_NET_ADMIN` (see `docs/deployment-guide.md` §4.1).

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

#### Option B2 — Single Static Binary + `systemd` Fallback (No Docker)

Requires **Go 1.26+** and **Node.js 22+**:

```bash
mkdir -p /opt/3x-ui-portal
cd /opt/3x-ui-portal
git clone https://github.com/SCIYYDy/3x-ui-portal.git .
make all
install -m 0755 bin/3x-ui-portal /usr/local/bin/3x-ui-portal
```

Create dedicated non-root system user, data directory, and `0600` environment file:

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
#   PORTAL_XUI_INSECURE=false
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

## Complete Environment Variables Reference (All 25 Variables)

Exact match with [`internal/config/config.go`](../internal/config/config.go):

| Variable | Default / Recommended | Notes |
| --- | --- | --- |
| `PORTAL_LISTEN` | `:8080` *(Docker)* / `127.0.0.1:8080` *(systemd)* | Origin HTTP listen address |
| `PORTAL_DATA_DIR` | `/data` *(Docker)* / `/var/lib/3x-ui-portal` *(systemd)* | Base directory for SQLite DB & installers |
| `PORTAL_DB_PATH` | `<PORTAL_DATA_DIR>/portal.db` | Optional custom SQLite file path |
| `PORTAL_DOWNLOADS_DIR` | `<PORTAL_DATA_DIR>/downloads` | Optional custom installer storage directory |
| `PORTAL_RULESETS_DIR` | `<PORTAL_DATA_DIR>/rulesets` | Optional custom cache directory for self-hosted Clash rulesets |
| `PORTAL_PUBLIC_BASE_URL` | `https://<PORTAL_DOMAIN>` | Public URL for `/sub/:token` & invite links |
| `PORTAL_JWT_SECRET` | `$(openssl rand -hex 32)` | Strong 64-char hex signing secret (auto-generated if empty) |
| `PORTAL_SESSION_TTL_HOURS` | `6` | Login session TTL in hours (range `1`–`720`, default `6`) |
| `PORTAL_COOKIE_SECURE` | `true` *(behind HTTPS)* | Default `false`; set `true` over HTTPS |
| `PORTAL_TRUST_PROXY` | `true` | Trusts `CF-Connecting-IP` / `X-Forwarded-For` / `X-Real-IP` |
| `PORTAL_SYNC_INTERVAL` | `60` | Multi-inbound traffic sync interval in seconds (min `5`) |
| `PORTAL_PROBE_INTERVAL` | `120` | Single-node TCP/TLS probe interval in seconds (min `10`) |
| `PORTAL_TRAFFIC_SAMPLE_INTERVAL` | `300` | Host NIC traffic monitor sampling interval in seconds (default `300`, min `30`) |
| `PORTAL_ACCESS_LOG_PATH` | *(empty)* | Optional read-only Nginx/Caddy access log path for reverse-proxy source IP attribution |
| `PORTAL_CONNTRACK_MODE` | `auto` | Linux `nf_conntrack` connection-destroy accounting mode (`auto` \| `off`) |
| `PORTAL_HONEYPOT_STATUS_PATH` | `<PORTAL_DATA_DIR>/honeypot-status.json` | Optional read-only JSON snapshot path exported by host `scripts/honeypot-nft.sh` (requires no extra portal privileges; zero firewall writes) |
| `PORTAL_ADMIN_USER` | *(leave blank)* | Leave blank to use `/setup` web wizard |
| `PORTAL_ADMIN_PASS` | *(leave blank)* | Leave blank to use `/setup` web wizard |
| `PORTAL_XUI_BASE_URL` | `<XUI_PANEL_URL>` | Supports sub-paths, e.g. `http://3x-ui:2053/panel-path` |
| `PORTAL_XUI_AUTH_MODE` | `bearer` *(v3)* / `session` *(default)* | Prefer `bearer` on `3x-ui v3.x` |
| `PORTAL_XUI_API_TOKEN` | *(redacted)* | Required when `PORTAL_XUI_AUTH_MODE=bearer` |
| `PORTAL_XUI_USERNAME` | *(redacted)* | Used when `PORTAL_XUI_AUTH_MODE=session` |
| `PORTAL_XUI_PASSWORD` | *(redacted)* | Used when `PORTAL_XUI_AUTH_MODE=session` |
| `PORTAL_XUI_API_VERSION` | `auto` | `auto` \| `v3` \| `v2` |
| `PORTAL_XUI_INSECURE` | `false` | Set `true` only for self-signed `3x-ui` panel TLS |

---

## Step 4 — HTTPS Reverse Proxy Configuration (Confirm Before Applying)

Detect whether **Nginx** or **Caddy** is active (or ask the user which reverse proxy / TLS certificate workflow to install if none exists). **Always show the exact config block and get confirmation before writing or reloading.**

### Nginx Minimal Config (`/etc/nginx/sites-available/3x-ui-portal.conf`)

```nginx
server {
    listen 443 ssl http2;
    server_name portal.example.com;

    # Point to your TLS certificate (e.g. Certbot / acme.sh)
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

## Step 5 — End-to-End Verification, Handover & Mode-Aware Rollback

Run these verification checks and report the results (**never echo raw passwords, tokens, or `PORTAL_JWT_SECRET`**):

```bash
# 1. Local origin health check (must return HTTP 200 {"status":"ok"})
curl -fsS http://127.0.0.1:8080/healthz && echo ""

# 2. Setup wizard readiness (must return HTTP 200 JSON)
curl -fsS http://127.0.0.1:8080/api/setup/status && echo ""

# 3. Public HTTPS check (if TLS reverse proxy was configured)
curl -fsSI "https://${PORTAL_DOMAIN}/healthz" | head -n 5

# 4. Exposure check: verify 8080 (and 2053 in Mode A) are NOT bound to 0.0.0.0
ss -ltnp 2>/dev/null | grep -E ':(2053|8080)\b' || true

# 5. Mode-specific 3x-ui check:
#    - Mode A: confirm both 3x-ui and 3x-ui-portal are healthy (`docker compose -f docker-compose.fresh.yml ps` or `systemctl is-active x-ui 3x-ui-portal`)
#    - Mode B: confirm existing 3x-ui uptime/status is untouched and running normally
```

### Final Handover Output Template

Provide the user with:

1. **First-Run Setup URL**: `https://<PORTAL_DOMAIN>/setup` to create the initial portal admin account.
2. **Next Actions (Mode-Specific)**:
   - **Mode A (Fresh `3x-ui` + Portal)**:
     - After `/setup`, open **Admin Console → Settings** and click **Test Connection** to confirm `3x-ui` v3 Bearer API connectivity.
     - Create your **first proxy inbound** (e.g. `VLESS + REALITY` or `VLESS + WS + TLS`) directly inside `3x-ui-portal` at **`/admin/inbounds`** (or via SSH tunnel `ssh -L 2053:127.0.0.1:2053 <host>` to access the `3x-ui` panel locally). If using Docker bridge mode, ensure the chosen inbound port is published in `docker-compose.fresh.yml`.
     - Create a zero-payment team plan, generate invite codes, and onboard your team.
   - **Mode B (Attach to Existing `3x-ui`)**:
     - After `/setup`, open **Admin Console → Settings** and click **Test Connection** (or enter `3x-ui` credentials if left blank).
     - Bind existing inbounds to a zero-payment team plan, generate invite codes, and onboard your team.
3. **Verification Summary**: Confirm `/healthz` `200 OK`, HTTPS reachable, non-public admin/origin binding verified, and (in Mode B) existing `3x-ui` untouched.
4. **Common Operations**:
   - Mode A Docker: `cd /opt/3x-ui-portal && docker compose -f docker-compose.fresh.yml logs -f --tail=100`
   - Mode B Docker: `cd /opt/3x-ui-portal && docker compose logs -f --tail=100` / `git pull && docker compose up -d --build`
   - systemd: `journalctl -u 3x-ui-portal -f` / `systemctl restart 3x-ui-portal`
5. **Mode-Specific One-Command Clean Rollback / Removal**:
   - **Mode B Rollback (Zero impact on existing `3x-ui`, Xray inbounds, or `x-ui.db`)**:
     - Docker:
       ```bash
       cd /opt/3x-ui-portal && docker compose down -v
       ```
     - systemd:
       ```bash
       systemctl disable --now 3x-ui-portal && rm -f /etc/systemd/system/3x-ui-portal.service /usr/local/bin/3x-ui-portal /etc/3x-ui-portal.env && systemctl daemon-reload
       ```
     - Remove the portal Nginx/Caddy snippet and reload the reverse proxy.
   - **Mode A Rollback (Fresh `3x-ui` + Portal)**:
     - **Remove portal only (keep freshly installed `3x-ui`)**:
       ```bash
       cd /opt/3x-ui-portal && docker compose -f docker-compose.fresh.yml rm -sf 3x-ui-portal && docker volume rm 3x-ui-portal_portal_data
       ```
     - **Full teardown** (**WARNING**: this permanently removes BOTH `3x-ui-portal` AND the freshly created `3x-ui` instance, its `x-ui.db`, and all newly created inbounds):
       - Docker:
         ```bash
         cd /opt/3x-ui-portal && docker compose -f docker-compose.fresh.yml down -v
         ```
       - Host systemd:
         ```bash
         systemctl disable --now 3x-ui-portal && rm -f /etc/systemd/system/3x-ui-portal.service /usr/local/bin/3x-ui-portal /etc/3x-ui-portal.env && systemctl daemon-reload
         # Only if you also want to uninstall the freshly installed host 3x-ui:
         x-ui uninstall
         ```
     - Remove the portal Nginx/Caddy snippet and reload the reverse proxy.
