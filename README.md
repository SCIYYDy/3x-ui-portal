<div align="center">

# 3x-ui-portal

**面向内部团队的 [3x-ui](https://github.com/MHSanaei/3x-ui) 轻量级自助门户。**

[![Go](https://img.shields.io/badge/Go-1.26+-00ADD8?logo=go&logoColor=white)](https://go.dev/)
[![Vue 3](https://img.shields.io/badge/Vue-3-4FC08D?logo=vuedotjs&logoColor=white)](https://vuejs.org/)
[![3X-UI](https://img.shields.io/badge/3X--UI-v3.x%20%26%20v2.x-1677ff)](https://github.com/MHSanaei/3x-ui)
[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](./LICENSE)

**简体中文** | [English](./README.en.md)

<br />

<img src="./docs/assets/demo-walkthrough.gif" alt="3x-ui-portal 完整演示动图" width="100%" />

</div>

---

## 为什么选择 3x-ui-portal？

专为内部团队打造的自助门户 — 无论你是要给现有 `3x-ui` 零侵入补齐成员自助能力，还是从 0 初始化一套全新 `3x-ui` + 门户，都能彻底告别重型商业面板的复杂度与维护负担。

### 1. 极致轻量与零侵入底座

| 单二进制体积 | Docker 镜像体积（完整 / gzip 传输） | 常驻内存占用（实测） | 空闲 CPU 占用（实测） |
| :---: | :---: | :---: | :---: |
| **12.0 MB** | **39.9 MB** *（gzip 10.4 MiB）* | **~4.6–4.8 MiB** | **< 0.1%** |

<sub>数据基于本仓库 `Dockerfile`（`alpine:3.21` / `linux/arm64`）实测，启动后经 `/healthz` 与 Vue 3 前端资源预热并由 `docker stats --no-stream` 多次采样得出，全程无任何外部依赖。</sub>

- **安装极简、零外部依赖** — 内嵌 Vue 3 前端与纯 Go SQLite，不需要 MySQL、Redis 或 SMTP 邮件服务；Docker Compose 或单二进制均可分钟级启动。
- **零侵入、不修改原版 `3x-ui`** — 仅调用 `3x-ui` v3.x / v2.x 官方 REST API，**绝不触碰 `x-ui.db`**、不影响任何在线代理节点，随时可无痕移除。

### 2. 开箱即用的核心特色功能

- **一条链接兼容全端主流客户端** — 单个通用订阅端点（`/sub/:token`）自动识别客户端类型（[Clash Mi](https://github.com/KaringX/clashmi) / Clash Verge Rev / Mihomo / v2rayN / Shadowrocket / v2rayNG / Hiddify 等），免手动格式转换。
- **邀请码自助入组** — 带有效期与使用次数的邀请码机制，成员自助注册后自动在 `3x-ui` 开户，无需配置任何邮件服务。
- **按成员灵活配置不同套餐** — 支持为不同成员分配不同流量配额、有效期、可用入站、设备上限与自动重置周期，并支持按入站覆盖对外域名/优选入口，纯内部协作无支付包袱。
- **成员与多入站流量治理** — 自动聚合每位成员在全部绑定入站的总流量，超流或到期自动停用、到达周期自动重置并恢复可用。
- **成员设备数量硬件限制** — 基于客户端硬件标识（HWID）精准限制成员可使用的设备数量，同时支持成员按规则自助解绑换机，避免账号共享超额及同 Wi-Fi / 套 CDN 误判。标准版 Clash Verge Rev 默认不上报 `X-HWID`，如需设备登记与计数，推荐使用 [Clash Mi](https://github.com/KaringX/clashmi)（在订阅配置中开启 `X-HWID` 开关后刷新一次订阅）。
- **支持教程文档与客户端软件上传** — 管理员可在后台直接上传托管各平台客户端安装包（自动计算 SHA256，成员登录后本地直连下载），并按需在线编写、维护与发布图文 Markdown 使用教程，新人打开门户即可一站式下载并按步骤上手。
- **内置入站管理与实时探活状态灯** — 延续 `3X-UI` 熟悉的操作习惯（支持亮/暗双主题），可在门户后台直接管理入站（`/admin/inbounds`），成员端实时可见节点在线状态灯。

---

## 页面效果预览

### 与原生 3X-UI v3.12.0 界面对比

<p align="center">
  <img src="./docs/assets/ui-compare-3xui.png" alt="3X-UI v3.12.0 与 3x-ui-portal 界面对比图" width="100%" />
</p>

### 成员自助端与管理后台一览

<table>
  <tr>
    <td width="50%">
      <img src="./docs/assets/member-dashboard-light.png" alt="成员个人概览（浅色模式）" width="100%" />
      <p align="center"><sub><b>成员个人概览（浅色模式）</b> — 流量进度条、极简 3 按钮订阅区、节点探活绿灯与已绑硬件设备</sub></p>
    </td>
    <td width="50%">
      <img src="./docs/assets/member-dashboard-dark.png" alt="成员个人概览（深色模式）" width="100%" />
      <p align="center"><sub><b>成员个人概览（深色模式）</b> — 一键切换深色模式，延续 3X-UI 暗黑配色习惯</sub></p>
    </td>
  </tr>
  <tr>
    <td width="50%">
      <img src="./docs/assets/admin-inbounds.png" alt="管理后台入站管理" width="100%" />
      <p align="center"><sub><b>管理后台入站管理（<code>/admin/inbounds</code>）</b> — 直接在门户内启停、新建、编辑与重置 3x-ui 入站</sub></p>
    </td>
    <td width="50%">
      <img src="./docs/assets/downloads-tutorials.png" alt="客户端下载中心" width="100%" />
      <p align="center"><sub><b>客户端软件上传与下载中心</b> — 登录后本地直连托管安装包，自动生成 SHA256 完整性校验</sub></p>
    </td>
  </tr>
</table>

---

## 快速安装与使用

### 🤖 给 AI Agent 的一键安装提示词（复制即用）

直接点击下方代码块右上角复制，粘贴发给 **Claude Code**、**Codex**、**Cursor**、**OpenClaw** 或 **Antigravity** 即可自动完成安全探测、部署、反代与验收：

```text
请先读取并严格遵循 https://raw.githubusercontent.com/SCIYYDy/3x-ui-portal/main/docs/agent-install.zh-CN.md 完成部署与验收。
- 安装模式：[全新初始化 3x-ui + 门户 / 挂载已有 3x-ui，留空则先只读探测并确认]
- 目标环境（SSH 别名 / user@host / local）：[留空则先执行只读环境盘点并向我确认]
- 门户 HTTPS 域名：[例如 portal.example.com，可留空]
- 已有 3x-ui 面板地址（仅挂载模式需要）：[例如 http://127.0.0.1:2053/panel-path，可留空]
```

> 📄 **完整安装操作手册**：[在线预览（GitHub）](./docs/agent-install.zh-CN.md) · [Raw 原文下载（`docs/agent-install.zh-CN.md`）](https://raw.githubusercontent.com/SCIYYDy/3x-ui-portal/main/docs/agent-install.zh-CN.md) · [English Runbook](./docs/agent-install.md)
>
> **双模式支持与内置强制安全护栏**：
> - **同时支持两种模式**：**模式 A** 支持从 0 初始化全新 `3x-ui` + `3x-ui-portal`（推荐 Docker Compose 同网编排，兼容宿主机回退）；**模式 B** 支持零侵入挂载已有 `3x-ui`。
> - 先执行**只读环境盘点**，在确认部署模式、缺失参数以及改动现有 Nginx/Caddy 前必先向你确认。
> - 模式 B 下**绝不修改、停止或重启**已有 `3x-ui`、代理入站和 `x-ui.db`；模式 A 下自动初始化随机面板路径、强密码与非公网监听（绝不把默认 `admin/admin` 暴露到公网）。
> - 门户源站强制仅绑定 `127.0.0.1:8080`，自动生成强随机 `PORTAL_JWT_SECRET`，绝不回显明文凭据，完成 `/healthz` 验收并附**按模式区分的一键回滚命令**。

---

### 🚀 手动极简部署

> 📘 **完整生产部署指导手册**：[中文分步部署手册（`docs/deployment-guide.md`）](./docs/deployment-guide.md) — 涵盖**简单版本**（无域名裸调用直连）与**复杂版本**（Cloudflare Free `Full (Strict)` + Nginx 防扫 + UFW 锁回源 + 自托管规则集 + 直连/CF 混排 + HWID 设备限制专题 + 无损换机迁移）。

#### 方式一：Docker Compose（推荐）

```bash
git clone https://github.com/SCIYYDy/3x-ui-portal.git && cd 3x-ui-portal
cp .env.example .env
# 按需编辑 .env（建议用 `openssl rand -hex 32` 设置 PORTAL_JWT_SECRET 并填写对外域名）
docker compose up -d --build
```

#### 方式二：单二进制便携运行

前置依赖：**Go 1.26+**、**Node.js 22+**。

```bash
make all
# 生成 12.0 MB 单二进制文件 ./bin/3x-ui-portal（内置前端与纯 Go SQLite）
PORTAL_LISTEN=127.0.0.1:8080 PORTAL_DATA_DIR=./data ./bin/3x-ui-portal
```

#### 首次初始化（2 分钟开箱即用）

1. 访问 `http://127.0.0.1:8080`（或已配置 HTTPS 反代的 `https://portal.example.com`），按 `/setup` 向导创建首个管理员账号。
2. 进入 **管理后台 → 系统设置**，填写现有 `3x-ui` 地址与 API Token（或 Session 账密）并点击 **测试连接**。
3. 为不同成员创建对应套餐与邀请码，上传客户端安装包并完善教程文档，发给团队成员即可自助注册并导入订阅。

---

## 完整功能一览

以下为各模块的协议支持、订阅响应头、管控模式与技术参数明细：

| 功能模块 | 核心能力说明 |
| --- | --- |
| **双版本 3x-ui API 兼容** | 原生支持 `3x-ui v3.x`（推荐通过 `x-ui setting -getApiToken` 获取免 CSRF Bearer Token，或 Session）与 `3x-ui v2.x`（Session Cookie 过期自动重登重试），支持 `auto` 版本自动探测与自定义子路径（如 `/panel-path`）。 |
| **管理后台入站管理（`/admin/inbounds`）** | 在门户内直接完成入站列表检索、一键启停开关、新建与编辑（支持 `VLESS` / `VMess` / `Trojan` / `Shadowsocks` + `WS` / `gRPC` / `XHTTP` / `TCP` + `TLS` / `REALITY` 及高级 JSON 覆盖；新建 REALITY 入站默认 `minClientVer: "0.0.0"` 以兼容 Xray 26.7.11+ 与 Mihomo，编辑时保留已配置值）、重置流量及套餐引用保护删除；编辑入站时自动保留已有成员客户端。 |
| **按成员配置不同套餐与入口覆盖** | 支持创建多档套餐并分配给不同成员，含流量上限（GB）、增量流量计费倍率（`1.0–20.0`，最多 1 位小数，对成员与客户端无感知）、有效天数、设备上限（同步 3x-ui `limitIp`）、重置周期（`monthly` / `every_30d` / `none`）与绑定入站；支持按入站配置**对外显示别名、Public Host、Public Port、SNI、WS/XHTTP Host、WS Path、Flow 与 TLS Override**，优雅适配 Cloudflare 优选与 Nginx 443 反代。 |
| **邀请码自助注册（无需邮箱/SMTP）** | 支持自定义或批量随机生成邀请码，可限定绑定套餐、过期时间、最大使用次数并留存审计日志；SQLite 事务原子扣减防并发超发，若 `3x-ui` 开户失败则自动回滚不留脏数据。 |
| **自适应通用订阅端点（`/sub/:token`）** | 根据 `User-Agent` 自动输出 **Clash / Mihomo YAML**（`clash` / `mihomo` / `stash` / `flclash` / `verge`，含 `url-test`、国内直连分流规则与 REALITY `support-x25519mlkem768: true` 后量子密钥交换兼容）或标准 **V2Ray Base64**，支持 `?format=clash\|v2ray`；下发标准 `Subscription-Userinfo`、`X-Traffic-Used`、`X-Traffic-Total`、`X-Traffic-Reset-Date`、`X-Expire-Date`、`Profile-Title`、`Profile-Update-Interval` 响应头；浏览器本地生成二维码（不调第三方外链），支持一键重置订阅并轮换 UUID。 |
| **统一 Clash 分流规则与自托管规则集** | 在「系统设置 → **Clash 分流规则**」统一按真实匹配优先级管理：**① 前置自定义规则**（快捷插入 + 文本框批量编辑，目标列表动态跟随真实 `proxy-groups`，保存前服务端严格 Mihomo 语法校验、自动去重、冲突拦截与 Clash YAML 干跑）；**② 可扩展自托管规则集（`/clash-rules/<name>.txt`）**，默认内置 [Loyalsoldier/clash-rules](https://github.com/Loyalsoldier/clash-rules) 5 套并支持自由新增 `domain` / `ipcidr` / `classical` 规则集、自定义目标策略组、启停、调序、远程同步、本地上传覆盖与删后自动清理缓存；**③ 内置兜底规则**只读展示。 |
| **多入站流量汇总与周期重置** | 后台定时聚合每位成员在全部绑定入站的上传/下载总量；触发超流或到期后自动在 `3x-ui` 停用全部客户端；到达重置周期且未到期时自动重置流量并重新启用。 |
| **成员设备数量硬件限制（HWID）** | 在 `/sub/:token` 自动解析 `X-HWID`、`X-Device-Model`、`X-Device-OS`、`X-Ver-OS`、`X-App-Version` 与真实 IP（兼容 `CF-Connecting-IP` / `X-Forwarded-For`），彻底解决套 CDN 或办公室同出口 Wi-Fi 导致的设备误判；支持 `off` / `track` / `strict` 三种模式、成员滚动 7 天限频自助解绑（默认 2 次）、管理员强制踢出与审计日志，重置订阅时自动清空旧设备。标准版 Clash Verge Rev 默认不上报 `X-HWID`（`track` 放行但不登记，`strict` 拦截），推荐使用 [Clash Mi](https://github.com/KaringX/clashmi) 并开启订阅 `X-HWID` 开关。 |
| **单机节点实时在线探活状态灯** | 后台按 `host:port` 去重定时执行 TCP 或 TCP+TLS（带 SNI、兼容自签证书）探活，实时分级为 `online`（`<1500ms`）/ `degraded`（`>=1500ms`）/ `offline` / `unknown` 并记录近 10 次可用率；成员端仅见脱敏状态灯与延迟，管理端可查详细目标/报错并一键「立即探活」。 |
| **门户外观与标签页图标定制** | 支持自定义站点名称、公告、对外域名与浏览器标签页图标（Tab Logo / Favicon，支持 PNG / ICO / WebP / JPEG 安全校验上传，持久保存在数据目录并支持一键恢复默认）；服务端直出 `<title>` 与 `#portal-favicon` 并附带 `Cache-Control: no-store` 防刷新闪烁，未分配套餐账号在首页订阅区自动提示并置灰防误复制。 |
| **软件上传托管与教程文档中心** | 支持在后台直接上传客户端安装包（防目录穿越、单文件最高 512 MB、自动计算 SHA256），提供登录后本地直连 `/api/downloads/:id/file` 接口及外部下载源；支持管理员在后台按平台按需编写、发布与维护 Markdown 教程文档（支持在线编辑与 XSS 安全实时预览，默认不预置硬编码旧客户端教程）。 |
| **宿主机 `nftables` 端口扫描蜜罐（只读可视化）** | 配套独立宿主机交互脚本 [`scripts/honeypot-nft.sh`](./scripts/honeypot-nft.sh)（前置防自锁 SSH / 3x-ui / 监听端口安全检测、隔离表 `inet xui_honeypot`、双栈 IPv4/IPv6 动态封禁、Cloudflare 回源白名单、systemd/cron 定时导出与一键 `uninstall` 完整回滚）；门户以非 root（UID `10001`）运行，蜜罐功能无需额外权限且不对宿主机防火墙执行任何写操作，仅读取只读 JSON 快照自动展示诱饵命中分布与 Top 扫描源 IP（未启用时清晰引导宿主机脚本执行方式）。 |

---

## 方案定位对比

| 对比维度 | **3x-ui-portal** | 原生 `3x-ui` | 重型商业面板（Xboard / V2Board 等） |
| --- | :---: | :---: | :---: |
| **核心定位** | 内部团队自助门户 | 单管理员节点运维 | 商业售卖与计费运营 |
| **支付 / 金额 / 充值字段** | **彻底为零** | 无 | 重度内置商城与支付网关 |
| **部署体量与依赖** | **12.0 MB 单二进制 / 39.9 MB 镜像 / ~4.6–4.8 MiB 内存** *（实测）* | 单二进制 + Xray | PHP/Node + MySQL + Redis + 队列 + 计划任务 |
| **成员自助能力** | 邀请注册、差异化套餐、自适应订阅、硬件设备限制、软件下载与教程 | 需管理员手动分发配置 | 完整商业用户中心与工单系统 |
| **对现有 3x-ui 侵入度** | **零侵入（仅调官方 REST API）** | — | 往往需替换或深度耦合节点端 |
| **操作体验一致性** | **延续 3X-UI AntD 5 亮/暗双主题** | 原生 | 独立设计体系 |

---

## 硬核技术与架构设计

```mermaid
flowchart LR
    Member["团队成员（浏览器 / 代理客户端）"] -->|HTTPS| Proxy["Nginx / Caddy（TLS 反代）"]
    Admin["团队管理员（浏览器）"] -->|HTTPS| Proxy
    Proxy -->|"127.0.0.1:8080"| Portal["3x-ui-portal（单二进制 Go 服务）"]

    subgraph PortalCore["3x-ui-portal 运行时"]
        Portal --- WebUI["内嵌 Vue 3 SPA（AntD 5 亮/暗主题）"]
        Portal --- SQLite["纯 Go SQLite（portal.db）+ downloads/"]
        Portal --- Syncer["多入站流量汇总与重置守护"]
        Portal --- Prober["单机 TCP / TLS 实时探活器"]
    end

    Portal -->|"官方 REST API（v3 Bearer / v2 Session）"| XUI["现有 3x-ui（v3.x / v2.x）"]
    XUI --- Xray["Xray 内核（零侵入保留全部入站）"]
    Prober -.->|"去重 TCP / TLS 探活"| Xray
```

### 架构与安全设计原则

- **绝不直连 `x-ui.db`**：所有读写操作严格通过 `3x-ui` 官方 REST API 完成（`v3` 优先 Bearer Token，`v2` 自动 Session 重登重试）；卸载门户后 `3x-ui` 毫发无损。
- **严格脱敏与零凭据回传**：成员节点探活接口（`/api/member/nodes/status`）绝不暴露内网监听地址、真实源站或底层报错；后台系统设置读取接口永不向浏览器回传原始 `api_token` 或 `xui_password`。
- **零第三方外链泄露**：订阅二维码完全由浏览器本地 Canvas 渲染；本地托管安装包内置路径穿越防护与 SHA256 校验。
- **并发与限流保护**：邀请码核销与 HWID 设备绑定在 SQLite 事务内原子执行；登录与注册接口内置按 IP 限流器。

---

## 进阶配置与本地开发

### 完整环境变量参考表

下表与 [`internal/config/config.go`](./internal/config/config.go) 及 [`.env.example`](./.env.example) 源码 100% 一致：

| 变量名 | 默认值 | 说明 |
| --- | --- | --- |
| `PORTAL_LISTEN` | `:8080` | HTTP 监听地址（反代场景建议 `127.0.0.1:8080`） |
| `PORTAL_DATA_DIR` | `./data` | 持久化数据目录（Docker 挂载命名卷至 `/data`） |
| `PORTAL_DB_PATH` | `<PORTAL_DATA_DIR>/portal.db` | 自定义 SQLite 数据库路径 |
| `PORTAL_DOWNLOADS_DIR` | `<PORTAL_DATA_DIR>/downloads` | 自定义本地托管安装包存储目录 |
| `PORTAL_RULESETS_DIR` | `<PORTAL_DATA_DIR>/rulesets` | 自定义自托管 Clash 规则集缓存目录 |
| `PORTAL_PUBLIC_BASE_URL` | *（自动推导）* | 门户对外 HTTPS 域名（如 `https://portal.example.com`），用于生成订阅与邀请链接 |
| `PORTAL_JWT_SECRET` | *（首次自动生成并持久化）* | 固定 JWT 会话签名密钥（推荐 `openssl rand -hex 32`） |
| `PORTAL_SESSION_TTL_HOURS` | `6` | 登录会话有效期（小时，范围 `1`–`720`，默认 `6` 小时） |
| `PORTAL_COOKIE_SECURE` | `false` | HTTPS 部署时设为 `true` |
| `PORTAL_TRUST_PROXY` | `true` | 是否信任反代透传的 `CF-Connecting-IP` / `X-Forwarded-For` / `X-Real-IP` |
| `PORTAL_SYNC_INTERVAL` | `60` | 多入站流量汇总与超流/到期检查周期（秒，最低 `5`） |
| `PORTAL_PROBE_INTERVAL` | `120` | 单机节点实时探活周期（秒，最低 `10`，亦可在管理后台动态调整） |
| `PORTAL_TRAFFIC_SAMPLE_INTERVAL` | `300` | 网卡流量监控采样周期（秒，默认 `300`，最低 `30`，亦可在管理后台动态调整） |
| `PORTAL_ACCESS_LOG_PATH` | *（空）* | 可选：Nginx / Caddy 访问日志只读路径（留空关闭，用于反代层来源 IP 溯源） |
| `PORTAL_CONNTRACK_MODE` | `auto` | Linux 内核 `nf_conntrack` 连接销毁记账模式：`auto`（自动检测权限与内核开关并优雅降级；Docker 开启 L3 需配合 `user: "0:0"` + `cap_drop: [ALL]` + `cap_add: [NET_ADMIN, SETUID, SETGID]` 降权保留能力，见 [部署手册 4.1 节](./docs/deployment-guide.md#41-宿主机网络模式编排docker-composeprodyml)）\| `off` |
| `PORTAL_HONEYPOT_STATUS_PATH` | `<PORTAL_DATA_DIR>/honeypot-status.json` | 宿主机 `scripts/honeypot-nft.sh` 导出的蜜罐只读状态快照 JSON 路径（蜜罐无需额外权限，门户仅只读展示、不操作防火墙） |
| `PORTAL_ADMIN_USER` | *（空）* | 可选：首次启动自动初始化管理员用户名；留空则通过 `/setup` 网页向导创建 |
| `PORTAL_ADMIN_PASS` | *（空）* | 可选：首次启动自动初始化管理员密码；留空则通过 `/setup` 网页向导创建 |
| `PORTAL_XUI_BASE_URL` | *（空）* | 可选：首次启动预填 `3x-ui` 地址（支持子路径如 `/panel-path`） |
| `PORTAL_XUI_AUTH_MODE` | `session` | `bearer`（`3x-ui v3.x` API Token）或 `session`（用户名 + 密码） |
| `PORTAL_XUI_API_TOKEN` | *（空）* | `bearer` 模式使用的 `3x-ui v3.x` Bearer Token |
| `PORTAL_XUI_USERNAME` | *（空）* | `session` 模式使用的 `3x-ui` 管理员用户名 |
| `PORTAL_XUI_PASSWORD` | *（空）* | `session` 模式使用的 `3x-ui` 管理员密码 |
| `PORTAL_XUI_API_VERSION` | `auto` | `auto` \| `v3` \| `v2` |
| `PORTAL_XUI_INSECURE` | `false` | 当 `3x-ui` 面板使用自签 HTTPS 证书时设为 `true` |

<details>
<summary><b>HTTPS 反向代理配置示例（Nginx & Caddy）</b></summary>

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
<summary><b>本地开发与自动化测试</b></summary>

前置环境：**Go 1.26+**、**Node.js 22+**。

```bash
# 运行全部单元测试与 E2E 集成测试（开启竞态检测）
go test -race -count=1 ./...

# 启动 Go 后端开发服务
make dev

# 启动 Vue 3 前端热重载开发服务器（自动代理至 :8080）
cd web && npm ci && npm run dev

# 构建生产单二进制文件（./bin/3x-ui-portal）
make all
```

</details>

### 路线图（Roadmap）

- [x] **阶段 1 MVP** — 邀请码自助注册、灵活多档套餐与对外入口覆盖、自适应 Clash/V2Ray 订阅、多入站流量汇总与周期重置、客户端软件上传托管与 Markdown 教程文档
- [x] **阶段 2 单机增强** — 成员设备数量硬件限制（HWID）与自助解绑、单机节点 TCP/TLS 实时探活、`3X-UI` 风格界面与管理后台入站管理（`/admin/inbounds`）
- [ ] **阶段 3 多节点扩展** — 可选多 `3x-ui` 节点注册与跨节点订阅聚合

### 开源协议

基于 [MIT License](./LICENSE) 开源。
