# 入站对外节点目录、共享 CF 地址池与套餐兼容设计（V1）

本文档说明 3x-ui-portal 后端新增的可复用对外节点配置（Node Catalog）、单一共享 Cloudflare 优选地址池（CF Pool）以及套餐 `node_ids` 权威展开与旧版配置无损兼容机制。

---

## 1. 数据模型与兼容存储

为保证向后兼容与零风险回退，新增配置全部采用增量兼容方式落盘：

- **`plans.node_ids_json`**（`internal/store/store.go`、`internal/store/plans.go`）：
  - 启动时通过幂等 `ensureColumn` 为已有 `plans` 表新增 `node_ids_json TEXT NOT NULL DEFAULT '[]'`。
  - 新版套餐同时保存 `node_ids_json`（引用关系）与权威展开后的 `inbound_bindings_json`（标准 `[]PlanInboundBinding`），因此旧版二进制或回退路径仍可直接读取完整入口绑定。
  - 未迁移旧套餐的 `node_ids_json` 保持 `[]`，继续以原始 `inbound_bindings_json` 工作。
- **`settings` 表扩展键**（`internal/store/node_catalog.go`）：
  - `node_catalog_v1`：按 `inbound_id` 索引的可复用节点配置（含单调 `version`、`mode`、`name`、`host`、`port`、`overrides` 及无损迁移保留的 `address_remarks`）。
  - `cf_pool_v1`：单一共享 CF 地址池（含单调 `version`、`source_version`、`manual_addresses`、`remote_addresses`、`source_url`、`auto_refresh`、`interval_hours`、`last_success_at`、`last_error`）。
  - `plan_projection_state_v1`：记录已投影到 `plans.inbound_bindings_json` 的最新 `applied_catalog_version` / `applied_pool_version` 与可恢复的 `last_error`。
  - `migration.node_catalog_bootstrapped_v1`：标记一次性无损提取已完成（或管理员已显式写入配置），防止覆盖后续人工调整。
  - `migration.node_catalog_legacy_backup_v1`：迁移前首次写入的原始套餐快照，提供无损回退依据。

---

## 2. 管理员接口约定（仅管理员权限）

所有接口均沿用仓库原有 JSON 响应封装（成功直接返回对象，错误返回 `{"error": "..."}`；未登录 `401`，非管理员 `403`）。已有 `/api/admin/xui/inbounds*` 接口完全保持原样。

### 2.1 `GET /api/admin/node-catalog`

返回 3x-ui 入站与节点目录状态及共享 CF 地址池状态：

```json
{
  "nodes": [
    {
      "inbound_id": 1,
      "name": "gRPC-CF",
      "mode": "cf_pool",
      "host": "grpc.example.com",
      "port": 443,
      "enabled": true,
      "ready": true,
      "reason": "",
      "node_count": 3,
      "bindings": [
        {
          "inbound_id": 1,
          "remark": "gRPC-CF-01",
          "public_host": "198.51.100.1",
          "public_port": 443,
          "sni": "grpc.example.com",
          "ws_host": "",
          "ws_path": "",
          "flow": "",
          "tls_override": "tls",
          "grpc_user_agent": "",
          "grpc_service_name": "grpc-svc"
        }
      ],
      "protocol": "vless",
      "network": "grpc",
      "security": "none",
      "ref_count": 2
    }
  ],
  "pool": {
    "addresses": ["198.51.100.1", "198.51.100.2", "198.51.100.3"],
    "source_url": "",
    "auto_refresh": false,
    "interval_hours": 6,
    "last_success_at": "2026-12-31T09:00:00Z",
    "last_error": "",
    "ref_count": 2,
    "manual_addresses": ["198.51.100.1", "198.51.100.2", "198.51.100.3"],
    "source_addresses": [],
    "plan_ref_count": 2
  }
}
```

- `nodes[].protocol / network / security / overrides / ref_count` 与 `pool.manual_addresses / source_addresses / plan_ref_count` 为非破坏性只读补充字段，方便前端回显与诊断；若最近一次套餐物化投影写失败，还会附带非破坏性只读字段 `pool.projection_pending` 与 `pool.projection_error`（健康时省略）。
- 对已禁用、3x-ui 中已删除、未配置、CF 池为空、或入站能力不匹配的节点，明确返回 `ready: false`、`node_count: 0`、`bindings: []` 与可操作中文 `reason`。

### 2.2 `PUT /api/admin/node-catalog/{id}`

提交 `{name, mode, host, port, overrides?}` 配置单个入站的对外访问方式：

- `mode = "direct"`：直连模式。`host` 为公网 IP 或域名（拒绝空地址与内网/回环/监听地址）；`port = 0` 自动继承入站实际端口（如 `8443`）；REALITY 入站强制仅允许 `direct`，严禁设置 `tls_override` 覆盖，并校验 `overrides.sni` 位于 `serverNames` 内；`flow` 仅允许 `vless + tcp`。纯直连在 CF 池完全为空时仍可正常使用。
- `mode = "cf_domain"`：普通 CF 域名模式。仅允许 `ws / grpc / xhttp`（非 REALITY、非 Shadowsocks）；`host` 必须为有效业务域名；默认端口 `443`、默认 `tls_override = "tls"`，SNI 默认为业务域名。
- `mode = "cf_pool"`：共享 CF 地址池模式。与 `cf_domain` 相同业务域名握手，仅将连接地址 `public_host` 展开替换为池中各优选地址。
- `mode = "unconfigured"`：取消配置（若仍被套餐 `node_ids` 引用则返回 `409 Conflict`）。
- XHTTP 覆盖同时兼容 `ws_host/ws_path` 与 `xhttp_host/xhttp_path` 字段名；gRPC 入站自动继承并校验非空 `serviceName`。

### 2.3 `PUT /api/admin/cf-pool`

提交 `{addresses, source_url, auto_refresh, interval_hours}`（可选补充支持 `manual_addresses` / `addresses_text`）：

- 定时拉取默认关闭（`auto_refresh: false`），默认间隔 `6` 小时（允许 `1..168` 小时）。
- 严格校验每条地址为公网 IPv4/IPv6 或公网域名，自动去重，上限 `64` 条；明确拒绝 CIDR 网段、内网/回环/监听地址、带端口或协议头项。
- `source_url` 仅允许无凭据的 HTTPS 地址，复用仓库 SSRF 安全校验并拦截 Cloudflare 官方全网段地址（如 `/ips-v4`、`/ips-v6`、`api.cloudflare.com/client/v4/ips`）。
- 当 `ref_count > 0`（池正被 `cf_pool` 节点引用）时，禁止清空地址池（返回 `409 Conflict`）。

### 2.4 `POST /api/admin/cf-pool/refresh`

手动从 `source_url` 拉取优选地址：

- 复用 `internal/rulesets.NewSafeHTTPClient` 安全出站传输（禁代理绕过、DNS 逐 IP 阻断内网/保留段），并收紧为：仅 HTTPS、最多 3 次重定向且每跳复验安全与非官方全网段、单次超时 10 秒、响应体上限 256 KiB、按 `(source_url, source_version)` 隔离的单飞并发保护、默认 30 秒冷却频控（`429`）。
- 仅解析地址本身，忽略远端备注和附加列；HTML/JSON/二进制/CIDR/空结果/超限结果均判定不合规，返回非 200 错误，**保留全部手动项与上次可用远端版本**，错误信息不回显敏感查询参数或原始正文。
- 远端网络请求全程不持有数据库事务或管理器写锁，不阻塞管理员保存配置；响应返回后在短事务内重新读取最新池并仅合并刷新字段（`remote_addresses` / `last_success_at` / `last_error`），保证并发保存的手动项、自动刷新开关和间隔不倒退。
- 刷新期间若管理员切换或清空 `source_url`，`UpdateCFPool` 立即递增 `source_version` 并清空旧来源的 `last_success_at`、`last_error`、冷却与错误退避；新来源拉取不会复用到旧请求，旧来源的迟到响应或错误均被忽略（若迟到成功返回 `409 Conflict`）且不污染新来源。

---

## 3. 套餐兼容、一致性与集成点（对接同步后端 B 与前端 C）

- `POST /api/admin/plans` / `PUT /api/admin/plans/{id}` 通过 `(s *Server) buildPlanFromRequest(ctx, req, existing)` 统一解析：
  - 提交非空 `node_ids` 时，服务端权威校验并展开为标准 `inbound_bindings`，同时记录 `node_ids` 引用。
  - 省略 `node_ids` 或同时携带旧版 `inbound_bindings`（含前端回传 `node_ids: []` 与原 `inbound_bindings`）时，保持旧版编辑保存完全兼容。
  - 对未迁移旧套餐，若提交空 `node_ids: []` 且省略 `inbound_bindings`，服务端返回 `400` 阻止无提示丢失旧配置。
  - 另存为新套餐走 `POST /api/admin/plans` 并使用新名称（重名返回 `409`），不影响原套餐。
- **同步后端 B 集成说明**：`POST /api/admin/plans/{id}/preview` 与 `PUT /api/admin/plans/{id}` 均复用 `s.buildPlanFromRequest(r.Context(), req, &existing)`，即可无缝在已权威展开的 `plan.InboundBindings` 上执行差异与同步逻辑，无需关心 `node_ids` 或 CF 池细节。`buildPlanFromRequest` 与 `ResolvePlanBindingsForInbounds` 严格只读，绝不触发旧配置迁移或数据库写副作用。
- **物化绑定投影一致性**：
  - `RefreshReferencingPlans` 先在无锁状态下获取 3x-ui 入站，再在单次原子事务内读取最新节点目录、CF 池、投影状态与套餐列表，仅对绑定确实变化的引用套餐执行带版本条件（`WHERE id=? AND node_ids_json=? AND inbound_bindings_json=? AND updated_at=?`）的 `inbound_bindings_json` 更新，**绝不改写 `node_ids_json`**，不反复改动无关或未变化套餐，并发增删节点或迁离目录的套餐不会倒退。
  - 投影写失败会原子回滚并显式记录在 `plan_projection_state_v1`（对外暴露 `projection_pending` / `projection_error`），可通过再次调用 `RefreshReferencingPlans` 或后台定时 tick 自动恢复。
- **并发节点目录编辑**：`UpsertNode` 与删除 3x-ui 入站清理目录项均走原子事务 `MutateNodeCatalog` / `DeleteNodeCatalogEntry`，并发编辑多个入站不会互相覆盖。
- **动态生效与一致性**：节点目录或 CF 池更新后，自动刷新引用套餐的物化绑定并在订阅（`/sub/{token}`）、成员首页（`/api/member/dashboard`）与节点探测（`internal/probe`）统一通过 `nodecatalog.ResolvePlanBindingsForInbounds` 解析，保证数量、探测与实际下发完全一致，且不重设成员 UUID / 订阅 Token，不破坏每入站 1 份客户端与 1× 计费。

---

## 4. 旧配置原子无损迁移与首载并发保护

首次加载 `GET /api/admin/node-catalog` 或 `GET /api/admin/plans` 且尚未完成迁移、存在旧版套餐时，通过 `EnsureBootstrappedWithLoader` 单飞协调触发一次性原子 `BootstrapFromLegacy`：

1. 仅从**无歧义、同配置、同顺序**的 CF 多入口提取默认共享池，严禁将直连或 REALITY 地址纳入 CF 池。
2. 保留原有节点名（通过 `address_remarks`）、端口（如直连 `8443`）、覆盖参数及顺序。
3. 每个待迁移套餐必须通过 `xui.ParseInboundNode` 逐项**100% 等价回环校验**后才会写入 `node_ids`，否则整套保持未迁移旧态不强制合并。
4. 备份快照（`migration.node_catalog_legacy_backup_v1`）、共享池、节点目录、各已迁移套餐、投影版本状态与完成标记（`migration.node_catalog_bootstrapped_v1`）全部在**单次原子 SQLite 事务**内提交；中途任何失败都会完整回滚，下次重试可可靠完成，不会因残留目录或池而跳过。
5. 前端首载并行请求 `GET /api/admin/plans` 与 `GET /api/admin/node-catalog` 时共享单飞引导，双方均在原子迁移提交后读取套餐，避免 `GET /plans` 取到旧 `node_ids: []` 后 UI 保存将其写回旧版。支持 `nodecatalog.RollbackLegacyMigration` 原子无损回退。
