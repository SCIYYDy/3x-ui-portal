# Portal 本机 IP 防护（最小版）部署、使用与停用说明

本文说明如何在不新增常驻服务、不改变门户注册/登录/订阅与对外访问方式、不修改现有防火墙基线的前提下，按需启用、核对、恢复或停用 `3x-ui-portal` 内置的**本机 IP 防护**功能。

---

## 1. 功能边界与安全约束

- **被动只读日志**：仅被动读取宿主机防火墙已拒绝的入站 TCP 日志（如 UFW `[UFW BLOCK]` 或 nftables/iptables `DROP` 日志），自动排除非 TCP、出站/转发、回环、SSH、CF 回源 `443`、本机监听业务端口（`/proc/net/tcp{,6}` + 3x-ui 活跃入站）及本功能自身封禁记录。异常记录保留 `7` 天。
- **监听端口探测失败保护（Fail-Closed）**：若无法读取本机 `/proc/net/tcp{,6}` 监听端口表，后端不会将其静默视为“无监听端口”，而是明确提示不可用并暂停被动入库与自动封禁，防止误判正常监听服务。
- **自动封禁判定**：每个来源 IP 在**连续两个不重叠的 5 分钟窗口**内，每窗均命中**至少 `10` 个不同被拒的关闭 TCP 目标端口**，才自动封禁 `1` 小时。单窗达标仅标记可疑；单端口重试、无关流量或带宽均不触发封禁。自动封禁开关**默认关闭**，且开启开关前与手动解封前的旧窗口证据均不会因日志重放触发新封禁。
- **严格隔离的 nftables 专表**：手动与自动封禁仅写入专表 `table inet portal_ip_guard`，且仅拦截**明确配置的直连业务 TCP 目标端口（如 `8443`）的新入站连接（`ct state new`）**。
  - 显式放行 `iifname "lo" accept` 与 `ct state established,related accept`。
  - 绝不执行全端口封禁，不影响 SSH、CF 回源 `443`、门户 `8080`、`3x-ui` 面板端口、已建立连接及既有 UFW/iptables/nftables 规则。
  - 每次核对均回读并验证专表中的 `input` 链（`filter`/`input`/`policy accept`）、回环与已建立连接放行规则、目标端口集合及 IP 集合；读取失败、权限丢失或规则不匹配时界面明确提示「待核验」或「规则不匹配」，绝不误判已生效。
  - 若 `PORTAL_IP_GUARD_TARGET_PORTS` 未配置、含非法值或与任何受保护入口（`22`、自定义 SSH 端口、`443`、门户监听端口、`3x-ui` 面板端口及自定义受保护端口）冲突，后端严格执行**零写入**并向界面如实提示（若内核中残留旧专表，也会只读提示残留并给出手动清理命令）。
- **保持非 root 运行**：复用既有 `docker-entrypoint.sh`（`setpriv` 降权至 `uid=10001(portal)` 仅保留单项 ambient `CAP_NET_ADMIN`），不开放任意命令或通用防火墙接口。

---

## 2. 启用与部署步骤（专用只读日志目录，兼容 logrotate 重命名轮转）

> **重要避坑：不要用 Docker 单文件挂载 `/var/log/ufw.log:/var/log/ufw.log:ro`！**
> Docker 单文件 bind mount 绑定的是宿主机文件 inode；当 `logrotate` 将 `ufw.log` 重命名为 `ufw.log.1` 并新建 `ufw.log` 时，容器内仍会停留在旧文件 inode，导致永远读不到新日志。也不要直接挂载整机 `/var/log` 目录以防暴露无关系统日志。
> 推荐在宿主机创建**仅存放防火墙拒绝日志的专用目录** `/var/log/portal-ip-guard/`，并通过目录默认 ACL + `logrotate` 保证轮转后的新文件仍对 `UID 10001` 只读可读。

### 2.1 在宿主机准备专用日志目录、rsyslog 分流与轮转 ACL（Ubuntu 22.04/24.04）

1. 开启 UFW 低频拒绝日志（不改变任何既有放行/拒绝规则）：

   ```bash
   sudo ufw logging low
   ```

2. 创建仅含目标日志的专用目录，并为容器非 root 账号 `UID 10001` 配置只读访问与**默认 ACL**（确保后续轮转新建文件自动继承只读权限）：

   ```bash
   sudo apt-get install -y acl
   sudo install -d -m 0750 -o syslog -g adm /var/log/portal-ip-guard
   sudo touch /var/log/portal-ip-guard/ufw.log
   sudo chown syslog:adm /var/log/portal-ip-guard/ufw.log
   sudo chmod 0640 /var/log/portal-ip-guard/ufw.log
   sudo setfacl -m u:10001:rx /var/log/portal-ip-guard
   sudo setfacl -d -m u:10001:r /var/log/portal-ip-guard
   sudo setfacl -m u:10001:r /var/log/portal-ip-guard/ufw.log
   ```

3. 新增 rsyslog 独立分流规则，将 `[UFW BLOCK]` 同步写入 `/var/log/portal-ip-guard/ufw.log`（保留系统原有 `/var/log/ufw.log` 不受影响）：

   ```bash
   cat <<'EOF' | sudo tee /etc/rsyslog.d/21-portal-ip-guard-ufw.conf >/dev/null
   :msg,contains,"[UFW BLOCK]" -/var/log/portal-ip-guard/ufw.log
   EOF
   sudo rsyslogd -N1 && sudo systemctl restart rsyslog
   ```

4. 配置该专用目录的独立 `logrotate` 轮转规则（重命名轮转后新建 `ufw.log` 并重新确保 `u:10001:r` 只读 ACL）：

   ```bash
   cat <<'EOF' | sudo tee /etc/logrotate.d/portal-ip-guard-ufw >/dev/null
   /var/log/portal-ip-guard/ufw.log {
       daily
       rotate 7
       missingok
       notifempty
       compress
       delaycompress
       create 0640 syslog adm
       postrotate
           /usr/bin/setfacl -m u:10001:r /var/log/portal-ip-guard/ufw.log 2>/dev/null || true
           /usr/lib/rsyslog/rsyslog-rotate 2>/dev/null || systemctl kill -s HUP rsyslog 2>/dev/null || true
       endscript
   }
   EOF
   sudo logrotate -d /etc/logrotate.d/portal-ip-guard-ufw
   ```

5. 验证专用目录与权限（确保目录中仅有目标日志，且 `UID 10001` 仅具只读权限）：

   ```bash
   ls -la /var/log/portal-ip-guard
   getfacl /var/log/portal-ip-guard /var/log/portal-ip-guard/ufw.log
   ```

### 2.2 配置 `.env` 与 `docker-compose.prod.yml`

1. 在 `.env` 中显式配置专用目录内的日志路径、直连业务目标端口与实际 SSH 端口：

   ```dotenv
   PORTAL_IP_GUARD_LOG_PATH=/var/log/portal-ip-guard/ufw.log
   PORTAL_IP_GUARD_TARGET_PORTS=8443
   PORTAL_IP_GUARD_SSH_PORTS=22,<YOUR_SSH_PORT>
   # 可选：额外受保护端口与扫描间隔（默认 30 秒，最小 5 秒）
   # PORTAL_IP_GUARD_PROTECTED_PORTS=
   # PORTAL_IP_GUARD_SCAN_INTERVAL=30
   ```

2. 在 `docker-compose.prod.yml`（复用 `network_mode: host` + `cap_drop: [ALL]` + `cap_add: [NET_ADMIN, SETUID, SETGID]` + `user: "0:0"` 瞬间降权为 `portal`）的 `volumes` 中**只读挂载专用目录**（切勿挂整机 `/var/log`）：

   ```yaml
   volumes:
     - portal_data:/data
     - /var/log/portal-ip-guard:/var/log/portal-ip-guard:ro
   ```

   > 若容器以普通桥接模式或无 `CAP_NET_ADMIN` 启动，门户不会崩溃或阻塞，仅在管理概览卡片中如实提示「nftables 专表不可用」。

3. 重建并启动门户（SQLite 启动时自动幂等建表，无需手动执行数据库迁移）：

   ```bash
   docker compose -f docker-compose.prod.yml up -d --build 3x-ui-portal
   ```

---

## 3. 日常使用、只读核对与重启持久化恢复

### 3.1 管理后台操作

1. 登录管理后台 → **运维概览** → **本机 IP 防护** 卡片：
   - 核对状态条：`作用范围：仅 TCP 8443 新连接`、`被动日志：已连接`、`nftables 专表：已核验同步`。
   - **自动封禁**开关默认关闭；确认异常记录与受保护端口符合预期后，再按需手动开启。
   - 点击 **手动封禁**（或从异常记录行点击 **封禁** 预填并修改），支持 `1 小时`、`24 小时`、`7 天`、`永久`，必须填写非空理由；保存后子面板保持打开并展示真实内核回读核验结果。
   - 在异常记录与封禁列表中点击任意 IP，可展开查看端口命中次数、起止时间、封禁时间与到期、操作来源及历史次数；超过首屏条数时可按 IP 过滤或点击「加载更多历史」。
   - 手动解封后，原封禁理由与操作人仍保留在历史列表中，且该 IP 不会因解封前的旧窗口证据立即复封。

### 3.2 宿主机只读核对内核专表

```bash
sudo nft list table inet portal_ip_guard
```

- 当存在生效封禁时，仅可见 `blocked_v4` / `blocked_v6` 集合与 `input` 链（`policy accept`、放行 `lo` 与 `established,related`，仅对 `ct state new tcp dport 8443` 丢弃）。
- 当生效封禁数为 `0` 且配置正常时，该表会自动从内核移除（`list table` 返回不存在属于正常状态）。

### 3.3 持久化与重启恢复说明

- **持久化状态**：所有生效与历史封禁、异常记录、自动封禁开关及日志偏移游标均持久化在 SQLite（`/data/portal.db`）；事件入库与游标推进在同一事务中提交，避免重启重复计数或写入失败漏计。
- **临时封禁内核自超时**：每个非永久封禁写入内核集合时均附带剩余 `timeout`，即使 Portal 容器异常退出，临时封禁仍会在内核自动到期失效。
- **容器重启 / 宿主机重启恢复**：
  - 宿主机重启后内存中的 `nftables` 专表会清空；当 `3x-ui-portal` 随 Docker 自动启动且仍配置了有效 `PORTAL_IP_GUARD_TARGET_PORTS` 与 `CAP_NET_ADMIN` 时，启动初始化会先清理已到期封禁，再将 SQLite 中仍未到期的生效封禁自动恢复至 `table inet portal_ip_guard`。
  - 若重启时缺少 `CAP_NET_ADMIN`、未配置目标端口或目标端口与受保护入口冲突，门户将严格执行**零写入**并在界面如实提示「不可用 / 待核验 / 残留专表」，绝不会误报已同步。

---

## 4. 停用与一键回滚（务必区分“停开关/删配置”与“清内核”）

> **重要提醒**：
> 1. **仅关闭界面「自动封禁」开关不会清除当前已生效的封禁，也不会删除内核专表**，它只停止触发新的自动封禁。
> 2. **仅删除 `.env` 中的 `PORTAL_IP_GUARD_TARGET_PORTS` 或改为冲突端口不会自动清空内核专表**！因为未配置或冲突时后端强制执行零写入保护，已写入内核的 `table inet portal_ip_guard` 会继续残留，直到通过界面先解封或在宿主机执行 `nft delete table` 清理。

### 方式 A：有序停用（先在界面清零再撤配置，推荐）

1. 在管理概览 **本机 IP 防护** 卡片关闭 **自动封禁** 开关。
2. 在 **封禁列表 → 生效中** 逐条点击 **解封**；最后一条生效封禁解除后，门户会自动从内核删除 `table inet portal_ip_guard`。
3. 在宿主机确认专表已清空（应提示 `No such file or directory`）：

   ```bash
   sudo nft list table inet portal_ip_guard
   ```

4. 若决定彻底停用功能，再从 `.env` 清空或注释 `PORTAL_IP_GUARD_LOG_PATH` 与 `PORTAL_IP_GUARD_TARGET_PORTS`，从 `docker-compose.prod.yml` 移除 `/var/log/portal-ip-guard` 挂载，并重启容器：

   ```bash
   docker compose -f docker-compose.prod.yml up -d 3x-ui-portal
   ```

### 方式 B：紧急一键清理宿主机专表（不依赖门户、不影响其他防火墙规则）

若门户已停止、权限丢失、端口配置冲突或出现残留专表告警，直接在宿主机执行以下命令立即删除本功能专表（**仅删除 `inet portal_ip_guard`，绝不影响 UFW、SSH、443、8443 或任何既有规则**）：

```bash
sudo nft delete table inet portal_ip_guard 2>/dev/null || true
sudo nft list table inet portal_ip_guard 2>&1 || true
```

如需同时清理专用日志分流配置与目录：

```bash
sudo rm -f /etc/rsyslog.d/21-portal-ip-guard-ufw.conf /etc/logrotate.d/portal-ip-guard-ufw
sudo systemctl restart rsyslog
sudo rm -rf /var/log/portal-ip-guard
```
