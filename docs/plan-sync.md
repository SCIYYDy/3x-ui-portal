# 套餐编辑全员同步、编辑预览与另存新套餐说明（方案 B）

本文档说明 `3x-ui-portal` 在套餐管理中的**修改原套餐全员同步**、**编辑影响预览**及**另存为新套餐**语义、接口约定、失败恢复与跨系统一致性边界，以及与入站节点后端（A）和前端界面（C）的集成契约。

---

## 1. 修改前后的语义对照

| 场景 | 改造前（`83da61a`） | 改造后（本实现） |
| --- | --- | --- |
| **保存原套餐** (`PUT /api/admin/plans/{id}`) | 仅更新 SQLite `plans` 表，不结算未同步流量、不更新存量成员配额/设备/重置周期、不同步 3x-ui 客户端；新增入站对存量成员缺客户端，移除入站或改倍率可能丢流量/重计。 | 在 `syncer.Lock()` 串行保护下，对**全部已绑定成员**执行旧规则结算、配额/设备/重置周期/状态更新与 3x-ui 客户端同步；未绑定成员与其他套餐严格隔离；逐人原子提交成员变更与同步检查点，全部成功后单事务发布 `plans` 表并清除检查点；任何成员或检查点错误均返回非 2xx。 |
| **编辑预览** (`POST /api/admin/plans/{id}/preview`) | 无此接口。 | 新增严格只读预览接口，复用同一套餐解析路径，返回真实影响人数、超限人数、增删入站 ID 与风险警告，零数据库/3x-ui 写副作用。 |
| **另存为新套餐** (`POST /api/admin/plans`) | 创建新套餐记录。 | 保持独立 `POST` 语义与名称唯一约束（重名返回 `409`），即使请求体误带 `id` 也不会覆盖原套餐或触发任何存量成员同步与 3x-ui 调用。 |
| **单独编辑/换套餐** (`PUT /api/admin/users/{id}`) | 结算旧套餐未同步流量、同步 3x-ui 并更新基线、按需应用新套餐默认值与有效期。 | 原语义完整保留无回退；通过 `user_quota_overrides` 准确区分“继承套餐上限”与“成员自定义上限”（只改状态/续期等无关项并携带未改默认值时不再误标自定义）；部分失败期间同套餐编辑保持有效套餐不误回退；换套餐/移出/删除时原子清理 `plan_sync_state` 与残留入站，防止移出再移回继承过期进度。 |

---

## 2. 核心同步与边界规则

1. **隔离范围**：仅影响 `users.plan_id == id` 的已绑定成员；`plan_id IS NULL` 或绑定其他套餐的成员不受任何影响。
2. **继承 vs 成员自定义上限**：
   - `traffic_limit_bytes` 与 `device_limit` 通过 `user_quota_overrides` 表与旧套餐基准值双重判定：
     - 通过 `PUT /api/admin/users/{id}` 将限额修改为**不同于当前绑定套餐默认值**（含将有限套餐成员设为 `0` 不限）时自动标为自定义；即使后续套餐限额改过该值再改走也持续保留自定义值；
     - 历史存量库中数值已偏离旧套餐默认值的成员自动识别并补记为自定义；
     - **只修改状态、续期或清到期等无关项，即使请求体同时携带了与套餐默认值一致的未改 `traffic_limit_gb` / `device_limit`，也不会将原本继承套餐的成员误标为自定义**；
     - 如需显式将与套餐同值的配额固定为自定义，或在不换套餐时将自定义成员恢复跟随套餐，可传可选布尔字段 `custom_traffic_limit` / `custom_device_limit`，或传 `apply_plan_defaults: true`；
     - 成员单独换套餐（未修改为偏离新套餐默认值的自定义数时）自动恢复跟随新套餐。
3. **保留字段**：
   - `valid_days`（有效天数）**仅用于后续新分配/换套餐**，不修改现有成员的 `expires_at`；
   - 现有成员的已用流量、已绑 HWID 设备记录（`user_devices`）、`sub_token`、`client_uuid`、`xui_email` 均完整保留；
   - 下调 `device_limit` 后同步更新 3x-ui `limitIp`，保留已有 HWID 绑定，已有设备可继续拉取订阅，超限后禁止绑定新设备。
4. **重置周期（`reset_cycle` -> `next_reset_at`）**：
   - 未变更 `reset_cycle` 时保持成员原有 `next_reset_at` 不动；
   - 变更周期时按当前时刻 `now` 以新周期计算后续重置时间（`monthly` 为下月 1 日 `00:00 UTC`，`every_30d` 为 `now + 30d`，`none` 为 `nil`），**不会因编辑立即清零已用流量，也不会延长到期时间**。
5. **倍率与入站变更的流量结算与基线**：
   - 修改 `traffic_rate`、增删唯一 `inbound_id` 或变更成员生效流量上限前，先按**旧套餐倍率**结算 3x-ui 中未同步的增量流量；
   - 3x-ui 客户端按唯一 `inbound_id` 去重（同入站多 CF 入口只同步/计费一次）；
   - **纯修改对外入口参数**（如 `public_host`、端口、别名、SNI、WS/gRPC 覆盖或同入站增删重复入口行）且未改变唯一 `inbound_id` 集合与有效 `Flow` 时，**零 3x-ui 写操作**，绝不重建客户端或重置流量；
   - 单成员增删多入站按「写前意图登记 -> 先增新入站（失败即用脱离请求取消的短超时回滚已新建入站） -> 再更新保留入站 -> 落库结算后逐个删旧入站并原子扣减基线与更新中间有效套餐 -> 删除残留入站（不扣旧基线） -> 重读刷新新基线（保留入站取 `min(pre, fresh)` 防并发活流漏计，新增入站取 `fresh` 吸收残留计数防跳变）」执行，确保无论重试还是退回原套餐均无残留新入站或错扣流量。
6. **状态安全**：
   - 下调流量上限或结算未同步流量导致 `traffic_used_bytes >= traffic_limit_bytes` 时，立即置为 `traffic_exceeded` 并在 3x-ui 禁用全部入站（含本次新增入站）；
   - 放宽上限（含改为 `0` 不限）时，仅将未到期且未手动停用的 `traffic_exceeded` 成员恢复为 `active` 并重新启用；
   - **`disabled`（手动停用）与 `expired`（已到期）成员绝不会被套餐编辑意外恢复**，新建入站客户端亦以 `enable: false` 下发。

---

## 3. 接口约定与样例

### 3.1 编辑影响预览：`POST /api/admin/plans/{id}/preview`

- **权限**：仅管理员（未登录 `401`，普通成员 `403`）。
- **请求体**：与 `PUT /api/admin/plans/{id}` 完全相同（兼容旧 `inbound_bindings` 与集成后的 `node_ids`）。
- **响应（`200 OK`）**：数组字段永不为 `null`。
- **错误响应**：参数错误 `400`、不存在 `404`、重名 `409`、读取 `plan_sync_state` 失败 `500`。若预览时 3x-ui 暂时不可达，仍返回 `200`（按数据库已同步流量估算）并在 `warnings` 中明确提示连接失败风险。

### 3.2 保存原套餐并同步：`PUT /api/admin/plans/{id}`

- **成功响应（`200 OK`）**：保留原有顶层 `plan` 字段，附加 `sync` 摘要：

```json
{
  "plan": {
    "id": 1,
    "name": "研发团队标准版",
    "traffic_limit_gb": 50,
    "traffic_rate": 2.0,
    "valid_days": 30,
    "device_limit": 2,
    "reset_cycle": "every_30d",
    "inbound_bindings": []
  },
  "sync": {
    "status": "succeeded",
    "affected_users": 3,
    "synced_users": 3,
    "failed_users": 0,
    "pending_users": 0,
    "over_quota_users": 1,
    "added_inbound_ids": [3],
    "removed_inbound_ids": [2]
  }
}
```

- **部分失败 / 中途取消响应**：
  - 3x-ui 上游失败且本地检查点可靠落盘：`502 Bad Gateway`，`sync.retryable: true`；
  - 请求中途取消或超时且已完成成员与检查点已可靠落盘：`504 Gateway Timeout`，`sync.retryable: true`；
  - 本地数据库或检查点写入/发布/清理失败：`500 Internal Server Error`，**`sync.retryable: false`** 且附带 `sync.checkpoint_error`，**绝不误报 `200 OK`，也绝不无条件承诺直接重试安全**。

```json
{
  "error": "同步绑定成员失败且本地数据库或检查点写入异常（已同步 1/2，失败 1，未处理 0）：...。无法保证直接重试安全，请先排查数据库错误并核对 3x-ui 与成员状态后再决定是否重试。",
  "sync": {
    "status": "partial_failure",
    "retryable": false,
    "checkpoint_error": "delete plan sync checkpoint: ...",
    "affected_users": 2,
    "synced_users": 1,
    "failed_users": 1,
    "pending_users": 0,
    "over_quota_users": 0,
    "added_inbound_ids": [3],
    "removed_inbound_ids": [2]
  }
}
```

### 3.3 另存为新套餐：`POST /api/admin/plans`

- 使用新名称调用 `POST /api/admin/plans`；重名返回 `409 Conflict`；创建成功后返回 `201 Created`（`{"plan": ...}`），**不触碰原套餐、原绑定成员及 3x-ui**。

---

## 4. 持久化、失败恢复与跨系统非原子边界

### 4.1 持久化与原子提交机制

- **并发串行**：`PUT /api/admin/plans/{id}`、`SyncOnce`、`PUT /api/admin/users/{id}`、`reset-traffic`、`reset-sub`、`DELETE /api/admin/users/{id}` 及成员注册 `POST /api/auth/register` 均通过 `s.syncer.Lock()` 串行保护。
- **脱离取消上下文的本地落盘（`durableDBContext`）**：
  - 发起下一名成员或下一步 3x-ui RPC 前均检查请求 `ctx.Err()`，客户端断开/取消时立即停止继续修改后续成员；
  - 所有用于记录**已执行 3x-ui 变更**的本地 SQLite 落盘（单人完成事务、删旧入站结算检查点、残留入站清理检查点、最终发布事务）均使用 `context.WithoutCancel(ctx)` 配合 15s 超时，绝不因请求 `ctx` 已取消而丢失检查点或成员基线。
- **逐人原子提交与单事务最终发布**：
  - 每完成一名成员即通过 `CommitPlanSyncUserCompletion` 在**同一 SQLite 事务**内提交 `users` 变更、检测到的历史自定义配额以及最新 `plan_sync_state`，进程重启或服务中断后重开数据库即可立即读取准确进度；
  - 全部成员完成后通过 `CommitPlanSyncFinal` 在**同一 SQLite 事务**内 `UPDATE plans` 并 `DELETE FROM plan_sync_state`，杜绝“套餐已发布但检查点未清理”或“假装 200 成功”；
  - 检查点读取失败（如记录损坏或 I/O 异常）在 `SyncOnce`、`/sub/{token}`、`/api/member/dashboard`、单用户编辑/重置/删除、套餐预览与编辑中全部显式报错（`500` / 返回 error），绝不静默回退到旧套餐。
- **单成员换套餐/删除同步清理**：
  - `PUT /api/admin/users/{id}` 换套餐或 `DELETE /api/admin/users/{id}` 在同一事务内清理该用户在原套餐与目标套餐 `plan_sync_state` 中的全部进度/残留记录（若清理后检查点为空则自动删除），确保部分失败期间移出再移回不会继承过期进度；同时在 3x-ui 一并清理该用户可能残留的新增入站（且不计入旧套餐计费）。

### 4.2 跨系统非原子操作的真实恢复边界

Portal 本地 SQLite 与上游 3x-ui HTTP API 之间**不存在跨系统分布式事务（2PC）**，本实现通过“写前意图 + 逐人原子检查点 + 幂等重试/回滚”最大化缩小不一致窗口，但仍存在以下客观边界：

1. **单次 3x-ui RPC 在途断联/进程强杀（`kill -9`）窗口**：
   - **`AddClient` / `UpdateClient` 在途不确定**：由于写前已将待新增入站登记进 `plan_sync_state.user_residual_inbounds_json` 且保留入站变更前已标记 `dirty_user_ids_json`，即便 3x-ui 已执行成功而响应丢失或进程崩溃，重试目标套餐会按客户端存在性幂等走 `UpdateClient`（不重复创建），退回原套餐则会检测并删除真实存在于 3x-ui 中的残留新入站并恢复保留入站参数。
   - **`DeleteClient` 在途不确定**：每次调用 `DeleteClient` 删除旧入站前已将该入站及其快照原始计数写入 `plan_sync_state.user_pending_deletes_json`；即便 3x-ui 已删除旧入站后响应丢失、请求取消或进程崩溃，下次 `SyncOnce`、重试 `PUT`、退回原套餐或单成员换套餐会通过 `ReconcilePendingDeleteForUser` 核对 3x-ui 实际存在性并精准扣减旧入站基线，消除剩余入站的重计风险。**唯一不可消除的跨系统边界**在于：从本轮拉取 3x-ui 快照到 3x-ui 执行 `DeleteClient` 之间的毫秒级窗口内，**已删除旧入站自身新产生的瞬时活流**因 3x-ui 删除接口不返回最终计数而无法补算（保留入站上的瞬时活流则通过 `min(pre, fresh)` 完整保留）。
2. **本地 SQLite 持久化故障窗口**：
   - 若某成员的 3x-ui 变更已全部执行完成，但随后本地 SQLite 磁盘满/只读/触发器报错导致 `CommitPlanSyncUserCompletion` 回滚，此时 3x-ui 与本地数据库产生真实偏离；系统会返回 `500` 且将 `sync.retryable` 置为 `false` 并暴露 `checkpoint_error`，提示管理员先修复数据库并核对状态，而不伪造成功或承诺无条件安全重试。
3. **新增入站失败后的即时回滚清理失败**：
   - 若成员在添加第 2 个新入站时失败且立即回滚删除第 1 个新入站时 3x-ui 亦不可达，第 1 个新入站会短暂留在 3x-ui 中直至后续重试或回滚原套餐执行清理；在此窗口内该入站不会出现在 `/sub/{token}` 订阅中，也不会被 `SyncOnce` 计费。

---

## 5. 与 A / C 集成注意事项

- **与入站后端 A 的集成点**：
  - `internal/server/plan_sync.go` 保留单一入口 `(s *Server) resolvePlanFromRequest(ctx, req, existing)`，默认直接调用 `handlers_admin.go` 中的 `buildPlanFromRequest(req, existing)`；
  - 集成 A 时，若 A 将 `buildPlanFromRequest` 扩展为解析 `node_ids` 并展开标准 `InboundBindings`（或改为带 `ctx` 的 `*Server` 方法），**仅需同步调整 `resolvePlanFromRequest` 这一处调用**，`PUT /api/admin/plans/{id}` 与 `POST /api/admin/plans/{id}/preview` 即自动支持 `node_ids`；
  - `store.PlanSyncState` 通过 JSON 序列化完整 `model.Plan`，A 在 `model.Plan` 新增的 `NodeIDs` 字段会自动保留；B 新增表与新增列均在 `internal/store/plan_sync.go` 通过幂等迁移维护，不改动 `plans` / `users` 表结构，避免 DDL 冲突。
- **与前端 C 的集成点**：
  - **套餐编辑页（`AdminPlansTab.vue`）**：
    - 保存原套餐前先调用 `POST /api/admin/plans/{id}/preview` 展示 `affected_users`、`over_quota_users`、`added_inbound_ids`、`removed_inbound_ids` 与 `warnings`；
    - 「另存为新套餐」必须要求输入新名称并走 `POST /api/admin/plans`，严禁走 `PUT`；
    - `PUT /api/admin/plans/{id}` 返回非 2xx 时，不得关闭弹窗或清空草稿，展示 `error` 及 `sync.failures`：**仅当 `sync.retryable === true` 时提供“直接重试保存”快捷操作**；当 `sync.retryable === false`（附带 `sync.checkpoint_error`）时，应突出警示本地数据库/检查点异常，引导管理员先排查数据库与 3x-ui 一致性，切勿静默自动重试。
  - **成员编辑页（`AdminUsersTab.vue` 现状核对与配合建议）**：
    - 经核对现网 `web/src/components/admin/AdminUsersTab.vue`：`onToggleStatus` 仅发送 `{ status }`，`onSaveEdit` 非换套餐场景通过 `manualOverrides` 和 `!== editOriginal` 对比仅在数值变更时才携带 `traffic_limit_gb` / `device_limit`，不会主动误发未改默认值；同时后端现已兜底防护“携带未改套餐默认值时绝不误标自定义”。
    - 建议前端 C 后续集成增强：
      1. 成员编辑弹窗在“不换套餐”场景下可增加“恢复跟随套餐默认配额/设备数”动作（调用 `PUT /api/admin/users/{id}` 传 `apply_plan_defaults: true` 或 `custom_traffic_limit: false` / `custom_device_limit: false`）；
      2. 若未来需要支持“将与当前套餐相同数值的成员显式固定为自定义（如固定 `0GB` 不限）”，可在请求中透传 `custom_traffic_limit: true` / `custom_device_limit: true`。
