# Portal 本机 IP 防护（最小版）部署、使用与停用说明

本文说明如何在不新增常驻服务、不改变门户注册/登录/订阅与对外访问方式、不修改现有防火墙基线的前提下，按需启用或停用 `3x-ui-portal` 内置的**本机 IP 防护**功能。

---

## 1. 功能边界与安全约束

- **被动只读日志**：仅被动读取宿主机防火墙已拒绝的入站 TCP 日志（如 UFW `[UFW BLOCK]` 或 nftables/iptables `DROP` 日志），自动排除非 TCP、出站/转发、回环、SSH、CF 回源 `443`、正常监听业务端口及本功能自身封禁记录。异常记录保留 `7` 天。
- **自动封禁判定**：每个来源 IP 在**连续两个不重叠的 5 分钟窗口**内，每窗均命中**至少 `10` 个不同被拒的关闭 TCP 目标端口**，才自动封禁 `1` 小时。单窗达标仅标记可疑；单端口重试、无关流量或带宽均不触发封禁。自动封禁开关**默认关闭**。
- **严格隔离的 nftables 专表**：手动与自动封禁仅写入本功能专用表 `table inet portal_ip_guard`，且仅拦截**明确配置的直连业务 TCP 目标端口（如 `8443`）的新入站连接（`ct state new`）**。
  - 显式放行 `iifname "lo" accept` 与 `ct state established,related accept`。
  - 绝不执行全端口封禁，不影响 SSH、CF 回源 `443`、门户 `8080`、`3x-ui` 面板端口、已建立连接及既有 UFW/iptables/nftables 规则。
  - 若 `PORTAL_IP_GUARD_TARGET_PORTS` 未配置、含非法值或与任何受保护入口（`22`、自定义 SSH 端口、`443`、门户监听端口、`3x-ui` 面板端口及自定义受保护端口）冲突，后端直接禁止写入并向界面如实提示不可用。
- **保持非 root 运行**：复用既有 `docker-entrypoint.sh`（`setpriv` 降权至 `uid=10001(portal)` 仅保留单项 ambient `CAP_NET_ADMIN`），不开放任意命令或通用防火墙接口。

---

## 2. 启用与部署步骤（以 Ubuntu + UFW + Docker 生产编排为例）

### 2.1 确认宿主机防火墙拒绝日志可读（无需 root）

1. 开启 UFW 低频拒绝日志（不会改变任何放行/拦截策略）：

   ```bash
   sudo ufw logging low
   ```

2. 确认日志文件存在（通常为 `/var/log/ufw.log`），并为容器非 root 账号 `UID 10001` 授予**只读** ACL（避免放宽全员权限或给容器 root）：

   ```bash
   sudo apt-get install -y acl
   sudo setfacl -m u:10001:r /var/log/ufw.log
   ```

   > 若使用 `logrotate` 轮转 `/var/log/ufw.log`，可在 `/etc/logrotate.d/ufw` 的 `postrotate` 中追加 `setfacl -m u:10001:r /var/log/ufw.log || true`（或配置默认 ACL），确保轮转后新文件仍对 `UID 10001` 只读可读。门户会自动检测 inode 变化与截断并持久化偏移游标，不重复计数、不因历史日志触发封禁。

### 2.2 配置 `.env` 与 `docker-compose.prod.yml`

1. 在 `.env` 中显式配置被动日志路径、直连业务目标端口与实际 SSH 端口：

   ```dotenv
   PORTAL_IP_GUARD_LOG_PATH=/var/log/ufw.log
   PORTAL_IP_GUARD_TARGET_PORTS=8443
   PORTAL_IP_GUARD_SSH_PORTS=22,<YOUR_SSH_PORT>
   # 可选：额外受保护端口与扫描间隔（默认 30 秒，最小 5 秒）
   # PORTAL_IP_GUARD_PROTECTED_PORTS=
   # PORTAL_IP_GUARD_SCAN_INTERVAL=30
   ```

2. 在 `docker-compose.prod.yml`（已复用 `network_mode: host` + `cap_drop: [ALL]` + `cap_add: [NET_ADMIN, SETUID, SETGID]` + `user: "0:0"` 瞬间降权为 `portal`）的 `volumes` 中追加**只读**日志挂载：

   ```yaml
   volumes:
     - portal_data:/data
     - /var/log/ufw.log:/var/log/ufw.log:ro
   ```

   > 若容器以普通桥接模式或无 `CAP_NET_ADMIN` 启动，门户不会崩溃或阻塞，仅在管理概览卡片中如实提示「nftables 专表不可用」。

3. 重建并启动门户（SQLite 启动时自动幂等建表，无需手动执行数据库迁移）：

   ```bash
   docker compose -f docker-compose.prod.yml up -d --build 3x-ui-portal
   ```

---

## 3. 日常使用与只读核对

1. 登录管理后台 → **运维概览**，查看 **本机 IP 防护** 卡片：
   - 核对状态条显示：`作用范围：仅 TCP 8443 新连接`、`被动日志：已连接`、`nftables 专表：已同步`。
   - **自动封禁**开关默认关闭；确认异常记录与受保护端口符合预期后，再按需手动开启。
   - 点击 **手动封禁**（或从异常记录行点击 **封禁** 预填并修改），支持 `1 小时`、`24 小时`、`7 天`、`永久`，必须填写非空理由。
   - 在异常记录与封禁列表中点击任意 IP，可展开查看端口命中次数、起止时间、封禁时间与到期、操作来源及历史次数。
   - 手动解封后，原封禁理由与操作人仍保留在历史列表中，且该 IP 不会因解封前的旧窗口证据立即复封。

2. 宿主机只读核对内核专表（仅存在生效封禁时存在该表；无生效封禁时自动清理）：

   ```bash
   sudo nft list table inet portal_ip_guard
   ```

   预期仅见 `blocked_v4` / `blocked_v6` 集合与 `input` 链（含 `iifname "lo" accept`、`ct state established,related accept` 与仅限 `ct state new tcp dport 8443` 的 `drop` 规则）。

---

## 4. 停用与一键回滚

### 方式 A：界面即时停用（不重启容器）

1. 在管理概览 **本机 IP 防护** 卡片关闭 **自动封禁** 开关。
2. 在 **封禁列表** 逐条点击 **解封**；当最后一条生效封禁解除后，门户会自动从内核删除 `table inet portal_ip_guard`。

### 方式 B：彻底关闭配置并回滚内核专表

1. 从 `.env` 中清空或注释 `PORTAL_IP_GUARD_LOG_PATH` 与 `PORTAL_IP_GUARD_TARGET_PORTS`，并从 `docker-compose.prod.yml` 移除日志挂载后重启容器：

   ```bash
   docker compose -f docker-compose.prod.yml up -d 3x-ui-portal
   ```

2. 如需在宿主机立即清理本功能写入的内核规则（**仅删除本功能专表，不影响 UFW、SSH、443、8443 或任何既有规则**）：

   ```bash
   sudo nft delete table inet portal_ip_guard 2>/dev/null || true
   ```

3. 如需撤销日志 ACL：

   ```bash
   sudo setfacl -x u:10001 /var/log/ufw.log 2>/dev/null || true
   ```
