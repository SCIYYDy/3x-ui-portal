# 3x-ui-portal 生产级安装与部署指导手册

本手册整理自真实生产部署实践，面向需要在境外 Linux VPS 上从零搭建 [`SCIYYDy/3x-ui-portal`](https://github.com/SCIYYDy/3x-ui-portal) 的运维与技术负责人，提供**简单版本**与**复杂版本**两条可按步骤 100% 复现的完整部署路径。

> **环境与约定说明**：
> - 本文所有示例均已脱敏，使用规范占位符：`203.0.113.10` / `<YOUR_VPS_IP>`（VPS 公网 IP）、`198.51.100.11` / `198.51.100.12`（CF 优选入口 IP 示例）、`example.com` / `panel.example.com` / `edge.example.com`（域名示例）、`<SSH_PORT>`（自定义 SSH 端口）、`ops`（非 root 运维账号）。
> - 若目标机已存在正在运行的 `3x-ui` 面板与代理节点，只需零侵入挂载门户，请直接参考 [AI Agent 自动部署手册](./agent-install.zh-CN.md) 的模式 B，切勿覆盖现有 `x-ui.db`。

---

## 📑 总索引与版本选型对照

### 章节总索引

- **版本选型**：[版本定位与最小准备清单对照](#版本定位与最小准备清单对照)
- **前置基线**：[二通用环境基线准备两个版本共用](#二通用环境基线准备两个版本共用)
  - [2.1 创建非 root 运维账号与修改 SSH 端口](#21-创建非-root-运维账号与修改-ssh-端口)
  - [2.2 排查并在线扩容 Ubuntu LVM 剩余 50% 磁盘](#22-排查并在线扩容-ubuntu-lvm-剩余-50-磁盘)
  - [2.3 开启 BBR、FQ、TFO 与三层网卡监控内核参数](#23-开启-bbrfqtfo-与三层网卡监控内核参数)
  - [2.4 安装 Docker Engine 与 Compose v2](#24-安装-docker-engine-与-compose-v2)
- 🟢 **[三简单版本直接裸调用面板与订阅](#三简单版本直接裸调用面板与订阅)**
  - [3.1 编排文件 docker-compose.simple.yml](#31-编排文件-docker-composesimpleyml)
  - [3.2 加固 3x-ui 并安全提取 v3 Bearer Token](#32-加固-3x-ui-并安全提取-v3-bearer-token)
  - [3.3 生成 .env、启动门户与最小防火墙放行](#33-生成-env启动门户与最小防火墙放行)
  - [3.4 初始化门户、创建直连 REALITY 入站与订阅验收](#34-初始化门户创建直连-reality-入站与订阅验收)
- 🔵 **[四复杂版本套 Cloudflare 生产级部署](#四复杂版本套-cloudflare-生产级部署)**
  - [4.0 三路分离架构图](#40-三路分离架构图)
  - [4.1 宿主机网络模式编排（docker-compose.prod.yml）](#41-宿主机网络模式编排docker-composeprodyml)
  - [4.2 Cloudflare Free 控制台逐项配置](#42-cloudflare-free-控制台逐项配置)
  - [4.3 在 3x-ui 创建回环 CF 入站与可选直连 REALITY](#43-在-3x-ui-创建回环-cf-入站与可选直连-reality)
  - [4.4 宿主机 Nginx 443 反代与防扫配置](#44-宿主机-nginx-443-反代与防扫配置)
  - [4.5 UFW 防火墙锁定与每周自动同步 CF 回源 IP](#45-ufw-防火墙锁定与每周自动同步-cf-回源-ip)
  - [4.6 Portal 初始化、自托管规则集、套餐混排与大文件直传](#46-portal-初始化自托管规则集套餐混排与大文件直传)
- **[五设备码HWID限制专题track-与-strict-模式](#五设备码hwid限制专题track-与-strict-模式)**
- **[六端到端验收清单高频踩坑无损迁移与一键回滚](#六端到端验收清单高频踩坑无损迁移与一键回滚)**
- **[附录完整环境变量参考表](#附录完整环境变量参考表与-internalconfigconfiggo-一致)**

---

### 版本定位与最小准备清单对照

| 对比维度 | 🟢 **简单版本（裸调用面板与直连订阅）** | 🔵 **复杂版本（生产级套 Cloudflare + 源站隐身 + 直连/CF 混排）** |
| --- | --- | --- |
| **适用定位** | 个人测试、小团队临时内测、最快 5 分钟跑通闭环 | 长期稳定生产环境、源站隐藏防主动探测、需按地区优选线路 |
| **最小准备清单** | 1 台境外 Linux VPS（推荐 Ubuntu 22.04/24.04，1C1G 起步）+ SSH 权限。<br>**不需要域名（可选）、不需要 Cloudflare 账号、不需要任何第三方 DNS** | 1 台境外 Linux VPS（推荐 Ubuntu 24.04，2 GiB 内存 + Swap）+ **1 个域名** + **1 个 Cloudflare Free 账号（$0/月，域名 NS 直接托管在 Cloudflare 即可；不需要阿里云 DNS 或 Cloudflare for SaaS）** |
| **门户访问路径** | 浏览器直接访问 `http://<YOUR_VPS_IP>:8080` 或经 SSH 隧道访问 `http://127.0.0.1:8080` | `https://panel.example.com` → Cloudflare 边缘 → 源站 Nginx `443` → `127.0.0.1:8080` |
| **代理传输路径** | 客户端直连 VPS 公网端口（如 `VLESS + REALITY`） | 1. CF 回源：`edge.example.com` / CF 优选 IP → Nginx `443` → `127.0.0.1`（gRPC / WS / XHTTP）<br>2. 可选直连：`VLESS + REALITY` 独立高位端口 `8443/tcp` |
| **安全与隐身能力** | `3x-ui` 管理口仅绑 `127.0.0.1:2053`（强密码 + 随机路径 + Bearer Token）；门户 HTTP 裸跑存在明文传输风险，仅限过渡或 SSH 隧道内使用 | 三路完全分离、Cloudflare `Full (Strict)` + Origin CA 15 年证书、Nginx `ssl_reject_handshake on` 拒接直扫 IP、UFW 锁死 `443` 仅放行 CF 官方回源网段 |
| **进阶能力** | 基础订阅与流量配额管控 | 支持「纯 CF 优选套餐」与「直连 REALITY + CF 多优选 IP 同机零漂移进 `auto` 套餐」、内置 Loyalsoldier 自托管规则集、三层宿主机网卡监控、SSH 隧道绕过 CF 100 MB 上传限制 |

> **关于国内分线路 DNS 与 Cloudflare for SaaS 的选配说明**：
> 常规场景下，将单一域名 `example.com` 的 NS 记录直接托管在 **Cloudflare Free（$0/月）** 即可同时满足 `panel.example.com` 与 `edge.example.com` 的全部功能。**仅当**你确有需要为门户网页（`panel.example.com`）做国内运营商分线路自定义解析时，才需要额外引入「第三方 DNS（如阿里云 DNS）+ Cloudflare for SaaS 自定义回退源」；一般团队部署无需折腾该架构。

---

## 二、通用环境基线准备（两个版本共用）

本节在全新 VPS 上以 `root` 首次登录后执行。复杂版本（生产级 2 GiB 内存机器）建议同时配置 Swap，避免构建容器或同步大规则集时触发 OOM。

### 2.1 创建非 root 运维账号与修改 SSH 端口

1. **创建拥有 `sudo` 权限的运维账号 `ops` 并同步 SSH 公钥**：

   ```bash
   adduser --gecos "" ops
   usermod -aG sudo ops

   # 复制当前 root 的公钥到 ops（确保已有 SSH 密钥登录）
   install -d -m 0700 -o ops -g ops /home/ops/.ssh
   cp /root/.ssh/authorized_keys /home/ops/.ssh/authorized_keys
   chown ops:ops /home/ops/.ssh/authorized_keys
   chmod 0600 /home/ops/.ssh/authorized_keys
   ```

   如果使用免密 `sudo` 或保留密码验证 `sudo`，确保已知晓 `ops` 密码。

2. **修改 SSH 默认端口（例如 `<SSH_PORT>`，建议 `10000–60000` 之间）并禁用 root 密码登录**：

   ```bash
   cp /etc/ssh/sshd_config /etc/ssh/sshd_config.bak.$(date +%F)

   cat > /etc/ssh/sshd_config.d/99-hardening.conf <<'EOF'
   Port <SSH_PORT>
   PermitRootLogin prohibit-password
   PasswordAuthentication no
   PubkeyAuthentication yes
   X11Forwarding no
   EOF

   sshd -t && systemctl reload ssh || systemctl reload sshd
   ```

   > **防失联提醒**：修改完成后**不要关闭当前终端**，立即新开一个本地终端测试 `ssh -p <SSH_PORT> ops@<YOUR_VPS_IP>` 能成功登录并执行 `sudo -v`，确认无误后再断开旧的 `22` 端口会话。

---

### 2.2 排查并在线扩容 Ubuntu LVM 剩余 50% 磁盘

Ubuntu Server 安装器（Subiquity）默认常只把 VG 容量的 50%（或最多 100 GiB）分配给根分区 `/dev/mapper/ubuntu--vg-ubuntu--lv`。请先检查实际可用磁盘：

```bash
lsblk
df -h /
sudo vgs
```

若 `vgs` 输出中 `VFree` 存在大量未分配空间（例如总盘 40G 而 `df -h /` 仅显示 ~19G），执行以下命令**在线无损扩容**至 100% 空闲空间：

```bash
sudo lvextend -l +100%FREE -r /dev/mapper/ubuntu--vg-ubuntu--lv
df -h /
```

> `-r` 参数会自动调用 `resize2fs` 或 `xfs_growfs` 完成文件系统扩展，无需重启、不影响现有数据。若底层物理分区本身未占满磁盘，可先执行 `lsblk` 确认分区编号后用 `sudo growpart /dev/vda 3 && sudo pvresize /dev/vda3` 再执行上述 `lvextend`。

---

### 2.3 开启 BBR、FQ、TFO 与三层网卡监控内核参数

写入持久化内核参数，同时启用 BBR 拥塞控制、`fq` 队列调度、TCP Fast Open，以及供 `3x-ui-portal` **L3 Conntrack 连接销毁记账**使用的 `nf_conntrack_acct=1`：

```bash
sudo modprobe nf_conntrack || true
sudo modprobe nf_conntrack_netlink || true

# 确保重启后自动加载 nf_conntrack 与 nf_conntrack_netlink 模块（L3 Netlink 订阅依赖）
printf 'nf_conntrack\nnf_conntrack_netlink\n' | sudo tee /etc/modules-load.d/nf_conntrack.conf >/dev/null

cat <<'EOF' | sudo tee /etc/sysctl.d/99-portal-tuning.conf >/dev/null
net.core.default_qdisc = fq
net.ipv4.tcp_congestion_control = bbr
net.ipv4.tcp_fastopen = 3
net.netfilter.nf_conntrack_acct = 1
EOF

sudo sysctl --system
```

验证输出应包含 `bbr`、`fq` 与 `1`：

```bash
sysctl net.ipv4.tcp_congestion_control net.core.default_qdisc net.ipv4.tcp_fastopen net.netfilter.nf_conntrack_acct
```

**（复杂版 / 小内存机器推荐）配置 2 GiB Swap**：

```bash
if [ ! -f /swapfile ]; then
  sudo fallocate -l 2G /swapfile
  sudo chmod 600 /swapfile
  sudo mkswap /swapfile
  sudo swapon /swapfile
  echo '/swapfile none swap sw 0 0' | sudo tee -a /etc/fstab >/dev/null
fi
free -h
```

---

### 2.4 安装 Docker Engine 与 Compose v2

使用 Docker 官方 apt 源安装（不要使用老旧的独立 `docker-compose` v1）：

```bash
sudo apt-get update
sudo apt-get install -y ca-certificates curl gnupg ufw jq openssl

sudo install -m 0755 -d /etc/apt/keyrings
curl -fsSL https://download.docker.com/linux/ubuntu/gpg | sudo gpg --dearmor -o /etc/apt/keyrings/docker.gpg
sudo chmod a+r /etc/apt/keyrings/docker.gpg

echo \
  "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.gpg] https://download.docker.com/linux/ubuntu \
  $(. /etc/os-release && echo "$VERSION_CODENAME") stable" | \
  sudo tee /etc/apt/sources.list.d/docker.list >/dev/null

sudo apt-get update
sudo apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin

sudo usermod -aG docker ops
docker --version && docker compose version
```

> 执行 `usermod -aG docker ops` 后，重新登录 SSH（或执行 `newgrp docker`）即可免 `sudo` 运行 `docker`。

**仅复杂版本额外执行 — 安装宿主机 Nginx**：

```bash
sudo apt-get install -y nginx
nginx -v
```

> 复杂版本需要 Nginx 1.19.4+ 以支持 `ssl_reject_handshake on;`（Ubuntu 22.04 默认 1.18.0 不支持该指令，推荐使用 **Ubuntu 24.04**，内置 Nginx 1.24.0；若使用 Ubuntu 22.04 请从 Nginx 官方源升级至稳定版）。

---

## 三、简单版本：直接裸调用面板与订阅

简单版本面向「无域名、无 Cloudflare、只需 1 台 VPS 快速直连使用」的场景：
- `3x-ui` 管理接口严格绑定 `127.0.0.1:2053`，配置随机子路径 + 强密码 + v3 Bearer Token，绝不把默认 `admin/admin` 暴露到公网。
- `3x-ui-portal` 直接在 `:8080` 提供服务（若直接公网裸调 HTTP，需设置 `PORTAL_COOKIE_SECURE=false` 与 `PORTAL_PUBLIC_BASE_URL=http://<YOUR_VPS_IP>:8080`；若希望更安全，也可将端口改为 `127.0.0.1:8080` 并通过 SSH 隧道访问网页）。

> **安全边界提醒**：
> - 在未配置 HTTPS 之前，`PORTAL_COOKIE_SECURE=false` 允许登录 Cookie 通过明文 HTTP 发送，仅限**无域名的裸调过渡或内网测试环境**使用；明文传输订阅链接与管理员密码存在中间人窃听风险。
> - 一旦拥有域名，建议立即迁移至 [第四章：复杂版本](#四复杂版本套-cloudflare-生产级部署) 或前置 Nginx/Caddy 配置 HTTPS 并将 `PORTAL_COOKIE_SECURE` 改回 `true`。

---

### 3.1 编排文件 `docker-compose.simple.yml`

创建项目目录并拉取 `3x-ui-portal` 源码：

```bash
sudo mkdir -p /opt/3x-ui-portal
sudo chown ops:ops /opt/3x-ui-portal
cd /opt/3x-ui-portal
git clone https://github.com/SCIYYDy/3x-ui-portal.git .
```

创建 `/opt/3x-ui-portal/docker-compose.simple.yml`：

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
      # 3x-ui 管理口仅绑定本机回环；需要查看原生面板时通过 ssh -L 2053:127.0.0.1:2053 访问
      - "127.0.0.1:2053:2053"
      # 代理入站端口显式映射（以直连 VLESS + REALITY 8443 为例；若后续新增端口请同步追加）
      - "8443:8443/tcp"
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
      # 裸调用模式：开放 8080 供团队成员拉取订阅与访问门户；
      # 若仅个人通过 SSH 隧道访问网页（无需公网拉订阅），可改为 "127.0.0.1:8080:8080"
      - "8080:8080"
    env_file:
      - .env
    environment:
      PORTAL_LISTEN: ":8080"
      PORTAL_DATA_DIR: "/data"
    volumes:
      # 官方 Dockerfile 以非 root 用户 portal (UID 10001) 运行，保持使用 Docker 命名卷即可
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

---

### 3.2 加固 `3x-ui` 并安全提取 v3 Bearer Token

先启动 `3x-ui`，立即修改默认用户名、强密码与随机面板子路径：

```bash
cd /opt/3x-ui-portal
docker compose -f docker-compose.simple.yml up -d 3x-ui
sleep 4

XUI_USER="paneladmin"
XUI_PASS="$(openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | head -c 24)"
XUI_PATH="panel-$(openssl rand -hex 6)"

docker exec 3x-ui /app/x-ui setting \
  -username "${XUI_USER}" \
  -password "${XUI_PASS}" \
  -webBasePath "/${XUI_PATH}" >/dev/null

docker compose -f docker-compose.simple.yml restart 3x-ui
sleep 4
```

> **重要避坑：`3x-ui v3.x` `setting -getApiToken` 输出带 `apiToken: ` 前缀！**
> 在 `3x-ui v3.x` 中，执行 `/app/x-ui setting -getApiToken` 时，终端输出往往是 `apiToken: xui_xxxxxxxx...`（带有 `apiToken: ` 前缀和空格），而不是纯 Token 字符串。如果把整行直接写入 `PORTAL_XUI_API_TOKEN`，会导致所有 Bearer 认证请求全部 `401 Unauthorized`。

使用以下命令**剥离前缀并只提取纯 Token**（同时避免在终端打印明文）：

```bash
RAW_TOKEN_LINE="$(docker exec 3x-ui /app/x-ui setting -getApiToken -tokenName portal -tokenScope admin | tr -d '\r' | grep -v '^[[:space:]]*$' | tail -n 1)"
XUI_API_TOKEN="$(printf '%s' "${RAW_TOKEN_LINE}" | sed -E 's/^.*apiToken:[[:space:]]*//')"

# 仅校验长度非空，绝不直接 echo 明文 Token
[ -n "${XUI_API_TOKEN}" ] && echo "OK: 已提取纯 API Token (长度=${#XUI_API_TOKEN})" || echo "ERROR: Token 提取失败"
```

*(可选)* 如需留存 `3x-ui` 原生面板初始密码以便极端故障排查，仅写入 `0600` 本地文件而不打印到屏幕：

```bash
install -m 0600 /dev/null /opt/3x-ui-portal/.xui-initial-creds
cat > /opt/3x-ui-portal/.xui-initial-creds <<EOF
XUI_USER=${XUI_USER}
XUI_PASS=${XUI_PASS}
XUI_PATH=/${XUI_PATH}
EOF
```

---

### 3.3 生成 `.env`、启动门户与最小防火墙放行

替换 `<YOUR_VPS_IP>` 为当前 VPS 公网 IP（如 `203.0.113.10`），写入权限为 `0600` 的 `.env`：

```bash
VPS_IP="203.0.113.10"   # ← 替换为你的 VPS 公网 IP
JWT_SECRET="$(openssl rand -hex 32)"

install -m 0600 /dev/null /opt/3x-ui-portal/.env
cat > /opt/3x-ui-portal/.env <<EOF
PORTAL_LISTEN=:8080
PORTAL_DATA_DIR=/data
PORTAL_PUBLIC_BASE_URL=http://${VPS_IP}:8080
PORTAL_JWT_SECRET=${JWT_SECRET}
PORTAL_SESSION_TTL_HOURS=6
PORTAL_COOKIE_SECURE=false
PORTAL_TRUST_PROXY=false
PORTAL_SYNC_INTERVAL=60
PORTAL_PROBE_INTERVAL=120
PORTAL_XUI_BASE_URL=http://3x-ui:2053/${XUI_PATH}
PORTAL_XUI_AUTH_MODE=bearer
PORTAL_XUI_API_TOKEN=${XUI_API_TOKEN}
PORTAL_XUI_API_VERSION=v3
PORTAL_XUI_INSECURE=false
EOF

# 清理内存变量后构建启动门户
unset XUI_PASS XUI_API_TOKEN RAW_TOKEN_LINE JWT_SECRET
docker compose -f docker-compose.simple.yml up -d --build 3x-ui-portal
docker compose -f docker-compose.simple.yml ps
```

配置宿主机 UFW 最小放行规则（**绝不放行 `2053` 与 `2096`**）：

```bash
sudo ufw default deny incoming
sudo ufw default allow outgoing
sudo ufw allow <SSH_PORT>/tcp comment 'SSH'
sudo ufw allow 8080/tcp comment '3x-ui-portal HTTP (bare mode)'
sudo ufw allow 8443/tcp comment 'VLESS REALITY direct'
sudo ufw --force enable
sudo ufw status verbose
```

验证本机与公网连通：

```bash
curl -fsS http://127.0.0.1:8080/healthz && echo ""
```

---

### 3.4 初始化门户、创建直连 REALITY 入站与订阅验收

1. **初始化管理员与连接 `3x-ui`**：
   - 浏览器访问 `http://<YOUR_VPS_IP>:8080/setup`，创建首个管理员账号并登录。
   - 进入 **管理后台 → 系统设置**，确认 `3x-ui` 连接信息已由 `.env` 自动预填，点击 **测试连接**，应提示连接成功。
2. **现场筛选合规的 REALITY 伪装目标**：
   - 要求：非 Cloudflare 托管、支持 **TLSv1.3 + ALPN h2 + X25519**、延迟低、无跳转。
   - 在 VPS 终端对候选域名 `<CANDIDATE_DOMAIN>` 执行一次探测：

     ```bash
     openssl s_client -connect <CANDIDATE_DOMAIN>:443 -servername <CANDIDATE_DOMAIN> -alpn h2 -tls1_3 </dev/null 2>/dev/null \
       | grep -E "Protocol|Cipher|ALPN|Server Temp Key|Verify return code"
     ```

     理想输出应包含：
     - `Protocol  : TLSv1.3`
     - `ALPN protocol: h2`
     - `Server Temp Key: X25519`（或 `X25519MLKEM768`）
     - `Verify return code: 0 (ok)`
3. **在 `/admin/inbounds` 创建直连 `VLESS + REALITY` 入站**：
   - 打开 **管理后台 → 入站管理（`/admin/inbounds`）**，点击 **新建入站**：
     - 协议：`VLESS`
     - 监听端口：`8443`
     - 传输协议：`tcp`
     - 安全传输：`reality`
     - `Dest / Target`：`<CANDIDATE_DOMAIN>:443`
     - `ServerNames (SNI)`：`<CANDIDATE_DOMAIN>`
     - 点击生成 REALITY 密钥对与 ShortID，Flow 选择 `xtls-rprx-vision`。
   - **关于 `minClientVer` 与后量子兼容**：门户新建 REALITY 入站时已默认写入 `minClientVer: "0.0.0"`，以兼容 `Xray 26.7.11+` 与 `Mihomo`；同时在生成 Clash/Mihomo YAML 订阅时会自动为 REALITY 节点注入 `support-x25519mlkem768: true`，无需手动修改。
4. **建套餐、生成邀请码并验收订阅**：
   - 前往 **套餐管理** 创建套餐，绑定刚才的 `#1` REALITY 入站（`Public Host` 填写 `<YOUR_VPS_IP>`，`Public Port` 填写 `8443`，`Flow` 填 `xtls-rprx-vision`）。
   - 在 **邀请码管理** 生成邀请码 → 在无痕窗口注册一个测试成员账号 → 复制成员首页订阅链接，用命令行模拟客户端验证：

     ```bash
     # 模拟 Clash / Mihomo 客户端拉取 YAML
     curl -fsS -A "clash-verge/v2.4.0" "http://<YOUR_VPS_IP>:8080/sub/<SUB_TOKEN>" | head -n 40
     ```

     确认响应包含 `proxies:`、`url-test` 自动测速组与 `support-x25519mlkem768: true`。

---

## 四、复杂版本：套 Cloudflare 生产级部署

复杂版本适合生产环境长期稳定运行，核心设计为**三路完全分离**：
1. **管理面（仅本机回环）**：`3x-ui` 仅监听 `127.0.0.1:2053`，`3x-ui-portal` 仅监听 `127.0.0.1:8080`。
2. **门户与订阅面（`panel.example.com`）**：经过 Cloudflare 橙云代理 → 宿主机 Nginx `443`（`Full (Strict)` + Origin CA）→ `127.0.0.1:8080`。
3. **代理入站面（`edge.example.com` + 可选直连 `8443`）**：
   - 回环 CF 入站：`3x-ui` 仅监听 `127.0.0.1`，由 Nginx `443` 终结 TLS 后按随机路径反代给 gRPC / WS / XHTTP；UFW 锁死 `443/tcp` 仅允许 Cloudflare 官方回源 IP 连接。
   - 可选直连 REALITY：独立高位端口 `8443/tcp` 由 `3x-ui` 直接承接，可与多个 CF 优选 IP 在同一个 Portal 套餐内并存，同机零漂移进 `auto` 自动择优。

---

### 4.0 三路分离架构图

```mermaid
flowchart LR
    Member["成员客户端与浏览器"] -->|"HTTPS / WSS / gRPC"| CF["Cloudflare Free 边缘网络"]
    Member -->|"可选直连 VLESS + REALITY (TCP 8443)"| UFW
    Admin["管理员运维机 (SSH 隧道)"] -->|"ssh -L 18080 / 2053"| LocalLoop["宿主机 127.0.0.1"]

    CF -->|"仅放行 CF 回源 IP 到 443/tcp"| UFW["宿主机 UFW 防火墙"]
    UFW -->|"443/tcp (Strict Origin CA)"| Nginx["宿主机 Nginx (443)"]
    UFW -->|"8443/tcp 直连"| XUI["3x-ui / Xray 内核"]

    Nginx -->|"SNI 未知或直扫 IP"| Drop["ssl_reject_handshake on (拒接)"]
    Nginx -->|"panel.example.com"| Portal["3x-ui-portal (127.0.0.1:8080)"]
    Nginx -->|"edge.example.com 随机路径 (gRPC/WS/XHTTP)"| XUI

    Portal -->|"v3 Bearer API (127.0.0.1:2053)"| XUI
    Portal -->|"L1/L2/L3 网卡与 Conntrack 采集"| HostNIC["宿主机网络栈 (host 模式)"]
```

---

### 4.1 宿主机网络模式编排（`docker-compose.prod.yml`）

> **为什么生产版使用 `network_mode: host` 与最小权限 `setpriv` 降权组合？**
> 1. `3x-ui-portal` 内置**三层网卡流量监控**（L1 宿主机 `/proc/net/dev` 与 `3x-ui` 面板状态对账、L2 门户自身订阅/下载埋点及可选 Nginx 访问日志归因、L3 Linux 内核 `nf_conntrack` 连接销毁事件记账）。如果跑在 Docker bridge 隔离网络内，容器只能看见自己的虚拟 `eth0` 而看不到宿主机真实公网网卡，也无法接收宿主机 netns 的 `NETLINK_NETFILTER` 事件。
> 2. **为什么不能只配 `cap_add: [NET_ADMIN]`，也不能给二进制打 `setcap +ep`？**
>    - 镜像默认以非 root `USER portal`（UID `10001`）运行，保障简单版与 `runAsNonRoot: true` 开箱即用；在 Linux / Docker 下对非 root 用户仅配置 `cap_add: [NET_ADMIN]` 只会把能力放入 `CapBnd`，而 `CapEff` / `CapPrm` / `CapAmb` 全为 `0`，L3 仍会报错降级。
>    - 若改用 `setcap cap_net_admin+ep` 赋予文件 `fP` 权限，在未传 `cap_add: [NET_ADMIN]` 的默认简单版容器中，因 `CapBnd` 不含 `CAP_NET_ADMIN`，内核 `execve()` 会直接报 **`Operation not permitted`（`EPERM`）** 导致启动失败。
> 3. **确定最小权限方案**：在 `docker-compose.prod.yml` 中配置 `user: "0:0"` 配合 `cap_drop: [ALL]` 与 `cap_add: [NET_ADMIN, SETUID, SETGID]`，容器入口脚本 `/usr/local/bin/docker-entrypoint.sh` 会在启动瞬间通过 `setpriv` 降权为 `uid=10001(portal) gid=10001(portal)` 并仅通过 ambient capabilities 保留单项 `CAP_NET_ADMIN`（丢弃 `SETUID` / `SETGID` 及其他全部能力，`/data` 归属始终保持 `portal:portal`）；同时配合 `PORTAL_LISTEN=127.0.0.1:8080` 与 `3x-ui` `-listenIP 127.0.0.1`，确保管理端口绝不暴露到公网 `0.0.0.0`。

1. **拉取代码并创建 `/opt/3x-ui-portal/docker-compose.prod.yml`**：

   ```bash
   sudo mkdir -p /opt/3x-ui-portal
   sudo chown ops:ops /opt/3x-ui-portal
   cd /opt/3x-ui-portal
   git clone https://github.com/SCIYYDy/3x-ui-portal.git .
   ```

   写入 `docker-compose.prod.yml`：

   ```yaml
   services:
     3x-ui:
       image: ghcr.io/mhsanaei/3x-ui:latest
       container_name: 3x-ui
       restart: unless-stopped
       network_mode: host
       environment:
         XRAY_VMESS_AEAD_FORCED: "false"
         # 管理口已锁定 127.0.0.1:2053 且使用 host 网络，关闭容器内 fail2ban 避免修改宿主机防火墙规则与 UFW 冲突
         XUI_ENABLE_FAIL2BAN: "false"
       volumes:
         - xui_db:/etc/x-ui
         - xui_cert:/root/cert

     3x-ui-portal:
       build: .
       image: 3x-ui-portal:latest
       container_name: 3x-ui-portal
       restart: unless-stopped
       network_mode: host
       depends_on:
         - 3x-ui
       user: "0:0" # 仅用于启动瞬间由入口脚本降权至非 root 用户 portal (UID 10001) 并保留 CAP_NET_ADMIN
       cap_drop:
         - ALL
       cap_add:
         - NET_ADMIN
         - SETUID
         - SETGID
       env_file:
         - .env
       environment:
         PORTAL_LISTEN: "127.0.0.1:8080"
         PORTAL_DATA_DIR: "/data"
       volumes:
         - portal_data:/data
         # 可选：若需启用 L2 反代访问日志溯源，可只读挂载 Nginx 日志目录并设置 PORTAL_ACCESS_LOG_PATH
         # - /var/log/nginx:/var/log/nginx:ro

   volumes:
     xui_db:
     xui_cert:
     portal_data:
   ```

2. **先启动 `3x-ui` 并锁定 `127.0.0.1:2053`、强密码、随机路径与提取纯 Bearer Token**：

   ```bash
   cd /opt/3x-ui-portal
   docker compose -f docker-compose.prod.yml up -d 3x-ui
   sleep 4

   XUI_USER="paneladmin"
   XUI_PASS="$(openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | head -c 24)"
   XUI_PATH="panel-$(openssl rand -hex 6)"

   docker exec 3x-ui /app/x-ui setting \
     -username "${XUI_USER}" \
     -password "${XUI_PASS}" \
     -port 2053 \
     -listenIP 127.0.0.1 \
     -webBasePath "/${XUI_PATH}" >/dev/null

   docker compose -f docker-compose.prod.yml restart 3x-ui
   sleep 4

   # 务必剥离 3x-ui v3.x 输出自带的 "apiToken: " 前缀
   RAW_TOKEN_LINE="$(docker exec 3x-ui /app/x-ui setting -getApiToken -tokenName portal -tokenScope admin | tr -d '\r' | grep -v '^[[:space:]]*$' | tail -n 1)"
   XUI_API_TOKEN="$(printf '%s' "${RAW_TOKEN_LINE}" | sed -E 's/^.*apiToken:[[:space:]]*//')"
   [ -n "${XUI_API_TOKEN}" ] && echo "OK: 已提取纯 API Token (长度=${#XUI_API_TOKEN})" || echo "ERROR: Token 提取失败"
   ```

   确认 `2053` 仅监听在回环地址上：

   ```bash
   ss -ltnp | grep ':2053'
   # 预期应看到 127.0.0.1:2053，而非 *:2053 或 0.0.0.0:2053
   ```

3. **生成生产级 `.env`（`0600`）并构建启动 `3x-ui-portal`**：

   ```bash
   JWT_SECRET="$(openssl rand -hex 32)"
   install -m 0600 /dev/null /opt/3x-ui-portal/.env
   cat > /opt/3x-ui-portal/.env <<EOF
   PORTAL_LISTEN=127.0.0.1:8080
   PORTAL_DATA_DIR=/data
   PORTAL_PUBLIC_BASE_URL=https://panel.example.com
   PORTAL_JWT_SECRET=${JWT_SECRET}
   PORTAL_SESSION_TTL_HOURS=6
   PORTAL_COOKIE_SECURE=true
   PORTAL_TRUST_PROXY=true
   PORTAL_SYNC_INTERVAL=60
   PORTAL_PROBE_INTERVAL=120
   PORTAL_TRAFFIC_SAMPLE_INTERVAL=300
   PORTAL_ACCESS_LOG_PATH=
   PORTAL_CONNTRACK_MODE=auto
   PORTAL_XUI_BASE_URL=http://127.0.0.1:2053/${XUI_PATH}
   PORTAL_XUI_AUTH_MODE=bearer
   PORTAL_XUI_API_TOKEN=${XUI_API_TOKEN}
   PORTAL_XUI_API_VERSION=v3
   PORTAL_XUI_INSECURE=false
   EOF

   unset XUI_PASS XUI_API_TOKEN RAW_TOKEN_LINE JWT_SECRET
   docker compose -f docker-compose.prod.yml up -d --build 3x-ui-portal
   docker compose -f docker-compose.prod.yml ps
   ```

   核实端口绑定：

   ```bash
   ss -ltnp | grep -E ':(2053|8080)\b'
   # 两者均应仅绑定 127.0.0.1
   ```

   核实 `3x-ui-portal` 已成功降权为非 root `portal` 且仅保留 `CAP_NET_ADMIN`：

   ```bash
   docker exec 3x-ui-portal sh -c 'id; grep Cap /proc/1/status'
   # 预期输出：
   # uid=10001(portal) gid=10001(portal)
   # CapInh: 0000000000001000
   # CapPrm: 0000000000001000
   # CapEff: 0000000000001000
   # CapAmb: 0000000000001000
   ```

---

### 4.2 Cloudflare Free 控制台逐项配置

前提：已注册免费 Cloudflare 账号（`$0/月`），且 `example.com` 的权威 DNS（NS 记录）已指向 Cloudflare 分配的两台 NS 服务器。

1. **DNS → Records（添加两条橙云代理记录）**：
   - 记录 1：`Type = A`，`Name = panel`，`IPv4 address = <YOUR_VPS_IP>`（如 `203.0.113.10`），**Proxy status = Proxied（橙云）**。
   - 记录 2：`Type = A`，`Name = edge`，`IPv4 address = <YOUR_VPS_IP>`（如 `203.0.113.10`），**Proxy status = Proxied（橙云）**。
2. **SSL/TLS → Overview**：
   - 加密模式设为 **`Full (Strict)`**（严禁使用 `Flexible` 或仅 `Full`，避免降级或自签中间人风险）。
3. **SSL/TLS → Origin Server（签发 15 年 Origin CA 证书）**：
   - 点击 **Create Certificate**：
     - Private key type：`RSA (2048)` 或 `ECDSA`（推荐 ECDSA）
     - Hostnames：`example.com` 与 `*.example.com`
     - Certificate Validity：**15 years**
   - 将生成的 **Origin Certificate** 与 **Private Key** 保存至源站 `/etc/nginx/ssl/`：

     ```bash
     sudo install -d -m 0755 /etc/nginx/ssl
     sudo nano /etc/nginx/ssl/origin-example.com.pem   # 粘贴 Origin Certificate
     sudo nano /etc/nginx/ssl/origin-example.com.key   # 粘贴 Private Key
     sudo chmod 0644 /etc/nginx/ssl/origin-example.com.pem
     sudo chmod 0600 /etc/nginx/ssl/origin-example.com.key
     ```

4. **Network 面板**：
   - 确保 **WebSockets** 为开启（ON）。
   - 确保 **gRPC** 为开启（ON）（Cloudflare Free 计划默认支持 gRPC，无需付费升级）。
   - *(建议)* 在 **SSL/TLS → Edge Certificates** 开启 `Always Use HTTPS` 与 `TLS 1.3`。

---

### 4.3 在 `3x-ui` 创建回环 CF 入站与可选直连 REALITY

所有接入 Cloudflare CDN 的代理入站**均只监听 `127.0.0.1`、关闭自身 TLS（`security: none`）**，由前置 Nginx 在 `443` 统一终结 TLS 并做路径分流。可在门户 `/admin/inbounds` 或 `3x-ui` 原生面板（通过 SSH 隧道 `ssh -p <SSH_PORT> -L 2053:127.0.0.1:2053 ops@<YOUR_VPS_IP>`）创建：

| 入站用途 | 协议 / 传输 | 监听 IP | 监听端口 | Security | 关键参数与随机路径建议 |
| --- | --- | --- | --- | --- | --- |
| **CF 首选主力** | `VLESS + gRPC` | `127.0.0.1` | `10010` | `none` | `serviceName` 设为随机英文标识（如 `grpc-svc-a1b2c3`）。Portal 会自动为 Clash 节点注入浏览器 `grpc-user-agent`，规避 `grpc-go` 默认 UA 触发 CF 403 |
| **CF 全端兜底** | `VLESS + WS` | `127.0.0.1` | `10011` | `none` | `path` 设为随机路径（如 `/ws-a1b2c3d4`），兼容各类老客户端并配合 WS 0-RTT Early Data |
| **CF 备选（可选）** | `VLESS + XHTTP` | `127.0.0.1` | `10012` | `none` | `path` 设为随机路径（如 `/xhttp-e5f6g7h8`），`mode` 设为 `auto` |
| **直连高速（可选）** | `VLESS + REALITY` | `0.0.0.0`（或公网 IP） | `8443` | `reality` | `network: tcp`，`flow: xtls-rprx-vision`，`minClientVer: "0.0.0"`，伪装目标使用第 3.4 节 `openssl s_client` 验证过的非 CF 站点 |

> **隔离原生订阅端口**：`3x-ui` 自带的 `2096` 订阅服务端口无需使用，不要在 UFW 中放行 `2096`，全部订阅流量统一走门户 `/sub/:token`。

---

### 4.4 宿主机 Nginx `443` 反代与防扫配置

禁用默认站点并拆除 `80` 端口监听，避免直接扫描 VPS IP 暴露信息：

```bash
sudo rm -f /etc/nginx/sites-enabled/default
```

1. **`/etc/nginx/conf.d/00-default-drop.conf`（拒接直扫 IP 与未知 SNI 握手）**：

   ```nginx
   server {
       listen 443 ssl http2 default_server;
       listen [::]:443 ssl http2 default_server;
       server_name _;

       ssl_reject_handshake on;
   }
   ```

   > `ssl_reject_handshake on;` 会在 TLS ClientHello 阶段对直接扫 IP 或携带非预期 SNI 的连接直接发送 `unrecognized_name` alert 并断开，**不会吐出任何证书信息**。

2. **`/etc/nginx/conf.d/panel.example.com.conf`（门户网页、订阅与下载中心）**：

   ```nginx
   server {
       listen 443 ssl http2;
       listen [::]:443 ssl http2;
       server_name panel.example.com;

       ssl_certificate     /etc/nginx/ssl/origin-example.com.pem;
       ssl_certificate_key /etc/nginx/ssl/origin-example.com.key;
       ssl_protocols       TLSv1.2 TLSv1.3;
       ssl_ciphers         HIGH:!aNULL:!MD5;

       # 匹配门户本地安装包 512 MB 上传上限（通过 SSH 隧道直连或本地传输时有效）
       client_max_body_size 512m;

       # 安装包大文件下载流式透传，关闭 Nginx 磁盘缓冲
       # 注意：切勿写成 location ^~ /api/downloads/（末尾带斜杠），否则 Nginx 会对 GET /api/downloads 触发 301 重定向
       location ~ ^/api/downloads/[0-9]+/file$ {
           proxy_pass http://127.0.0.1:8080;
           proxy_http_version 1.1;
           proxy_buffering off;
           proxy_request_buffering off;
           proxy_read_timeout 300s;
           proxy_send_timeout 300s;
           proxy_set_header Host $host;
           proxy_set_header CF-Connecting-IP $http_cf_connecting_ip;
           proxy_set_header X-Real-IP $remote_addr;
           proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
           proxy_set_header X-Forwarded-Proto $scheme;
       }

       location / {
           proxy_pass http://127.0.0.1:8080;
           proxy_http_version 1.1;
           proxy_set_header Host $host;
           proxy_set_header CF-Connecting-IP $http_cf_connecting_ip;
           proxy_set_header X-Real-IP $remote_addr;
           proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
           proxy_set_header X-Forwarded-Proto $scheme;
       }
   }
   ```

3. **`/etc/nginx/conf.d/edge.example.com.conf`（代理入口反代，占位符与 4.3 节随机路径保持一致）**：

   ```nginx
   server {
       listen 443 ssl http2;
       listen [::]:443 ssl http2;
       server_name edge.example.com;

       ssl_certificate     /etc/nginx/ssl/origin-example.com.pem;
       ssl_certificate_key /etc/nginx/ssl/origin-example.com.key;
       ssl_protocols       TLSv1.2 TLSv1.3;
       ssl_ciphers         HIGH:!aNULL:!MD5;

       # 关闭代理数据面访问日志，防止高并发长连接写爆 VPS 磁盘
       access_log off;

       # 1. VLESS + gRPC（与 3x-ui serviceName 严格对应，末尾带斜杠匹配 serviceName/Tun 等 RPC 方法）
       location /grpc-svc-a1b2c3/ {
           if ($content_type !~ "application/grpc") {
               return 404;
           }
           client_max_body_size 0;
           grpc_pass grpc://127.0.0.1:10010;
           grpc_read_timeout 1h;
           grpc_send_timeout 1h;
           grpc_set_header X-Real-IP $remote_addr;
       }

       # 2. VLESS + WS（与 3x-ui wsSettings.path 严格对应）
       location = /ws-a1b2c3d4 {
           if ($http_upgrade != "websocket") {
               return 404;
           }
           proxy_pass http://127.0.0.1:10011;
           proxy_http_version 1.1;
           proxy_redirect off;
           proxy_buffering off;
           proxy_read_timeout 1h;
           proxy_set_header Upgrade $http_upgrade;
           proxy_set_header Connection "upgrade";
           proxy_set_header Host $host;
           proxy_set_header X-Real-IP $remote_addr;
           proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
       }

       # 3. 可选：VLESS + XHTTP（若未创建可删除此 location）
       location ^~ /xhttp-e5f6g7h8 {
           client_max_body_size 0;
           proxy_pass http://127.0.0.1:10012;
           proxy_http_version 1.1;
           proxy_buffering off;
           proxy_request_buffering off;
           proxy_read_timeout 1h;
           proxy_set_header Host $host;
           proxy_set_header X-Real-IP $remote_addr;
           proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
       }

       # 根路径与一切未命中请求均直接返回 404
       location / {
           return 404;
       }
   }
   ```

校验并重载 Nginx：

```bash
sudo nginx -t && sudo systemctl enable --now nginx && sudo systemctl reload nginx
```

---

### 4.5 UFW 防火墙锁定与每周自动同步 CF 回源 IP

为了彻底阻止非 Cloudflare 的任意公网 IP 扫描或连接源站 `443` 端口，先把 SSH 和可选直连端口加入白名单，再仅对 Cloudflare 官方回源网段放行 `443/tcp`。

1. **创建 `/usr/local/sbin/sync-cf-ufw.sh`**（带网段行数校验，防止官网拉取异常导致误删全部规则）：

   ```bash
   sudo tee /usr/local/sbin/sync-cf-ufw.sh >/dev/null <<'EOF'
   #!/usr/bin/env bash
   set -euo pipefail

   TMP_V4="$(mktemp)"
   TMP_V6="$(mktemp)"
   trap 'rm -f "$TMP_V4" "$TMP_V6"' EXIT

   curl -fsSL --max-time 15 https://www.cloudflare.com/ips-v4 -o "$TMP_V4"
   curl -fsSL --max-time 15 https://www.cloudflare.com/ips-v6 -o "$TMP_V6"

   # 安全校验：Cloudflare IPv4 官方网段通常 >= 10 条，格式为 CIDR
   V4_COUNT="$(grep -cE '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+/[0-9]+$' "$TMP_V4" || true)"
   V6_COUNT="$(grep -cE '^[0-9a-fA-F:]+/[0-9]+$' "$TMP_V6" || true)"
   if [ "$V4_COUNT" -lt 10 ]; then
     echo "ERROR: Cloudflare IPv4 列表校验失败 (仅 $V4_COUNT 条)，已中止变更以防误锁。" >&2
     exit 1
   fi

   # 仅删除带 'CF-Origin-443' 标记的旧规则，不影响 SSH 与直连端口规则
   while read -r num; do
     [ -n "$num" ] && ufw --force delete "$num" >/dev/null
   done < <(ufw status numbered | awk '/CF-Origin-443/ { gsub(/[\[\]]/, "", $1); print $1 }' | sort -rn)

   while IFS= read -r cidr; do
     [[ "$cidr" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+/[0-9]+$ ]] || continue
     ufw allow proto tcp from "$cidr" to any port 443 comment 'CF-Origin-443' >/dev/null
   done < "$TMP_V4"

   # 若主机启用了 IPv6，同步放行 IPv6 回源网段
   if [ "$V6_COUNT" -ge 5 ] && grep -qs '^IPV6=yes' /etc/default/ufw; then
     while IFS= read -r cidr6; do
       [[ "$cidr6" =~ ^[0-9a-fA-F:]+/[0-9]+$ ]] || continue
       ufw allow proto tcp from "$cidr6" to any port 443 comment 'CF-Origin-443' >/dev/null
     done < "$TMP_V6"
   fi

   echo "OK: 已同步 CF 回源网段 (IPv4=$V4_COUNT, IPv6=$V6_COUNT)"
   EOF

   sudo chmod 0755 /usr/local/sbin/sync-cf-ufw.sh
   ```

2. **初始化基线规则、执行首次同步并开启 UFW**：

   ```bash
   sudo ufw default deny incoming
   sudo ufw default allow outgoing
   sudo ufw allow <SSH_PORT>/tcp comment 'SSH'
   # 仅在启用了直连 VLESS + REALITY 时放行 8443/tcp
   sudo ufw allow 8443/tcp comment 'VLESS REALITY direct'

   sudo /usr/local/sbin/sync-cf-ufw.sh
   sudo ufw --force enable
   sudo ufw status numbered
   ```

3. **配置每周自动同步定时任务（每周日凌晨 04:15 执行）**：

   ```bash
   echo '15 4 * * 0 root /usr/local/sbin/sync-cf-ufw.sh >/var/log/sync-cf-ufw.log 2>&1' \
     | sudo tee /etc/cron.d/sync-cf-ufw >/dev/null
   sudo chmod 0644 /etc/cron.d/sync-cf-ufw
   ```

---

### 4.6 Portal 初始化、自托管规则集、套餐混排与大文件直传

1. **初始化 `/setup` 与 `3x-ui` 连接**：
   - 访问 `https://panel.example.com/setup` 创建首个管理员账号。
   - 登录 **管理后台 → 系统设置**，点击 **测试连接** 确认 `3x-ui` v3 Bearer API 正常连通。
2. **开启并管理统一「Clash 分流规则」与自托管规则集**：
   - 在 **管理后台 → 系统设置 → Clash 分流规则**（默认上游 [Loyalsoldier/clash-rules](https://github.com/Loyalsoldier/clash-rules)）：
     - 将 **规则模式** 设为 **`managed`（托管规则集 + 前置自定义规则）**；
     - **自动同步周期** 保持 `24` 小时；
     - 区块 ① 支持通过单行快捷插入或文本框批量维护前置自定义规则（目标策略组动态读取订阅真实 `proxy-groups`，保存前自动执行 Mihomo 严格语法校验、重复规则去重、冲突拦截与 YAML 干跑）；
     - 区块 ② 默认内置 `private`、`direct`、`proxy`、`cncidr`、`lancidr` 5 套规则集，并支持按需 **+ 添加托管规则集**（`domain` / `ipcidr` / `classical`）、调整匹配顺序、启停开关、自定义目标、单条/全量同步、本地上传覆盖与删除清理缓存；
     - 点击 **立即全量同步**，将已启用的规则集拉取缓存到本地，使其状态均变为 **已就绪**。
   - 同步后，门户将通过 `https://panel.example.com/clash-rules/<name>.txt` 免登录只读托管（自带 `ETag` 与 `gzip` 压缩），成员客户端更新订阅时无需直连 GitHub。
   - 同页的 **Clash 订阅参数与自动测速（auto）策略组** 建议保持默认：`auto` 策略组、`url-test`、启用 `lazy: true` 惰性测速、启用 WS `0-RTT Early Data`、默认 `gRPC User-Agent` 使用浏览器 UA。
3. **两套示范套餐参数表（在 `/admin/plans` 创建）**：

   #### 示范套餐 A：纯 CF 优选套餐（高隐身、抗封锁）
   利用「**批量添加 CF 入口**」按钮，把同一个回环 `VLESS + gRPC` 入站（或 `VLESS + WS`）同时绑定到多个不同网段的 Cloudflare 优选 IP/域名；所有节点自动进入 `auto` 组，而 `3x-ui` 客户端同步与成员流量统计自动按入站 ID 去重：

   | 绑定行 | 目标入站 | Display Remark | Public Host（优选 IP/域名） | Public Port | TLS Override | SNI | gRPC ServiceName / WS Path |
   | --- | --- | --- | --- | --- | --- | --- | --- |
   | 1 | `#1 VLESS-gRPC` | `CF-gRPC-01` | `198.51.100.11` | `443` | `tls` | `edge.example.com` | 留空跟随入站（`grpc-svc-a1b2c3`） |
   | 2 | `#1 VLESS-gRPC` | `CF-gRPC-02` | `198.51.100.12` | `443` | `tls` | `edge.example.com` | 留空跟随入站 |
   | 3 | `#2 VLESS-WS` | `CF-WS-01` | `edge.example.com` | `443` | `tls` | `edge.example.com` | `WS Host=edge.example.com`, `WS Path=/ws-a1b2c3d4` |

   #### 示范套餐 B：全速混合套餐（直连 REALITY + CF 多优选同机零漂移进 `auto`）
   将直连 `VLESS + REALITY` 与多个 CF 优选入口绑入同一个套餐，Clash 客户端会根据延迟与容差（默认 `tolerance: 80ms`）在直连高速与 CF 优选之间同机零漂移自动择优：

   | 绑定行 | 目标入站 | Display Remark | Public Host | Public Port | Flow | TLS Override | SNI |
   | --- | --- | --- | --- | --- | --- | --- | --- |
   | 1 | `#4 Direct-REALITY` | `Direct-REALITY` | `<YOUR_VPS_IP>`（如 `203.0.113.10`） | `8443` | `xtls-rprx-vision` | 留空（跟随 REALITY） | 留空（跟随入站伪装域名） |
   | 2 | `#1 VLESS-gRPC` | `CF-gRPC-01` | `198.51.100.11` | `443` | — | `tls` | `edge.example.com` |
   | 3 | `#1 VLESS-gRPC` | `CF-gRPC-02` | `198.51.100.12` | `443` | — | `tls` | `edge.example.com` |
   | 4 | `#2 VLESS-WS` | `CF-WS-01` | `edge.example.com` | `443` | — | `tls` | `edge.example.com` |

4. **突破 Cloudflare Free 单次请求 100 MB 上传限制（上传大体积客户端安装包）**：
   - 门户 `/admin/downloads` 支持上传最高 **512 MB** 的本地安装包（且 Nginx 已设置 `client_max_body_size 512m`），但 **Cloudflare Free 边缘会拦截超过 100 MB 的单次上传请求（HTTP 413）**。
   - 解决方法：管理员本地建立一条 SSH 端口转发隧道，直接绕过 Cloudflare 经隧道把大文件传给 `127.0.0.1:8080`：

     ```bash
     # 在管理员本地电脑执行
     ssh -N -p <SSH_PORT> -L 18080:127.0.0.1:8080 ops@<YOUR_VPS_IP>
     ```

   - 然后在本地使用 **Chrome / Edge / Firefox** 访问 **`http://127.0.0.1:18080/admin/downloads`** 登录后台（现代 Chromium/Firefox 将 `127.0.0.1` 视为安全上下文允许 `Secure` Cookie，部分 Safari 版本在非 HTTPS 下会拦截登录 Cookie），上传 100 MB–512 MB 的桌面客户端安装包（如 Windows/macOS 客户端）。上传完成后关闭隧道；成员后续从 `https://panel.example.com` 下载文件为服务端下行响应，不受 Cloudflare 100 MB 上传限制影响。

---

## 五、设备码（HWID）限制专题：`track` 与 `strict` 模式

### 5.1 为什么不用传统 `limitIp` 而用 HWID？

传统代理面板依赖 Xray 的 `limitIp`（统计并发来源 IP 数），在以下两种常见场景中会严重误判：
1. **套 Cloudflare 反代**：若回环入站或网关层连接数统计受限，多个成员经过同一边缘节点或共享办公室 Wi-Fi 时来源出口 IP 完全相同，导致不同成员互相顶掉或无法计数。
2. **移动网络与双栈切换**：成员手机在 Wi-Fi 与 5G 间切换一次，IP 变更极易被误判为「多台设备同时在线」。

`3x-ui-portal` 在订阅端点 `/sub/:token` 自动解析客户端请求头中的硬件与设备元信息：
- `X-HWID`（客户端设备唯一硬件标识，最多截取 128 字符）
- `X-Device-Model`（设备型号）
- `X-Device-OS`、`X-Ver-OS`（系统名称与版本）
- `X-App-Version`（客户端版本号）
- 并结合 `CF-Connecting-IP` / `X-Forwarded-For` / `X-Real-IP` 记录真实来访 IP，在 SQLite 事务内原子执行「首次登记绑定」或「已有设备续期刷新」。

### 5.2 三种校验模式对比（`off` / `track` / `strict`）

在 **管理后台 → 系统设置 → HWID 设备校验模式** 中切换：

| 模式 | 携带 `X-HWID` 的请求 | 未携带 `X-HWID` 的请求 | 适用场景 |
| --- | --- | --- | --- |
| **`off`（关闭）** | 不记录、不拦截 | 放行 | 内部完全不限制设备数量，仅靠流量配额治理 |
| **`track`（追踪模式，推荐默认）** | 自动登记设备；超过套餐 `device_limit` 返回 `HTTP 403` | **兼容放行**（不拦截老客户端，也不占设备列表记录） | 成员客户端版本不统一、兼顾 Clash Verge Rev 等客户端 |
| **`strict`（严格模式）** | 自动登记设备；超过套餐 `device_limit` 返回 `HTTP 403` | **直接拦截返回 `HTTP 403`** | 团队统一使用支持 HWID 的指定客户端，对设备共享做硬管控 |

### 5.3 客户端兼容性与关键避坑

- **推荐与支持 `X-HWID` 的客户端（完美适配 `track` 与 `strict`）**：
  - 首选推荐 **[Clash Mi](https://github.com/KaringX/clashmi)**（请在 Clash Mi 的订阅配置中开启 **`X-HWID`** 开关后刷新一次订阅，即可自动登记设备并更新设备列表）。
  - 亦支持 **FlClashX**（FlClash 社区衍生版）、**Koala Clash**、**Karing**、**Happ**、**Hiddify** 等支持硬件标识的客户端。
- **关键避坑 — 标准版 Clash Verge Rev（v2.4–v2.6）默认不发送 `X-HWID`**：
  - 在 **`track`** 模式下：标准版 Clash Verge Rev 可以正常拉取订阅与使用节点，但门户「我的设备」列表不会出现该电脑记录（这是正常兼容放行行为，并非故障）。
  - **如果团队成员正在使用标准版 Clash Verge Rev，切勿将系统切换为 `strict` 模式**；否则成员更新订阅时会直接被门户拦截并返回 `HTTP 403`（提示要求更换支持 HWID 的客户端，如 [Clash Mi](https://github.com/KaringX/clashmi)）。

### 5.4 自助解绑、强制踢出、重置清空与现场验收命令

- **成员滚动 7 天限频自助解绑**：成员可在个人仪表盘「我的设备（HWID）」列表中解绑旧设备释放名额，默认每滚动 7 天最多解绑 `2` 次（可在系统设置 `self_unbind_weekly_limit` 调整，设为 `0` 则仅管理员可操作）。
- **管理员强制踢出**：在 **管理后台 → 用户管理** 中点击对应成员的设备列表，可单台解绑或一键清空设备。
- **重置订阅清空旧设备**：成员点击「重置订阅」或管理员重置其订阅时，系统会轮换 `/sub/:token` 与 `3x-ui` 节点 UUID，并**自动清空该成员名下全部旧 HWID 设备记录**。
- **现场验收 `track` / `strict` 是否生效**：

  ```bash
  # 1. 模拟支持 HWID 的客户端拉取订阅（应返回 200 并登记为 test-device-001）
  curl -fsSI \
    -H "X-HWID: test-device-001" \
    -H "X-Device-Model: TestBook-Pro" \
    -H "X-Device-OS: macOS" \
    -H "X-Ver-OS: 15.0" \
    -H "X-App-Version: 1.0.0" \
    "https://panel.example.com/sub/<SUB_TOKEN>" | head -n 10

  # 2. 模拟不携带 X-HWID 的客户端（例如标准版 Clash Verge Rev）：
  #    - 在 track 模式下应返回 200 OK
  #    - 在 strict 模式下应返回 403 Forbidden
  curl -i -sS -A "clash-verge/v2.5.0" "https://panel.example.com/sub/<SUB_TOKEN>" | head -n 5
  ```

---

## 六、端到端验收清单、高频踩坑、无损迁移与一键回滚

### 6.1 端到端验收清单（复杂版逐项核验）

| 检查项 | 执行命令（在管理员本地电脑或测试机执行） | 预期结果 |
| --- | --- | --- |
| **1. 直扫 IP 拒接握手** | `openssl s_client -connect <YOUR_VPS_IP>:443 </dev/null` | 在 UFW 拦截下超时被拒；若从同网段探测，Nginx `ssl_reject_handshake on` 应直接返回握手失败且**不吐出任何域名或证书** |
| **2. UFW 拦截非 CF 访问 `443`** | 从非 Cloudflare 的普通公网机执行 `curl -m 5 -kI https://<YOUR_VPS_IP>:443` | 连接超时（被 UFW 默认丢弃，且 `2053`/`8080`/`2096` 均不可达） |
| **3. 严格 CA 验签 `/healthz`** | `curl -fsS https://panel.example.com/healthz` | 返回 `{"status":"ok"}`，证书链经 Cloudflare `Full (Strict)` 校验通过 |
| **4. 规则集 gzip 拉取** | `curl -fsSI -H "Accept-Encoding: gzip" https://panel.example.com/clash-rules/proxy.txt` | 返回 `HTTP/2 200`，含 `content-encoding: gzip`、`etag` 与 `cache-control: public, max-age=3600` |
| **5. 订阅自适应下发** | `curl -fsS -A "mihomo/1.19" "https://panel.example.com/sub/<SUB_TOKEN>" \| grep -E "support-x25519mlkem768\|grpc-user-agent\|clash-rules"` | 同时命中 REALITY 后量子字段、CF gRPC 浏览器 UA 与自托管规则集 URL |
| **6. 实测代理出口 IP** | 客户端分别切换 `Direct-REALITY`、`CF-gRPC-01`、`CF-WS-01` 后执行 `curl -fsS https://api.ipify.org`（或通过本地代理端口 `curl -fsS --socks5-hostname 127.0.0.1:7890 https://api.ipify.org`） | 三条链路均稳定返回 VPS 真实出口 IP `<YOUR_VPS_IP>`，无报错、无 403 |

---

### 6.2 高频踩坑速查表

| 现象 / 报错 | 根因定位 | 解决方式 |
| --- | --- | --- |
| `3x-ui` 连通测试报 `401 Unauthorized` | `3x-ui v3.x` 执行 `setting -getApiToken` 输出带 `apiToken: ` 前缀，整行写入了 `.env` | 使用 `sed -E 's/^.*apiToken:[[:space:]]*//'` 剥离前缀并只保留纯 Token；若首次启动已将错误值持久化到 SQLite，修改 `.env` 不会覆盖已存配置，需在门户后台「系统设置」重新填写纯 Token 保存并点测试连接 |
| `VLESS + REALITY` 客户端报错或 Mihomo 连不上 | 远端 `Xray 26.7.11+` 未设 `minClientVer` 或客户端未启用后量子密钥协商（`Xray 26.9.8+`） | 通过门户 `/admin/inbounds` 创建 REALITY 入站（默认自动填 `minClientVer: "0.0.0"`）；Clash 订阅自动带 `support-x25519mlkem768: true` |
| `VLESS + gRPC` 过 Cloudflare 间歇性报 `403` | `grpc-go` 默认 `User-Agent` 易被 Cloudflare WAF/Bot 规则拦截 | 本门户已自动注入桌面浏览器 `grpc-user-agent`（也可在系统设置或套餐绑定中覆盖） |
| 后台上传桌面端安装包报 `413` 或超时 | Cloudflare Free 限制单次 HTTP 请求体上限为 `100 MB` | 用 `ssh -N -p <SSH_PORT> -L 18080:127.0.0.1:8080 ops@<YOUR_VPS_IP>` 走本地隧道访问 `http://127.0.0.1:18080/admin/downloads` 上传（支持最高 512 MB） |
| 成员使用标准版 Clash Verge Rev 订阅报 `403` | 标准版 Clash Verge Rev（v2.4–v2.6）默认不发送 `X-HWID`，而后台开启了 `strict` 模式 | 将后台 HWID 模式改回 `track`（仅对支持 HWID 的客户端记账，老客户端兼容放行），或改用 [Clash Mi](https://github.com/KaringX/clashmi) 并在订阅配置中开启 `X-HWID` 开关 |
| 新购 Ubuntu VPS 刚传几个包就磁盘满 | Ubuntu 安装器默认 LVM 只分了 50% 容量给根逻辑卷 | 执行 `sudo lvextend -l +100%FREE -r /dev/mapper/ubuntu--vg-ubuntu--lv` 在线无损扩容 |
| 后台网卡流量监控提示「L3 Conntrack 已降级」 | 宿主机未启用 `nf_conntrack_acct=1` / `nf_conntrack_netlink`，或容器缺少 `network_mode: host` / `user: "0:0"` 降权保留 `CAP_NET_ADMIN`（非 root 仅写 `cap_add: [NET_ADMIN]` 时 `CapEff` 仍为 `0`） | 检查 `sysctl net.netfilter.nf_conntrack_acct` 是否为 `1` 与 `lsmod \| grep nf_conntrack_netlink`；确认 `docker-compose.prod.yml` 已配 `network_mode: host`、`user: "0:0"`、`cap_drop: [ALL]`、`cap_add: [NET_ADMIN, SETUID, SETGID]`，并用 `docker exec 3x-ui-portal sh -c 'id; grep Cap /proc/1/status'` 确认输出 `uid=10001(portal)` 且 `CapEff=0000000000001000` |

---

### 6.3 无损换机迁移（成员订阅链接永久不变）

更换新 VPS 时，只要保留域名与数据库，**所有成员无需重新导入订阅链接**：

1. **旧机打包核心数据（建议先短暂停写或确认无并发写）**：

   ```bash
   cd /opt/3x-ui-portal
   mkdir -p ~/migration-backup

   # 1. 备份 .env 与 compose 配置
   cp .env docker-compose*.yml ~/migration-backup/

   # 2. 使用 sqlite3 或容器文件拷贝安全导出 portal_data（含 portal.db、downloads/、rulesets/）
   docker run --rm -v 3x-ui-portal_portal_data:/data -v ~/migration-backup:/backup alpine \
     tar czf /backup/portal_data.tar.gz -C /data .

   # 3. 同步备份 xui_db（含所有入站配置与已分配成员 UUID）
   docker run --rm -v 3x-ui-portal_xui_db:/etc/x-ui -v ~/migration-backup:/backup alpine \
     tar czf /backup/xui_db.tar.gz -C /etc/x-ui .
   ```

2. **新机恢复数据与 Nginx / UFW**：
   - 按第 2 章与第 4.1–4.5 节在新机准备好基线、Nginx（复用同一份 15 年 Origin CA 证书）与 UFW，但不急于启动业务写入。
   - 先创建空卷并还原备份：

     ```bash
     cd /opt/3x-ui-portal
     # 假定已将 migration-backup 传至新机 ~/migration-backup 并恢复 .env 与 compose 文件
     docker compose -f docker-compose.prod.yml up --no-start
     docker run --rm -v 3x-ui-portal_xui_db:/etc/x-ui -v ~/migration-backup:/backup alpine \
       tar xzf /backup/xui_db.tar.gz -C /etc/x-ui
     docker run --rm -v 3x-ui-portal_portal_data:/data -v ~/migration-backup:/backup alpine \
       tar xzf /backup/portal_data.tar.gz -C /data

     docker compose -f docker-compose.prod.yml up -d --build
     ```

3. **切换 DNS 与套餐直连 IP**：
   - 在 Cloudflare DNS 控制台将 `panel.example.com` 与 `edge.example.com` 的 `A` 记录 IP 修改为**新机 IP**（橙云自动几秒内生效）。
   - 若套餐绑定了直连 REALITY 节点，进入新机门户 `/admin/plans` 将其 `Public Host` 更新为新机 IP；待成员客户端下一次自动更新订阅即完成全量无感切换。

---

### 6.4 一键卸载 / 回滚命令

> **警告**：以下命令中的 `down -v` 会永久清除容器与挂载数据卷（`portal_data` 与新建的 `xui_db`）。操作前请先按 6.3 节做好备份。

- **简单版本全量卸载**：

  ```bash
  cd /opt/3x-ui-portal && docker compose -f docker-compose.simple.yml down -v
  ```

- **复杂版本全量卸载（含移除 Nginx 站点与 CF UFW 规则）**：

  ```bash
  cd /opt/3x-ui-portal && docker compose -f docker-compose.prod.yml down -v
  sudo rm -f /etc/nginx/conf.d/00-default-drop.conf /etc/nginx/conf.d/panel.example.com.conf /etc/nginx/conf.d/edge.example.com.conf
  sudo nginx -t && sudo systemctl reload nginx
  sudo rm -f /etc/cron.d/sync-cf-ufw /usr/local/sbin/sync-cf-ufw.sh
  ```

- **仅移除 `3x-ui-portal`（保留已运行的 `3x-ui` 与代理入站）**：

  ```bash
  # 将 <compose_file> 替换为 docker-compose.simple.yml 或 docker-compose.prod.yml
  cd /opt/3x-ui-portal && docker compose -f <compose_file> rm -sf 3x-ui-portal && docker volume rm 3x-ui-portal_portal_data
  ```

---

## 附录：完整环境变量参考表（与 `internal/config/config.go` 一致）

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `PORTAL_LISTEN` | `:8080` | HTTP 监听地址（复杂版建议 `127.0.0.1:8080`） |
| `PORTAL_DATA_DIR` | `./data` | 持久化基础目录（Docker 挂载命名卷至 `/data`） |
| `PORTAL_DB_PATH` | `<PORTAL_DATA_DIR>/portal.db` | 自定义 SQLite 数据库文件路径 |
| `PORTAL_DOWNLOADS_DIR` | `<PORTAL_DATA_DIR>/downloads` | 自定义本地托管安装包存储目录 |
| `PORTAL_RULESETS_DIR` | `<PORTAL_DATA_DIR>/rulesets` | 自定义自托管 Clash 规则集缓存目录 |
| `PORTAL_PUBLIC_BASE_URL` | *（空，自动推导）* | 门户对外基准 URL（如 `https://panel.example.com`），用于生成订阅与邀请链接 |
| `PORTAL_JWT_SECRET` | *（空，首次自动生成并持久化）* | 固定 JWT 会话签名密钥（推荐 `openssl rand -hex 32`） |
| `PORTAL_SESSION_TTL_HOURS` | `6` | 登录会话有效期（小时，范围 `1`–`720`） |
| `PORTAL_COOKIE_SECURE` | `false` | HTTPS 部署务必设为 `true`；仅无 HTTPS 裸跑时设为 `false` |
| `PORTAL_TRUST_PROXY` | `true` | 是否信任反代透传的 `CF-Connecting-IP` / `X-Forwarded-For` / `X-Real-IP` |
| `PORTAL_SYNC_INTERVAL` | `60` | 多入站流量汇总与超流/到期检查周期（秒，最低 `5`） |
| `PORTAL_PROBE_INTERVAL` | `120` | 单机节点实时探活周期（秒，最低 `10`；亦可后台动态调整） |
| `PORTAL_TRAFFIC_SAMPLE_INTERVAL` | `300` | 三层网卡流量监控采样周期（秒，最低 `30`；亦可后台动态调整） |
| `PORTAL_ACCESS_LOG_PATH` | *（空）* | 可选：Nginx / Caddy 访问日志只读路径（留空关闭，用于 L2 反代来源 IP 归因） |
| `PORTAL_CONNTRACK_MODE` | `auto` | Linux 内核 `nf_conntrack` 连接记账模式：`auto`（自动检测并优雅降级）\| `off` |
| `PORTAL_IP_GUARD_LOG_PATH` | *（空）* | 可选：宿主机防火墙拒绝日志专用目录内的只读日志路径（如 `/var/log/portal-ip-guard/ufw.log`），详见 [本机 IP 防护说明](./local-ip-guard.md) |
| `PORTAL_IP_GUARD_TARGET_PORTS` | *（空）* | 可选：本机 IP 防护作用的直连业务 TCP 端口列表（如 `8443`）；留空或与受保护端口冲突时禁止写入 |
| `PORTAL_IP_GUARD_SSH_PORTS` | `22` | 受保护且从异常日志排除的 SSH 端口列表（`22` 始终自动包含） |
| `PORTAL_IP_GUARD_PROTECTED_PORTS` | *（空）* | 额外受保护端口列表（`443`、SSH、门户端口与 `3x-ui` 面板端口始终受保护） |
| `PORTAL_IP_GUARD_SCAN_INTERVAL` | `30` | 本机 IP 防护被动日志扫描与到期对账周期（秒，最低 `5`） |
| `PORTAL_IP_GUARD_NFT_BIN` | `nft` | 本机 IP 防护调用的 `nft` 命令路径 |
| `PORTAL_ADMIN_USER` | *（空）* | 可选：首次启动自动创建管理员用户名；留空则通过 `/setup` 网页向导初始化 |
| `PORTAL_ADMIN_PASS` | *（空）* | 可选：首次启动自动创建管理员密码；留空则通过 `/setup` 网页向导初始化 |
| `PORTAL_XUI_BASE_URL` | *（空）* | 可选：预填 `3x-ui` 面板地址（支持随机子路径如 `/panel-xxxxxx`） |
| `PORTAL_XUI_AUTH_MODE` | `session` | `bearer`（推荐 `3x-ui v3.x` Token）或 `session`（用户名 + 密码） |
| `PORTAL_XUI_API_TOKEN` | *（空）* | `bearer` 模式使用的 `3x-ui v3.x` 纯 API Token（注意剥离 `apiToken: ` 前缀） |
| `PORTAL_XUI_USERNAME` | *（空）* | `session` 模式使用的 `3x-ui` 管理员用户名 |
| `PORTAL_XUI_PASSWORD` | *（空）* | `session` 模式使用的 `3x-ui` 管理员密码 |
| `PORTAL_XUI_API_VERSION` | `auto` | `auto` \| `v3` \| `v2` |
| `PORTAL_XUI_INSECURE` | `false` | 当 `3x-ui` 面板自身启用自签 HTTPS 证书时设为 `true` |
