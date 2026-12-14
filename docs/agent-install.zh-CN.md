# 3x-ui-portal — AI Agent 一键安装与配置操作手册

> **适用对象**：具备终端/SSH 能力的 AI Agent（**Claude Code**、**Codex**、**Cursor**、**OpenClaw**、**Antigravity** 等）。
> **目标**：在已有 [`3x-ui`](https://github.com/MHSanaei/3x-ui) 的服务器上，以**零侵入、零停机**的方式安全部署并验收 [`SCIYYDy/3x-ui-portal`](https://github.com/SCIYYDy/3x-ui-portal)。
> **语言**：[English](./agent-install.md) | 简体中文

---

## 0. 用户参数与确认原则

在执行任何变更命令前，先读取用户在消息中提供的参数：

- `TARGET_ENV`：目标服务器 SSH 别名 / `user@host`，或 `local`（留空则默认先在当前环境只读检查）
- `PORTAL_DOMAIN`：门户对外 HTTPS 域名（例如 `portal.example.com`）
- `XUI_PANEL_URL`：已有 `3x-ui` 面板地址，支持子路径（例如 `http://127.0.0.1:2053/panel-path`）

> **若上述任一参数留空或不明确**：
> 请先执行 **步骤 1（只读环境盘点）**，将探测结果整理为简明清单，**向用户确认缺失参数和具体部署方案后再动手修改或启动服务**。

---

## 强制安全护栏（必须严格遵守）

1. **绝不侵入或破坏现有 `3x-ui`**：
   - **严禁**修改、覆盖、停止或重启现有正在运行的 `3x-ui` 服务/容器、Xray 内核、现有代理入站或 SQLite 数据库（`x-ui.db`）。
   - `3x-ui-portal` **仅通过官方 REST API**（`v3.x` Bearer Token 或 `v2.x` Session Cookie）与 `3x-ui` 交互。
2. **源站仅绑定回环地址**：
   - `3x-ui-portal` 仅监听或映射到 `127.0.0.1:8080`，**绝不**将未加密的 `8080` 端口或 `3x-ui` 管理端口直接裸露到公网 `0.0.0.0`。
   - 统一通过前置 Nginx 或 Caddy 终止 HTTPS TLS 后反代至 `127.0.0.1:8080`。
3. **强随机密钥与零凭据回显**：
   - 必须使用 `openssl rand -hex 32` 生成强随机 `PORTAL_JWT_SECRET`，**严禁**沿用 `.env.example` 中的占位字符串。
   - **严禁**在标准输出、日志或最终交付总结中回显 API Token、登录密码、私钥或 `PORTAL_JWT_SECRET`。
4. **反代变更前先展示并确认**：
   - 修改现有 Nginx / Caddy 配置前，先展示最小化增量配置块，经用户确认后再写入并平滑重载。

---

## 步骤 1 — 只读环境盘点

仅执行**只读**探测命令，掌握目标主机环境：

```bash
# 操作系统、内核与 CPU 架构
uname -a && cat /etc/os-release 2>/dev/null | head -n 5

# 检查可用运行环境（优先 Docker Compose；无 Docker 时回退 Go 1.26+ & Node.js 22+ 单二进制构建）
command -v docker && docker compose version 2>/dev/null || true
command -v go && go version || true
command -v node && node -v && npm -v || true

# 检查端口占用（8080 为门户默认端口，80/443 为反代端口）
ss -ltnp 2>/dev/null | grep -E ':(80|443|8080)\b' || netstat -ltn 2>/dev/null | grep -E ':(80|443|8080)\b' || true

# 检测已有反向代理
command -v nginx && nginx -v 2>&1 || true
command -v caddy && caddy version 2>/dev/null || true

# 只读探测现有 3x-ui 运行方式
systemctl status x-ui --no-pager 2>/dev/null | head -n 12 || true
docker ps --format 'table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}' 2>/dev/null | grep -iE '3x-ui|x-ui' || true
```

若用户未提供 `XUI_PANEL_URL`，可通过只读命令查看 `3x-ui` 监听端口与路径（宿主机安装用 `x-ui setting -show`，Docker 安装用 `docker exec <xui容器名> /app/x-ui setting -show`，**严禁重启 `3x-ui`**）并与用户核对确认。

---

## 步骤 2 — 安全获取 `3x-ui` API 对接凭据

1. **推荐方式（`3x-ui v3.x` Bearer API Token，免 CSRF、无侵入）**：
   - 宿主机 `systemd` 版 `3x-ui`：
     ```bash
     x-ui setting -getApiToken -tokenName portal -tokenScope admin
     ```
   - Docker 版 `3x-ui`：
     ```bash
     docker exec <xui容器名> /app/x-ui setting -getApiToken -tokenName portal -tokenScope admin
     ```
   - 对应环境变量：
     - `PORTAL_XUI_AUTH_MODE=bearer`
     - `PORTAL_XUI_API_TOKEN=<生成的 Token>`
     - `PORTAL_XUI_API_VERSION=auto`（或 `v3`）
2. **兼容回退（`3x-ui v2.x` 或 Session 登录认证）**：
   - 引导用户提供 `3x-ui` 管理员账密，或将 `PORTAL_XUI_*` 留空，待部署完成后由用户在网页后台 `/admin/settings` 中直接填写并测试连通。
   - 对应环境变量：
     - `PORTAL_XUI_AUTH_MODE=session`
     - `PORTAL_XUI_USERNAME=<面板用户名>`
     - `PORTAL_XUI_PASSWORD=<面板密码>`
     - `PORTAL_XUI_API_VERSION=auto`（或 `v2`）
3. 若 `3x-ui` 面板使用自签 HTTPS 证书，请将 `PORTAL_XUI_INSECURE=true`。

---

## 步骤 3 — 自动部署 `3x-ui-portal`

若目标主机已安装 Docker 与 Docker Compose，优先执行 **方案 A（Docker Compose）**；否则执行 **方案 B（Go 单二进制 + `systemd` 守护）**。

### 核心环境变量核对表（与 `internal/config/config.go` 源码完全一致）

| 环境变量 | 推荐值 | 说明 |
| --- | --- | --- |
| `PORTAL_LISTEN` | `:8080`（Docker）或 `127.0.0.1:8080`（systemd） | 源站 HTTP 监听地址 |
| `PORTAL_DATA_DIR` | `/data`（Docker）或 `/var/lib/3x-ui-portal`（systemd） | 存放 `portal.db` 与 `downloads/` |
| `PORTAL_PUBLIC_BASE_URL` | `https://<PORTAL_DOMAIN>` | 对外域名，用于拼接订阅与邀请链接 |
| `PORTAL_JWT_SECRET` | `$(openssl rand -hex 32)` | 强随机 64 位十六进制会话签名密钥 |
| `PORTAL_COOKIE_SECURE` | `true` | HTTPS 反代场景必须开启 |
| `PORTAL_TRUST_PROXY` | `true` | 信任 `CF-Connecting-IP` / `X-Forwarded-For` / `X-Real-IP` |
| `PORTAL_SYNC_INTERVAL` | `60` | 多入站流量聚合与状态检查周期（秒，最低 `5`） |
| `PORTAL_PROBE_INTERVAL` | `120` | 单机节点实时探活周期（秒，最低 `10`） |
| `PORTAL_ADMIN_USER` / `PORTAL_ADMIN_PASS` | *（留空）* | 留空后访问 `/setup` 由用户安全创建首个管理员 |
| `PORTAL_XUI_BASE_URL` | `<XUI_PANEL_URL>` | 支持带子路径地址，如 `http://127.0.0.1:2053/panel-path` |
| `PORTAL_XUI_AUTH_MODE` | `bearer` 或 `session` | `3x-ui v3.x` 优先使用 `bearer` |
| `PORTAL_XUI_API_TOKEN` | *（已脱敏）* | `bearer` 模式必填 |
| `PORTAL_XUI_API_VERSION` | `auto` | `auto` \| `v3` \| `v2` |
| `PORTAL_XUI_INSECURE` | `false` | 仅在 `3x-ui` 面板使用自签证书时设为 `true` |

---

### 方案 A — Docker Compose 部署（推荐）

```bash
mkdir -p /opt/3x-ui-portal
cd /opt/3x-ui-portal
git clone https://github.com/SCIYYDy/3x-ui-portal.git .
```

创建 `.env`（执行 `chmod 600 .env`），使用 `openssl rand -hex 32` 写入 `PORTAL_JWT_SECRET`，并将 `PORTAL_ADMIN_USER` / `PORTAL_ADMIN_PASS` 留空以便通过 `/setup` 向导初始化。

创建 `docker-compose.override.yml`，确保宿主机仅绑定 `127.0.0.1:8080` 且安全连通 `3x-ui`：

- **数据卷权限提示**：官方 `Dockerfile` 以非 root 用户 `portal`（UID `10001`）运行，请保持使用 `docker-compose.yml` 中的 Docker 命名卷 `portal_data:/data`（若确需绑定宿主机目录，须先 `chown -R 10001:10001`）。
- **容器访问 `3x-ui` 提示**：
  - 若 `3x-ui` 也在 Docker 中运行，建议将 `3x-ui-portal` 加入同一自定义桥接网络，直接填写 `http://<xui容器名>:<端口><子路径>`。
  - 若 `3x-ui` 运行在宿主机且监听 `127.0.0.1`，可在不改动 `3x-ui` 的前提下为 `3x-ui-portal` 配置 `network_mode: host` 并设 `PORTAL_LISTEN=127.0.0.1:8080`（同时移除 `ports:` 映射）；若 `3x-ui` 监听 `0.0.0.0`，则使用 `extra_hosts: ["host.docker.internal:host-gateway"]`。

最小 `docker-compose.override.yml` 示例（默认桥接 + 仅本机回环暴露）：

```yaml
services:
  3x-ui-portal:
    ports: !override
      - "127.0.0.1:8080:8080"
```

构建并启动：

```bash
docker compose up -d --build
docker compose ps
```

---

### 方案 B — Go 单二进制 + `systemd` 守护（无 Docker 环境回退）

前置依赖：**Go 1.26+**、**Node.js 22+**。

```bash
mkdir -p /opt/3x-ui-portal
cd /opt/3x-ui-portal
git clone https://github.com/SCIYYDy/3x-ui-portal.git .
make all
install -m 0755 bin/3x-ui-portal /usr/local/bin/3x-ui-portal
```

创建专用非 root 系统账号、持久化目录与权限受限的环境文件：

```bash
id -u portal >/dev/null 2>&1 || useradd --system --no-create-home --shell /usr/sbin/nologin portal
mkdir -p /var/lib/3x-ui-portal/downloads
chown -R portal:portal /var/lib/3x-ui-portal

install -m 0600 -o root -g portal /dev/null /etc/3x-ui-portal.env
# 写入 /etc/3x-ui-portal.env：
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

创建 `/etc/systemd/system/3x-ui-portal.service`：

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

启用并启动服务：

```bash
systemctl daemon-reload
systemctl enable --now 3x-ui-portal
systemctl status 3x-ui-portal --no-pager
```

---

## 步骤 4 — HTTPS 反向代理配置（先确认再应用）

根据步骤 1 的探测结果选择已有 Nginx 或 Caddy，先向用户展示最小化配置并确认后再写入重载。

### Nginx 最小反代配置（`/etc/nginx/sites-available/3x-ui-portal.conf`）

```nginx
server {
    listen 443 ssl http2;
    server_name portal.example.com;

    # 替换为已有 TLS 证书路径（如 Certbot / acme.sh）
    ssl_certificate     /etc/letsencrypt/live/portal.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/portal.example.com/privkey.pem;

    # 匹配门户本地安装包 512 MB 上传上限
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

校验并平滑重载：`nginx -t && systemctl reload nginx`。

### Caddy 最小反代配置（`/etc/caddy/Caddyfile`）

```caddyfile
portal.example.com {
    reverse_proxy 127.0.0.1:8080 {
        header_up X-Real-IP {remote_host}
    }
}
```

校验并平滑重载：`caddy validate --config /etc/caddy/Caddyfile && systemctl reload caddy`。

---

## 步骤 5 — 端到端验收与交付

逐项验证以下检查点（全程**不要回显敏感凭据**）：

```bash
# 1. 本机源站健康检查（应返回 HTTP 200 {"status":"ok"}）
curl -fsS http://127.0.0.1:8080/healthz && echo ""

# 2. 初始化向导状态检查（应返回 HTTP 200 JSON）
curl -fsS http://127.0.0.1:8080/api/setup/status && echo ""

# 3. 公网 HTTPS 入口验证（若已配置反代）
curl -fsSI "https://${PORTAL_DOMAIN}/healthz" | head -n 5

# 4. 核实原有 3x-ui 未被重启且代理服务保持运行
```

### 最终交付输出清单

向用户清晰汇总以下信息（不含任何明文密钥或密码）：
1. **首次初始化地址**：`https://<PORTAL_DOMAIN>/setup`（创建首个管理员账号后，前往 **系统设置** 测试 `3x-ui` 连通性，即可创建套餐与邀请码）。
2. **验收结论**：`/healthz` 返回 `200 OK`、HTTPS 页面可正常访问、现有 `3x-ui` 零受影响。
3. **常用运维命令**：
   - Docker：`cd /opt/3x-ui-portal && docker compose logs -f --tail=100` / `git pull && docker compose up -d --build`
   - systemd：`journalctl -u 3x-ui-portal -f` / `systemctl restart 3x-ui-portal`
4. **一键回滚 / 无痕移除命令**（完全不影响 `3x-ui`）：
   - Docker：
     ```bash
     cd /opt/3x-ui-portal && docker compose down -v
     ```
   - systemd：
     ```bash
     systemctl disable --now 3x-ui-portal && rm -f /etc/systemd/system/3x-ui-portal.service /usr/local/bin/3x-ui-portal /etc/3x-ui-portal.env && systemctl daemon-reload
     ```
   - 移除对应 Nginx / Caddy 站点配置并重载即可彻底恢复原状。
