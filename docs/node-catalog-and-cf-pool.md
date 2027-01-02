# 入站节点目录与共享 CF 地址池使用与迁移指南

本文档面向管理员说明 **入站节点目录**、**共享 Cloudflare 优选地址池（CF 地址池）** 以及 **旧版套餐无损升级迁移** 的使用方式、安全边界与异常恢复步骤。

> **作用范围声明**：本功能仅保存 Portal 的节点映射、连接地址与订阅展开参数，**不会自动修改 Cloudflare DNS 或 Nginx / Caddy 配置**，也不会重设现有成员的 UUID、订阅链接或已用流量。

---

## 1. 快速上手（两步完成配置）

### 第一步：在「入站管理」配置对外节点与共享 CF 地址池

进入管理后台 **入站管理（`/admin/inbounds`）**，页面包含两个标签页：

1. **入站列表**：管理 `3x-ui` 原始入站，并为每条需要向成员下发的入站点击 **「对接节点」/「节点配置」** 设置对外访问方式：
   - **直连（`direct`）**：适用于公网直连或 `VLESS + TCP + REALITY` 入站。填写服务器公网 IP 或直连域名与实际开放端口；REALITY 入站仅允许直连模式，且禁止覆盖 TLS，完整保留原生 REALITY 握手参数；即使 CF 地址池为空也能正常使用。
   - **CF 业务域名（`cf_domain`）**：适用于经前置反代 + Cloudflare 转发的 `WS / gRPC / XHTTP` 入站。新配置继承地址池中的默认 CF 业务域名，也可以为本入站填写专属域名。对外端点默认使用 443/TLS。
   - **CF 地址池（`cf_pool`）**：适用于需要按共享优选 IP / 域名列表自动展开多个入口的 `WS / gRPC / XHTTP` 入站。每个启用地址生成一条连接，业务域名按相同规则继承或覆盖。
   - **未配置（`unconfigured`）**：暂不纳入套餐节点选择器（若已被套餐引用则需先从套餐取消勾选）。

2. **CF 地址池**：统一维护共享优选连接地址列表，所有选择 `cf_pool` 模式的入站自动复用同一份地址池：
   - **手动维护**：每行填写一个地址，预览会显示新增、移除、重复和无效行，确认后才生效。系统严格校验公网 IPv4 / IPv6 / 域名，拒绝内网/回环地址、CIDR 网段或带协议头/端口的输入，单池上限 64 条。
   - **可信 HTTPS 来源**。填写纯文本 HTTPS 名单地址，每行一个 IP 或域名，点击 **「预览来源导入」** 后核对并确认。可同时开启定时拉取，默认关闭，间隔可选 1–168 小时。
   - **手动项与来源项分别记录**：页面每条地址会明确标识 **「手动」** 或 **「来源」**。手动项在来源刷新失败、来源更新或切换来源时都会保留；来源项在下次刷新成功时自动轮换，刷新失败则保留上次可用版本。
   - **防误清空与草稿保护**。有入站引用时，至少保留一个启用地址。手动草稿和来源设置各自预览，确认失效后可保留输入并重新预览。

### 第二步：在「套餐管理」勾选已配置节点

进入 **套餐管理（`/admin/plans`）**：
- 主表单直接配置套餐名称、流量额度、流量倍率（`1.0–20.0`，最多 1 位小数）、流量重置周期、有效期、设备上限与说明。
- 节点区仅需勾选已在入站管理配置就绪的节点（每条入站至多一次），提供 **纯直连 / 纯 CF / 混合** 快捷组合，并实时预览展开后的节点总数与明细（例如 2 条 CF 地址池入站 × 3 个池地址 = 6 节点，加 1 条直连 REALITY = 7 节点）。
- 同一入站展开多个 CF 地址时，在 `3x-ui` 内**只维护 1 份成员客户端并仅计费 1 次**，不会重复建客户端或重复扣流量。

---

## 2. 旧版配置无损迁移与回退说明

从早期仅使用 `inbound_bindings` 的版本直接升级时，系统保持 100% 向前兼容：

1. **自动增量升级与一次原子迁移**：
   - 启动时自动为 `plans` 表幂等补齐 `node_ids_json` 列，无需手工执行 SQL。
   - 管理员首次访问入站目录或套餐列表时，系统自动对满足无歧义条件的旧套餐执行一次性原子提取：提取共享 CF 池与各入站对外配置，经逐项订阅等价校验通过后写入 `node_ids`，并将原始旧套餐备份至 `settings` 表（`migration.node_catalog_legacy_backup_v1`）。整个过程在单个 SQLite 事务内完成，中途异常会自动完整回滚，下次进入可安全重试。
   - 直连节点（含 REALITY 与自定义端口）绝不会被误并入 CF 地址池。
2. **未迁移旧套餐无损保留**：
   - 含特例覆盖或无法无歧义归并的旧套餐会保持未迁移状态（界面显示 **「历史配置」** 标签与保留摘要），直接修改配额、倍率、重置周期或有效期保存不会丢失原有入口绑定；也阻止以空 `node_ids: []` 意外清空旧配置。
   - 管理员可在编辑弹窗中按需点击 **「改为新版节点勾选」** 完成切换，保存前支持一键 **「恢复保留历史配置」**。
3. **订阅与成员无感**：
   - 升级与迁移前后，成员的 Clash / V2Ray 订阅节点、顺序、参数、已用流量、到期日、UUID 与订阅链接完全保持不变，不触发额外 `3x-ui` 写调用。
   - 如需回退到纯旧版静态绑定模式，系统已保留原始快照与 `nodecatalog.RollbackLegacyMigration` 原子回滚能力。

---

## 3. 常见异常与恢复指引

| 现象 | 原因说明 | 处理与恢复建议 |
| --- | --- | --- |
| **CF 地址池刷新提示「来源已切换」（`409`）** | 上一次远端拉取尚未返回时，管理员在页面切换或清空了 `source_url`。 | 服务端已安全丢弃旧来源的迟到响应，未污染当前池内容；界面已自动同步为最新地址池状态，如需拉取新来源再次点击刷新即可。 |
| **CF 地址池拉取失败提示** | 远端来源返回非 200、超时、体积超过 256 KiB、返回 HTML/JSON/CIDR/内网地址或触发官方全网段拦截。 | **手动项与上次可用的远端地址均已完整保留**，不影响成员当前订阅；核对来源 URL 与内容格式后重试即可（手动刷新内置 30 秒冷却，触发限流返回 `429`）。 |
| **提示「套餐节点映射待恢复」（`projection_pending`）** | 保存节点配置或更新地址池时，`3x-ui` 暂不可达、预拉取快照缺少新建入站，或 SQLite 写入受阻导致部分套餐的静态快照未同步写回。 | **成员订阅、首页节点数与探活均按最新目录实时解析，不受影响**；待 `3x-ui` 恢复后，后台维护任务会自动重试收敛，也可点击提示条中的 **「刷新状态」** 核对。 |
| **节点在套餐中显示「不可选」** | 对应 `3x-ui` 入站被禁用、已删除、未配置对外方式，或引用了空的 CF 地址池。 | 根据节点下方提示前往 **入站管理** 启用入站、补齐对外配置或添加 CF 地址池地址后刷新节点列表。 |

---

## 4. 管理员接口参考

所有接口均需管理员会话，未登录返回 `401`，非管理员返回 `403`：

- `GET /api/admin/node-catalog`：返回所有 `3x-ui` 入站的节点目录状态（`nodes[]`）与共享 CF 地址池状态（`pool`，含 `addresses`、`manual_addresses`、`source_addresses`、`ref_count`、`plan_ref_count` 及故障时出现的 `projection_pending` / `projection_error`）。
- `PUT /api/admin/node-catalog/{id}`：配置单个入站的对外访问方式（`direct` / `cf_domain` / `cf_pool` / `unconfigured`）及可选协议覆盖参数；取消配置仍被套餐引用的入站返回 `409`。
- `PUT /api/admin/cf-pool`：保存共享 CF 地址池地址与可选 HTTPS 来源配置；入站仍在引用时清空地址池返回 `409`。
- `POST /api/admin/cf-pool/refresh`：手动从已保存的可信 HTTPS 来源拉取地址（强制 HTTPS、最多 3 跳安全重定向、禁内网与 Cloudflare 官方全网段、10 秒超时、256 KiB 上限、30 秒冷却）；拉取期间切源返回 `409` 并附带最新 `pool`。


## 5. 地址池预览与确认 API

`GET /api/admin/cf-pool` 返回 `{"pool":{...}}`。其中 `addresses` 是当前按顺序分发的地址。每条 `entries` 记录包含 `address`、`manual`、`source`、`enabled`、`deleted`。手动和来源标志可以同时为真。停用、删除标志独立于当前来源名单保存在 SQLite 中，同一地址离开名单后再次出现仍受标志约束。恢复已删除地址会将它启用并纳入手动项。

`POST /api/admin/cf-pool/preview` 接受当前 `revision` 和一个动作。下表的字段与 `action`、`revision` 同级。

| action | 字段 | 效果 |
| --- | --- | --- |
| add | `addresses_text` | 单行或多行，规范化后去重。任一行无效则整批拒绝。 |
| toggle | `address`, `enabled` | 持久启用或停用指定地址。 |
| delete / restore | `address` | 记录删除标志或手动恢复。 |
| default_domain | `default_cf_domain` | 设置有效公网域名。两种 CF 模式的继承节点会采用新域名。 |
| source | `source_url`, `auto_refresh`, `interval_hours` | 修改指定来源设置，保留上次有效列表。 |
| refresh | 可选的同组来源设置 | 从候选 HTTPS 来源读取一次。设置与名单可在一次确认中同时生效。 |

例如，停用池里一个地址时，请求体可以是 `{"revision":4,"action":"toggle","address":"one.example.org","enabled":false}`。响应包含 `preview_id`、候选 `pool`、`diff`、`affected_inbounds`、`affected_plans` 及 `plans`。每个受影响套餐记录 `plan_id`、`name`、`before_nodes`、`after_nodes`。节点数量相同但参数变化的套餐也列入影响范围。地址差异使用 `added`、`removed`、`duplicates` 数组，行错误使用 `invalid[{line,reason}]`。HTTPS 异常或内容为空返回 502；手动输入无效返回 400。

`POST /api/admin/cf-pool/apply` 提交 `{"preview_id":"预览返回的值"}`。预览有效期为 5 分钟。确认时重新核对池修订号、入站展开参数、目录与套餐快照，并在一个 SQLite 事务中更新池和受影响套餐的绑定。重放、过期、服务重启、并发变更以及试图移除引用中的最后一个地址均返回 409。前端重新获取池状态并发起预览即可。旧版 PUT 和 /refresh 继续支持原有调用方式。

订阅响应使用 `Cache-Control: no-store`。池编辑后，成员下一次请求会重新展开绑定。管理员及成员的探测列表按当前绑定显示，探测结果按连接目标和 TLS SNI 缓存。新的目标在取得采样前显示未知。后台自动刷新默认关闭，开启后仅轮换来源名单；失败时保留前一份有效数据。成员客户端和计费始终按唯一入站 ID 计算。

## 6. 域名继承、分发能力与历史套餐

- 两种 CF 模式提交 `inherit_cf_domain:true` 和空 `host` 以使用全局域名，提交 `inherit_cf_domain:false` 和有效域名以覆盖。再次提交 true 即可恢复继承。节点响应的 `host` 是本入站的保存值，`effective_cf_domain` 是当前实际选用的业务域名。直连使用自己的 host/port。旧版节点有显式 host 且缺少标志时沿用原参数；把已有专属域名改回继承，须显式提交 true。
- 节点目录的 `distribution` 为 `cf`、`direct` 或 `unsupported`，具体限制由 `distribution_reason` 给出。生成器支持 VLESS（encryption=none）、VMess、Trojan 和能按成员下发凭据的经典 AEAD 原生 Shadowsocks。SS2022 面板可自动重置成员密钥，当前目录不将该系列标记就绪。WS、gRPC、XHTTP 可以作为普通 CF 代理候选，原始 TCP 和原生 Shadowsocks 仅可直连。当前门户能完整导出的 REALITY 组合为 VLESS 的 RAW、XHTTP、gRPC。REALITY 需公钥、合法 SNI 和 shortIds。Trojan 对外端点需 TLS；明文源站可通过 TLS 前置代理。VMess XHTTP 限默认模式。每种客户端按生效参数分别过滤。独立 gRPC authority 可保留在 Xray URI 中，Mihomo 无法表达时会排除该条。带自定义 WS 请求头、gRPC multiMode、RAW header、XHTTP 扩展下载配置或 finalmask 的组合可能无法分发。上游仍可创建并管理这些入站。[Xray 传输配置](https://xtls.github.io/en/config/transport.html) · [Xray REALITY 传输校验](https://github.com/XTLS/Xray-core/blob/main/infra/conf/transport_internet.go) · [Xray XHTTP](https://github.com/XTLS/Xray-core/discussions/4113)
- 对外 HTTPS 端口支持 443、2053、2083、2087、2096、8443。明文 HTTP 端口支持 80、8080、8880、2052、2082、2086、2095。gRPC 对外端点必须为 443/TLS 并支持 HTTP/2，显式 ALPN 列表须包含 h2。内层 3x-ui 入站可以位于对外反代之后。管理员负责配置真实 DNS、证书、反代和 Cloudflare 区域功能。 [Cloudflare 端口](https://developers.cloudflare.com/fundamentals/reference/network-ports/) · [gRPC 要求](https://developers.cloudflare.com/network/grpc-connections/) · [WebSocket 支持](https://developers.cloudflare.com/network/websockets/)
- 地址池编辑只更新有 `node_ids` 的套餐。对历史静态绑定显式切换节点时，`POST /api/admin/plans/{id}/preview` 返回 `before_nodes`、`after_nodes`、完整的 `before_bindings` 和 `after_bindings`，并继续返回 `affected_users` 和新增、移除的入站 ID。绑定本身没有存储历史协议，当前协议可按 inbound_id 查询。确认转换时，PUT 请求需原样带回本次响应的顶层 `conversion_preview_id`。标识五分钟内可用一次；缺失、重复、过期，以及原套餐、所选节点、池有效内容或受影响成员变化时，接口返回 409「转换预览已失效，请重新预览」。重新预览并由管理员再次确认。普通编辑和新建套餐不需要该标识。校验通过的 PUT 会先将该版本完整原套餐写入 settings 的 `migration.plan_conversion.<套餐 ID>.<更新时间纳秒>`，然后沿用既有套餐同步、部分失败检查点及重试流程。
- 转换确认发出后，若遇到上游错误、取消或超时，原预览标识已不能再次使用。服务端对已取用标识的失败返回 `requires_conversion_preview: true`，同步摘要保留完成人数。排除故障后点击 **重新预览转换**，核对影响，再点 **确认转换并同步**。相同目标从已保存的检查点续办剩余成员；数据库或检查点异常须先核对并恢复。普通编辑继续按 `sync.retryable` 指示重试。

## 核对发布入口与订阅目标

保存前对照源站监听和实际下发的公共端点。源站仅监听回环时，公开入口必须有到该地址和端口的代理或转发。两侧的路径或 gRPC 服务名不同时，前置需能完成对应的重写。管理员可在节点配置、新建套餐与历史套餐转换预览中查看这些前置条件。TCP 连接或 TLS 握手成功只表明入口可达。确认业务可用需要通过客户端选中该节点并取得预期正文。

成员的默认订阅地址按客户端自动选择格式。手动链接提供通用 Base64 URI（`format=v2ray`）、Xray URI（`format=xray`）、Mihomo YAML（`format=clash`）及 Mihomo Base64 URI（`format=mihomo-uri`）。Mihomo 请求通用 Base64 链接时也按 Mihomo 能力筛选。未知客户端收到通用链接时，其实际兼容性仍需验证。全部活跃候选均不适用时返回 HTTP 422 和原因。部分适用时只下发适用节点，策略组引用随之更新。没有活跃候选时 URI 为空，YAML 保留 DIRECT。
