# 3x-ui-portal

[English Documentation](./README_EN.md)

面向 10–50 人内部团队的 [3x-ui](https://github.com/MHSanaei/3x-ui) 轻量级外挂自助门户。**纯团队协作定位，不含任何支付、金额、充值或商业机场字段**，编译后为单个零外部依赖二进制（内置 Vue 3 前端 + 纯 Go SQLite）。

## 核心特性

- **双版本 3x-ui API 兼容**：
  - 同时支持 `3x-ui v3.x`（Bearer Token / Session）与 `3x-ui v2.x`（Session Cookie 自动登录与过期自动重登重试），支持 `auto` 自动识别及带子路径的面板地址（如 `http://127.0.0.1:2053/panel-path`）。
- **无金额团队套餐与对外入口覆盖**：
  - 套餐仅包含流量上限（GB）、有效天数、设备上限（同步 3x-ui `limitIp`）、重置周期（每月 / 每 30 天 / 不重置）以及绑定的入站列表。
  - 支持为每个绑定入站配置**对外显示别名、Public Host、Public Port、SNI、WS/XHTTP Host 与 TLS Override**，完美解决 Cloudflare 优选域名或 Nginx 443 反代场景下原入站监听 `127.0.0.1:18443` 无法直连的问题。
- **邀请码自助注册（无需邮箱/SMTP）**：
  - 支持单个自定义或批量生成随机邀请码，可限制绑定套餐、有效时间与最大使用次数；SQLite 事务内原子校验与扣减（防并发超发），注册成功自动在 3x-ui 对应入站开户，若开户失败自动回滚不留脏数据。
- **统一自适应订阅端点（`/sub/:token`）**：
  - 自动按 `User-Agent` 识别客户端（`clash` / `mihomo` / `stash` / `flclash` / `verge` 输出带自动测速与国内直连分流规则的 **Clash / Mihomo YAML**；其余输出标准 **V2Ray Base64**），也支持 `?format=clash|v2ray` 显式指定。
  - 支持 `VLESS`（TCP/WS/gRPC/XHTTP + TLS/REALITY）、`VMess`、`Trojan`、`Shadowsocks` 节点生成。
  - 标准下发 `Subscription-Userinfo`、`Profile-Title`、`Profile-Update-Interval` 响应头。
  - 成员可在个人中心一键复制、一键导入 Clash / Shadowrocket、浏览器本地生成二维码（不调第三方外链），并支持**一键重置订阅链接**（同步轮换 3x-ui UUID 并立即作废旧链）。
- **多入站总流量汇总与周期重置守护**：
  - 后台定时拉取并汇总成员跨入站上传/下载流量；触发流量上限或到期后自动在 3x-ui 停用该成员全部入站客户端；到达重置周期且未到期时自动在 3x-ui 重置流量、清零本地记录并重新启用。
- **订阅层 HWID 硬件设备管理与成员限频自助解绑**：
  - 订阅端点自动提取 `X-HWID`、`X-Device-Model`、`X-Device-OS`、`X-Ver-OS`、`X-App-Version`、`User-Agent` 及真实客户端 IP（兼容 `CF-Connecting-IP` / `X-Forwarded-For`），彻底解决套 Cloudflare 或同公司 Wi-Fi 出口 IP 相同导致的设备计数失准问题。
  - 后台可灵活切换三种 HWID 校验模式：`off`（关闭）、`track`（默认，携带 `X-HWID` 时按设备上限严格原子校验，老客户端兼容放行）、`strict`（强制要求支持 HWID 的客户端，未携带返回 `403`）。
  - 成员可在个人中心查看已绑设备并按 **7 天限频额度** 自助解绑旧设备（默认每 7 天 2 次，设为 `0` 可关闭成员自助解绑）；管理员在成员管理中可查看设备与解绑审计日志、不受限频约束强制踢出单台或一键清空；重置订阅链接时自动清空旧设备绑定记录。
- **单机节点实时在线探活状态灯**：
  - 后台定时探活当前单机 3x-ui 套餐绑定入站（自动按 `target_host:target_port` 去重，优先探活覆盖配置中的 `public_host:public_port`，未覆盖且监听 `0.0.0.0` / `::` 时自动探测 `127.0.0.1:<port>`）；支持 TCP 与 TCP+TLS（带 SNI、允许自签证书）探活，实时分级为 `online`（`<1500ms`）/ `degraded`（`>=1500ms`）/ `offline` / `unknown`，并在内存中维护最近 10 次可用率。
  - 成员端个人中心展示脱敏后的套餐节点状态灯、协议标签、实时延迟与可用率（绝不暴露内网地址或真实源站信息）；管理员概览页可查看全部节点详情与错误信息并支持一键「立即探活」。
- **客户端安装包本地托管 & 内置中文教程**：
  - 管理员可在后台直接上传客户端安装包到本地 `downloads/` 目录（自动防目录穿越并计算 SHA256），提供无需登录即可裸网直连下载的 `/api/downloads/:id/file` 接口，也支持外部镜像链接。
  - 首次启动自动预置覆盖 `v2rayN`、`Clash Verge Rev`、`Shadowrocket`、`v2rayNG` / `Hiddify` 的中文入门教程，后台支持 Markdown 实时预览编辑。

## 快速部署

### 方式一：Docker Compose（推荐）

```bash
cp .env.example .env
# 按需修改 .env 中的端口、域名与 3x-ui 参数
docker compose up -d --build
```

启动后访问 `http://127.0.0.1:8080`：
- 若未在 `.env` 中配置 `PORTAL_ADMIN_USER` / `PORTAL_ADMIN_PASS`，页面会自动引导至 `/setup` 创建首个管理员。
- 登录后进入 **管理后台 → 3x-ui 与站点设置** 填写 3x-ui 地址并测试连通，再创建套餐与邀请码即可发给团队成员使用。

### 方式二：从源码构建单二进制

前置依赖：Go 1.26+、Node.js 22+。

```bash
make all
# 生成的单二进制位于 ./bin/3x-ui-portal
PORTAL_LISTEN=:8080 PORTAL_DATA_DIR=./data ./bin/3x-ui-portal
```

## 常用环境变量

详见 [`.env.example`](./.env.example)：

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `PORTAL_LISTEN` | `:8080` | HTTP 监听地址 |
| `PORTAL_DATA_DIR` | `./data` | SQLite 数据库与本地托管安装包存储目录 |
| `PORTAL_PUBLIC_BASE_URL` | *(自动推导)* | 门户对外访问域名（如 `https://portal.example.com`），用于生成订阅与邀请链接 |
| `PORTAL_JWT_SECRET` | *(首次自动生成并持久化)* | JWT 会话签名密钥 |
| `PORTAL_COOKIE_SECURE` | `false` | HTTPS 部署时建议设为 `true` |
| `PORTAL_SYNC_INTERVAL` | `60` | 多入站流量汇总与状态检查周期（秒） |
| `PORTAL_PROBE_INTERVAL` | `120` | 单机节点实时探活周期（秒，最低 `10`，亦可在管理后台动态修改） |
| `PORTAL_ADMIN_USER` / `PORTAL_ADMIN_PASS` | *(空)* | 首次启动自动初始化管理员；留空则通过网页 `/setup` 初始化 |
| `PORTAL_XUI_BASE_URL` | *(空)* | 可选：首次启动预填 3x-ui 地址（如 `http://127.0.0.1:2053/panel-path`） |

## 反向代理建议（Nginx 示例）

```nginx
server {
    listen 443 ssl http2;
    server_name portal.example.com;

    client_max_body_size 512m;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

## 开发与测试

```bash
# 运行全部单元测试与 E2E 集成测试（开启竞态检测）
go test -race -v ./...

# 前端开发模式（代理至本地 :8080）
cd web && npm ci && npm run dev
```

## 开源协议

[MIT License](./LICENSE)
