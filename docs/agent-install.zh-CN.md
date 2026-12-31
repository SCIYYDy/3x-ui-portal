# 3x-ui-portal — AI Agent 一键安装与配置操作手册

> **适用对象**：具备终端 / SSH 能力的 AI Agent（**Claude Code**、**Codex**、**Cursor**、**OpenClaw**、**Antigravity** 等）。
> **目标**：按目标主机实际状态，安全、规范地完成 [`SCIYYDy/3x-ui-portal`](https://github.com/SCIYYDy/3x-ui-portal) 的部署与验收，原生支持两种模式：
> - **模式 A（从 0 全新初始化）**：目标机尚未安装 `3x-ui` 时，一站式部署并安全加固全新 [`3x-ui`](https://github.com/MHSanaei/3x-ui) + `3x-ui-portal`。
> - **模式 B（已有 `3x-ui` 零侵入挂载）**：目标机已有 `3x-ui` 时，以**零侵入、零停机**方式挂载 `3x-ui-portal`，绝不触碰在线节点与 `x-ui.db`。
>
> **语言**：[English](./agent-install.md) | 简体中文

---

## 0. 用户参数与确认原则

在执行任何变更命令前，先读取用户在消息中提供的参数：

- `DEPLOY_MODE`：部署模式 — `fresh`（从 0 全新初始化 `3x-ui` + 门户）或 `attach`（零侵入挂载已有 `3x-ui`）；留空则在步骤 1 只读探测后自动判断并向用户确认。
- `TARGET_ENV`：目标服务器 SSH 别名 / `user@host`，或 `local`（留空则默认先在当前环境只读检查）。
- `PORTAL_DOMAIN`：门户对外 HTTPS 域名（例如 `portal.example.com`）。
- `XUI_PANEL_URL`：已有 `3x-ui` 面板地址，支持子路径（仅挂载模式需要，例如 `http://127.0.0.1:2053/panel-path`）。

> **若上述任一参数留空、不明确，或与主机实际情况冲突**：
> 请先执行 **步骤 1（只读环境盘点）**，将探测结果整理为简明清单，**向用户确认部署模式（模式 A / 模式 B）、缺失参数和具体落地方案后，再写入文件或启动服务**。

---

## 强制安全护栏（必须严格遵守）

1. **模式 B — 绝不侵入或破坏现有 `3x-ui`**：
   - **严禁**修改、覆盖、停止或重启现有正在运行的 `3x-ui` 服务/容器、Xray 内核、现有代理入站或 SQLite 数据库（`x-ui.db`）。
   - `3x-ui-portal` **仅通过官方 REST API**（优先 `v3.x` Bearer Token，兼容 `v2.x` Session Cookie）与 `3x-ui` 交互。
   - 若用户要求走模式 A，但步骤 1 探测到机器上**已有 `3x-ui`**，**必须立刻暂停并向用户确认**，严禁覆盖既有环境。
2. **模式 A — 全新 `3x-ui` 必须先加固再启动**：
   - **严禁**将默认 `admin` / `admin` 账号密码或未加固的 `3x-ui` 管理端口（`2053`）直接暴露到公网 `0.0.0.0`。
   - `3x-ui` 管理端口必须仅绑定 `127.0.0.1` 或仅容器内网可达，并初始化随机面板子路径（`-webBasePath`）与强密码。
   - 无 Docker 走宿主机安装时，必须明确指向官方仓库 `https://github.com/MHSanaei/3x-ui`，先下载审阅脚本并经用户确认后再执行。
3. **门户源站仅绑定回环地址**：
   - `3x-ui-portal` 仅监听或映射到 `127.0.0.1:8080`，**绝不**将未加密的 `8080` 端口直接裸露到公网 `0.0.0.0`。
   - 统一通过前置 Nginx 或 Caddy 终止 HTTPS TLS 后反代至 `127.0.0.1:8080`。
4. **强随机密钥与零明文凭据回显**：
   - 必须使用 `openssl rand -hex 32` 生成强随机 `PORTAL_JWT_SECRET`，**严禁**沿用 `.env.example` 中的占位字符串。
   - **严禁**在标准输出、日志或最终交付总结中回显 `3x-ui` 登录密码、API Token、私钥或 `PORTAL_JWT_SECRET`。
5. **反代与证书变更前先展示并确认**：
   - 写入或重载 Nginx / Caddy 配置及申请证书前，先向用户展示最小化增量配置块，经确认后再执行。

---

## 步骤 1 — 只读环境盘点与模式判定

仅执行**只读**探测命令，掌握目标主机环境：

```bash
# 操作系统、内核与 CPU 架构
uname -a && cat /etc/os-release 2>/dev/null | head -n 5

# 检查可用运行环境（优先 Docker Compose；无 Docker 时回退 Go 1.26+ & Node.js 22+ 单二进制构建）
command -v docker && docker compose version 2>/dev/null || true
command -v go && go version || true
command -v node && node -v && npm -v || true

# 检查端口占用（8080 门户、2053 常见 3x-ui 管理端口、80/443 HTTPS 反代）
ss -ltnp 2>/dev/null | grep -E ':(80|443|2053|8080)\b' || netstat -ltn 2>/dev/null | grep -E ':(80|443|2053|8080)\b' || true

# 检测已有反向代理
command -v nginx && nginx -v 2>&1 || true
command -v caddy && caddy version 2>/dev/null || true

# 只读探测目标机是否已安装/运行 3x-ui
systemctl status x-ui --no-pager 2>/dev/null | head -n 12 || true
docker ps -a --format 'table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}' 2>/dev/null | grep -iE '3x-ui|x-ui' || true
```

### 根据探测结果判定路径（须向用户确认）

| 探测结果 | 推荐模式 | 后续操作 |
| --- | --- | --- |
| 宿主机与 Docker 中**均未发现 `3x-ui`** | **模式 A — 从 0 全新初始化 `3x-ui` + 门户** | 向用户确认后，按下方 **模式 A** 执行 |
| 已检测到**正在运行或已安装的 `3x-ui`** | **模式 B — 已有 `3x-ui` 零侵入挂载** | 向用户确认后，直接跳至 **模式 B** 执行 |
| 用户指定模式 A，但**实际已存在 `3x-ui`** | **暂停并向用户确认** | 绝不覆盖现有 `3x-ui`，确认是否改走 **模式 B** |

---

## 模式 A — 从 0 开始全新初始化环境（`3x-ui` + `3x-ui-portal`）

仅在目标主机未安装 `3x-ui` 且用户确认走全新初始化时执行。

### 方案 A1 — Docker Compose 同网编排（推荐）

使用同一份 `docker-compose.fresh.yml` 启动官方 `ghcr.io/mhsanaei/3x-ui:latest` 与 `3x-ui-portal`，共享内部自定义桥接网络 `portal_internal`。`3x-ui` 管理端口仅绑定 `127.0.0.1:2053`（或直接移除宿主机端口映射，仅限容器内网可达），绝不公网裸奔。

1. **拉取 `3x-ui-portal` 代码**：
   ```bash
   mkdir -p /opt/3x-ui-portal
   cd /opt/3x-ui-portal
   git clone https://github.com/SCIYYDy/3x-ui-portal.git .
   ```

2. **创建 `/opt/3x-ui-portal/docker-compose.fresh.yml`**：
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
         # 3x-ui 管理端口仅绑定本机回环（如需访问原版面板可通过 SSH 隧道；绝不暴露 0.0.0.0:2053）
         # 若无需本机直连原版面板，可直接删除此行，使 3x-ui 仅在容器内网对门户可达。
         - "127.0.0.1:2053:2053"
         # 后续新增代理入站时在此显式映射对应入站端口（如 "8443:8443/tcp"、"8443:8443/udp"）；
         # 若希望动态监听任意入站端口，也可将 3x-ui 改为 network_mode: host 并配合 `x-ui setting -listenIP 127.0.0.1`。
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
         # 保持 Docker 命名卷（官方镜像以非 root 用户 portal UID 10001 运行；若改宿主机目录须先 chown -R 10001:10001）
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

3. **先启动并立即加固新建的 `3x-ui` 容器**（初始化强密码与随机面板子路径，并签发 v3 Bearer API Token，全程不回显明文）：
   ```bash
   docker compose -f docker-compose.fresh.yml up -d 3x-ui
   sleep 3

   # 生成强密码与随机子路径（不打印到终端）
   XUI_USER="xuiadmin"
   XUI_PASS="$(openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | head -c 24)"
   XUI_PATH="panel-$(openssl rand -hex 6)"

   docker exec 3x-ui /app/x-ui setting \
     -username "${XUI_USER}" \
     -password "${XUI_PASS}" \
     -webBasePath "/${XUI_PATH}" >/dev/null

   # 仅重启这个刚刚新建的 3x-ui 容器使安全配置生效
   docker compose -f docker-compose.fresh.yml restart 3x-ui
   sleep 3

   # 生成 3x-ui v3 Bearer API Token 并直接捕获到变量（严禁 echo 回显）
   XUI_API_TOKEN="$(docker exec 3x-ui /app/x-ui setting -getApiToken -tokenName portal -tokenScope admin | tail -n 1 | tr -d '\r\n')"
   ```
   > **凭据保管提示**：若用户后续需要登录原版 `3x-ui` 面板，可由用户交互指定密码，或将初始账密写入仅 root 可读的 `0600` 文件（如 `/root/.3x-ui-initial-creds`）并只告知文件路径，绝不在对话/日志中输出明文。

4. **生成 `chmod 600 /opt/3x-ui-portal/.env` 并启动 `3x-ui-portal`**：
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

   # PORTAL_ADMIN_USER / PORTAL_ADMIN_PASS 留空，方便用户通过网页 /setup 向导安全创建门户管理员
   docker compose -f docker-compose.fresh.yml up -d --build 3x-ui-portal
   docker compose -f docker-compose.fresh.yml ps
   ```

> **完成方案 A1 后**：直接跳至 **步骤 4 — HTTPS 反向代理配置**。

---

### 方案 A2 — 无 Docker 回退（宿主机官方安装 `3x-ui` + 单二进制 `systemd` 部署门户）

当目标主机未安装 Docker 时使用（构建 `3x-ui-portal` 需 **Go 1.26+** 与 **Node.js 22+**）。

1. **宿主机安装官方 `3x-ui`（先审阅脚本并经用户确认）**：
   - 官方仓库：`https://github.com/MHSanaei/3x-ui`
   - 先将官方安装脚本（或 GitHub Releases 官方发布包）下载至临时路径进行安全审阅，**向用户确认后再执行**：
     ```bash
     # 先下载审阅，不直接盲跑远端脚本
     curl -fsSL https://raw.githubusercontent.com/MHSanaei/3x-ui/master/install.sh -o /tmp/install-3x-ui.sh
     less /tmp/install-3x-ui.sh
     # 经用户确认后执行：
     bash /tmp/install-3x-ui.sh
     rm -f /tmp/install-3x-ui.sh
     ```
2. **立即加固新建的宿主机 `3x-ui`（强密码 + 随机路径 + 仅本地监听）并签发 Token**：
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
3. **部署 `3x-ui-portal` 单二进制 + `systemd`**：
   - 按下方 **方案 B2（Go 单二进制 + `systemd` 守护）** 完成构建与启动，并将 `/etc/3x-ui-portal.env` 中的对接参数设为：
     - `PORTAL_XUI_BASE_URL=http://127.0.0.1:2053/${XUI_PATH}`
     - `PORTAL_XUI_AUTH_MODE=bearer`
     - `PORTAL_XUI_API_TOKEN=${XUI_API_TOKEN}`
     - `PORTAL_XUI_API_VERSION=v3`

> **完成方案 A2 后**：直接跳至 **步骤 4 — HTTPS 反向代理配置**。

---

## 模式 B — 已有 `3x-ui` 零侵入挂载

当步骤 1 探测到目标主机已有 `3x-ui` 时执行本模式。**严禁修改、覆盖、停止或重启现有 `3x-ui`、Xray 代理入站与 `x-ui.db`。**

### 步骤 B1 — 只读核对地址与获取 API 对接凭据

若用户未提供 `XUI_PANEL_URL`，先通过只读命令查看现有监听端口与子路径（**严禁重启 `3x-ui`**）：
- 宿主机 `systemd` 版：`x-ui setting -show`
- Docker 版：`docker exec <xui容器名> /app/x-ui setting -show`

随后获取对接凭据：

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
     - `PORTAL_XUI_API_TOKEN=<生成的 Token>` *（直接写入 `0600` 环境文件，严禁回显）*
     - `PORTAL_XUI_API_VERSION=auto`（或 `v3`）
2. **兼容回退（`3x-ui v2.x` 或 Session 登录认证）**：
   - 引导用户提供 `3x-ui` 管理员账密，或将 `PORTAL_XUI_*` 留空，待部署完成后由用户在网页后台 `/admin/settings` 中直接填写并测试连通。
   - 对应环境变量：
     - `PORTAL_XUI_AUTH_MODE=session`
     - `PORTAL_XUI_USERNAME=<面板用户名>`
     - `PORTAL_XUI_PASSWORD=<面板密码>`
     - `PORTAL_XUI_API_VERSION=auto`（或 `v2`）
3. 若已有 `3x-ui` 面板使用自签 HTTPS 证书，请将 `PORTAL_XUI_INSECURE=true`。

---

### 步骤 B2 — 仅部署 `3x-ui-portal`

若目标主机已安装 Docker 与 Docker Compose，优先执行 **方案 B1（Docker Compose）**；否则执行 **方案 B2（Go 单二进制 + `systemd` 守护）**。

#### 方案 B1 — Docker Compose 部署（推荐）

```bash
mkdir -p /opt/3x-ui-portal
cd /opt/3x-ui-portal
git clone https://github.com/SCIYYDy/3x-ui-portal.git .
```

创建 `.env`（执行 `chmod 600 .env`），使用 `openssl rand -hex 32` 写入 `PORTAL_JWT_SECRET`，填写 `PORTAL_PUBLIC_BASE_URL` 与 `PORTAL_XUI_*`，并将 `PORTAL_ADMIN_USER` / `PORTAL_ADMIN_PASS` 留空以便通过 `/setup` 向导初始化。

创建 `docker-compose.override.yml`，确保宿主机仅绑定 `127.0.0.1:8080` 且安全连通已有 `3x-ui`：

- **数据卷权限提示**：官方 `Dockerfile` 以非 root 用户 `portal`（UID `10001`）运行，请保持使用 `docker-compose.yml` 中的 Docker 命名卷 `portal_data:/data`（若确需绑定宿主机目录，须先 `chown -R 10001:10001`）。
- **容器访问已有 `3x-ui` 提示**：
  - 若 `3x-ui` 也在 Docker 中运行，建议将 `3x-ui-portal` 加入同一自定义桥接网络，直接填写 `http://<xui容器名>:<端口><子路径>`。
  - 若 `3x-ui` 运行在宿主机且监听 `127.0.0.1`，可在不改动 `3x-ui` 的前提下为 `3x-ui-portal` 配置 `network_mode: host` 并设 `PORTAL_LISTEN=127.0.0.1:8080`（同时移除 `ports:` 映射）。
  - 若 `3x-ui` 在宿主机监听 `0.0.0.0`，则可保留桥接模式并添加 `extra_hosts: ["host.docker.internal:host-gateway"]`。
- **L3 Conntrack 能力提示**（仅当用户明确要求在 Docker 中开启 `network_mode: host` + L3 宿主机连接记账时）：因官方镜像默认以非 root `USER portal`（`10001`）启动，单配 `cap_add: [NET_ADMIN]` 仅写入 `CapBnd`（`CapEff=0`），且严禁对二进制使用 `setcap +ep`（会导致无 `NET_ADMIN` 的默认部署报 `EPERM`）；须同时配置 `user: "0:0"`、`cap_drop: [ALL]` 与 `cap_add: [NET_ADMIN, SETUID, SETGID]`，由入口脚本 `/usr/local/bin/docker-entrypoint.sh` 通过 `setpriv` 立即降权为 `portal`（`10001:10001`）并仅保留单项 `CAP_NET_ADMIN`（详见 `docs/deployment-guide.md` 4.1 节）。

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

#### 方案 B2 — Go 单二进制 + `systemd` 守护（无 Docker 环境回退）

前置依赖：**Go 1.26+**、**Node.js 22+**。

```bash
mkdir -p /opt/3x-ui-portal
cd /opt/3x-ui-portal
git clone https://github.com/SCIYYDy/3x-ui-portal.git .
make all
install -m 0755 bin/3x-ui-portal /usr/local/bin/3x-ui-portal
```

创建专用非 root 系统账号、持久化目录与 `0600` 环境文件：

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
#   PORTAL_XUI_INSECURE=false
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

## 完整环境变量核对表（全部 25 项）

与 [`internal/config/config.go`](../internal/config/config.go) 源码 100% 一致：

| 环境变量 | 默认值 / 推荐值 | 说明 |
| --- | --- | --- |
| `PORTAL_LISTEN` | `:8080` *（Docker）* / `127.0.0.1:8080` *（systemd）* | 源站 HTTP 监听地址 |
| `PORTAL_DATA_DIR` | `/data` *（Docker）* / `/var/lib/3x-ui-portal` *（systemd）* | 持久化基础目录（存放 SQLite 与安装包） |
| `PORTAL_DB_PATH` | `<PORTAL_DATA_DIR>/portal.db` | 可选：自定义 SQLite 数据库文件路径 |
| `PORTAL_DOWNLOADS_DIR` | `<PORTAL_DATA_DIR>/downloads` | 可选：自定义本地托管安装包目录 |
| `PORTAL_RULESETS_DIR` | `<PORTAL_DATA_DIR>/rulesets` | 可选：自定义自托管 Clash 规则集缓存目录 |
| `PORTAL_PUBLIC_BASE_URL` | `https://<PORTAL_DOMAIN>` | 对外域名，用于拼接 `/sub/:token` 与邀请链接 |
| `PORTAL_JWT_SECRET` | `$(openssl rand -hex 32)` | 强随机 64 位十六进制会话签名密钥（留空自动生成并持久化） |
| `PORTAL_SESSION_TTL_HOURS` | `6` | 登录会话有效期（小时，范围 `1`–`720`，默认 `6` 小时） |
| `PORTAL_COOKIE_SECURE` | `true` *（HTTPS 场景）* | 默认 `false`，HTTPS 反代场景须设为 `true` |
| `PORTAL_TRUST_PROXY` | `true` | 信任 `CF-Connecting-IP` / `X-Forwarded-For` / `X-Real-IP` |
| `PORTAL_SYNC_INTERVAL` | `60` | 多入站流量聚合与状态检查周期（秒，最低 `5`） |
| `PORTAL_PROBE_INTERVAL` | `120` | 单机节点 TCP/TLS 实时探活周期（秒，最低 `10`） |
| `PORTAL_TRAFFIC_SAMPLE_INTERVAL` | `300` | 网卡流量监控采样周期（秒，默认 `300`，最低 `30`） |
| `PORTAL_ACCESS_LOG_PATH` | *（空）* | 可选：Nginx / Caddy 访问日志只读路径（留空关闭，用于反代层来源 IP 溯源） |
| `PORTAL_CONNTRACK_MODE` | `auto` | Linux 内核 `nf_conntrack` 连接销毁记账模式（`auto` \| `off`） |
| `PORTAL_HONEYPOT_STATUS_PATH` | `<PORTAL_DATA_DIR>/honeypot-status.json` | 可选：宿主机 `scripts/honeypot-nft.sh` 导出的蜜罐只读状态快照 JSON 路径（蜜罐无需额外权限，门户仅只读展示、不操作防火墙） |
| `PORTAL_ADMIN_USER` | *（留空）* | 留空后通过 `/setup` 网页向导安全创建首个管理员 |
| `PORTAL_ADMIN_PASS` | *（留空）* | 留空后通过 `/setup` 网页向导安全创建首个管理员 |
| `PORTAL_XUI_BASE_URL` | `<XUI_PANEL_URL>` | 支持子路径地址，如 `http://3x-ui:2053/panel-path` |
| `PORTAL_XUI_AUTH_MODE` | `bearer` *（v3）* / `session` *（默认）* | `3x-ui v3.x` 优先使用 `bearer` |
| `PORTAL_XUI_API_TOKEN` | *（已脱敏）* | `bearer` 模式必填 |
| `PORTAL_XUI_USERNAME` | *（已脱敏）* | `session` 模式使用的 `3x-ui` 用户名 |
| `PORTAL_XUI_PASSWORD` | *（已脱敏）* | `session` 模式使用的 `3x-ui` 密码 |
| `PORTAL_XUI_API_VERSION` | `auto` | `auto` \| `v3` \| `v2` |
| `PORTAL_XUI_INSECURE` | `false` | 仅在 `3x-ui` 面板使用自签证书时设为 `true` |

---

## 步骤 4 — HTTPS 反向代理配置（先确认再应用）

根据步骤 1 探测结果选择已有 Nginx 或 Caddy（若目标机尚无反代，先向用户确认要安装哪一款及证书签发方式）。**写入配置或重载前必须先向用户展示完整配置块并获得确认。**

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

## 步骤 5 — 端到端验收、交付清单与按模式回滚

逐项执行以下检查点并汇报结果（全程**严禁回显密码、Token 或 `PORTAL_JWT_SECRET`**）：

```bash
# 1. 本机源站健康检查（应返回 HTTP 200 {"status":"ok"}）
curl -fsS http://127.0.0.1:8080/healthz && echo ""

# 2. 初始化向导状态检查（应返回 HTTP 200 JSON）
curl -fsS http://127.0.0.1:8080/api/setup/status && echo ""

# 3. 公网 HTTPS 入口验证（若已配置反代）
curl -fsSI "https://${PORTAL_DOMAIN}/healthz" | head -n 5

# 4. 端口暴露核查：确认 8080（以及模式 A 下的 2053）未绑定到 0.0.0.0
ss -ltnp 2>/dev/null | grep -E ':(2053|8080)\b' || true

# 5. 按模式核验 3x-ui 状态：
#    - 模式 A：确认新建的 3x-ui 与 3x-ui-portal 均健康运行（docker compose -f docker-compose.fresh.yml ps 或 systemctl is-active x-ui 3x-ui-portal）
#    - 模式 B：核实原有 3x-ui 未被重启且代理服务正常运行
```

### 最终交付输出清单

向用户清晰汇总以下信息（不含任何明文密钥、Token 或密码）：

1. **首次初始化地址**：`https://<PORTAL_DOMAIN>/setup`（创建首个门户管理员账号）。
2. **后续上手步骤（按模式区分）**：
   - **模式 A（全新初始化 `3x-ui` + 门户）**：
     - 完成 `/setup` 后进入 **管理后台 → 系统设置**，点击 **测试连接** 验证 `3x-ui` v3 Bearer API 已连通。
     - 前往门户内置的 **`/admin/inbounds`**（或通过 SSH 端口转发 `ssh -L 2053:127.0.0.1:2053 <host>` 访问原版 `3x-ui` 面板）按需创建首个代理入站（如 `VLESS + REALITY` 或 `VLESS + WS + TLS`）；若采用 Docker 桥接模式，记得在 `docker-compose.fresh.yml` 中放行对应入站端口。
     - 创建无金额团队套餐并生成邀请码，发给团队成员自助入组。
   - **模式 B（零侵入挂载已有 `3x-ui`）**：
     - 完成 `/setup` 后进入 **管理后台 → 系统设置** 点击 **测试连接**（若部署时留空了 `3x-ui` 凭据则在此页面填写）。
     - 将现有入站绑定到无金额团队套餐、生成邀请码即可开始邀请成员。
3. **验收结论**：`/healthz` 返回 `200 OK`、HTTPS 页面可正常访问、管理/源站端口未暴露到公网；（模式 B 下）确认原有 `3x-ui` 零受影响。
4. **常用运维命令**：
   - 模式 A Docker：`cd /opt/3x-ui-portal && docker compose -f docker-compose.fresh.yml logs -f --tail=100`
   - 模式 B Docker：`cd /opt/3x-ui-portal && docker compose logs -f --tail=100` / `git pull && docker compose up -d --build`
   - systemd：`journalctl -u 3x-ui-portal -f` / `systemctl restart 3x-ui-portal`
5. **按模式区分的一键回滚 / 卸载命令**：
   - **模式 B 回滚（100% 无痕移除门户，绝不触碰已有 `3x-ui`、Xray 入站与 `x-ui.db`）**：
     - Docker：
       ```bash
       cd /opt/3x-ui-portal && docker compose down -v
       ```
     - systemd：
       ```bash
       systemctl disable --now 3x-ui-portal && rm -f /etc/systemd/system/3x-ui-portal.service /usr/local/bin/3x-ui-portal /etc/3x-ui-portal.env && systemctl daemon-reload
       ```
     - 移除门户对应的 Nginx / Caddy 站点配置并平滑重载即可恢复原状。
   - **模式 A 回滚（全新初始化 `3x-ui` + 门户）**：
     - **仅移除门户（保留新建的 `3x-ui`）**：
       ```bash
       cd /opt/3x-ui-portal && docker compose -f docker-compose.fresh.yml rm -sf 3x-ui-portal && docker volume rm 3x-ui-portal_portal_data
       ```
     - **全量卸载**（**注意警告**：会**一并永久移除**新建的 `3x-ui` 容器/数据卷或宿主机 `x-ui` 服务，以及在其上新创建的全部代理入站与数据）：
       - Docker：
         ```bash
         cd /opt/3x-ui-portal && docker compose -f docker-compose.fresh.yml down -v
         ```
       - 宿主机 systemd：
         ```bash
         systemctl disable --now 3x-ui-portal && rm -f /etc/systemd/system/3x-ui-portal.service /usr/local/bin/3x-ui-portal /etc/3x-ui-portal.env && systemctl daemon-reload
         # 仅在确认要一并卸载新建宿主机 3x-ui 时执行：
         x-ui uninstall
         ```
     - 移除门户对应的 Nginx / Caddy 站点配置并平滑重载。
