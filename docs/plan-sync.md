# 套餐编辑全员同步、编辑预览与另存新套餐说明（方案 B）

本文档说明 `3x-ui-portal` 在套餐管理中的**修改原套餐全员同步**、**编辑影响预览**及**另存为新套餐**语义、接口约定、失败恢复机制，以及与入站节点后端（A）和前端界面（C）的集成契约。

---

## 1. 修改前后的语义对照

| 场景 | 改造前（`83da61a`） | 改造后（本实现） |
| --- | --- | --- |
| **保存原套餐** (`PUT /api/admin/plans/{id}`) | 仅更新 SQLite `plans` 表，不结算未同步流量、不更新存量成员配额/设备/重置周期、不同步 3x-ui 客户端；新增入站对存量成员缺客户端，移除入站或改倍率可能丢流量/重计。 | 在 `syncer.Lock()` 串行保护下，对**全部已绑定成员**执行旧规则结算、配额/设备/重置周期/状态更新与 3x-ui 客户端同步；未绑定成员与其他套餐严格隔离；仅全部成员同步成功后才提交 `plans` 表，任一成员失败均返回非 2xx 并持久化恢复检查点。 |
| **编辑预览** (`POST /api/admin/plans/{id}/preview`) | 无此接口。 | 新增严格只读预览接口，复用同一套餐解析路径，返回真实影响人数、超限人数、增删入站 ID 与风险警告，零数据库/3x-ui 写副作用。 |
| **另存为新套餐** (`POST /api/admin/plans`) | 创建新套餐记录。 | 保持独立 `POST` 语义与名称唯一约束（重名返回 `409`），即使请求体误带 `id` 也不会覆盖原套餐或触发任何存量成员同步与 3x-ui 调用。 |
| **单独给成员换套餐** (`PUT /api/admin/users/{id}`) | 结算旧套餐未同步流量、同步 3x-ui 并更新基线、按需应用新套餐默认值与有效期。 | 原语义完整保留无回退；额外记录/重置 `user_quota_overrides`，准确区分“继承套餐上限”与“成员显式自定义上限”。 |

---

## 2. 核心同步与边界规则

1. **隔离范围**：仅影响 `users.plan_id == id` 的已绑定成员；`plan_id IS NULL` 或绑定其他套餐的成员不受任何影响。
2. **继承 vs 成员自定义上限**：
   - `traffic_limit_bytes` 与 `device_limit` 通过 `user_quota_overrides` 表与旧套餐基准值双重判定：
     - 显式通过 `PUT /api/admin/users/{id}` 修改过某项上限的成员，标记为自定义，即使后续套餐上限恰好改到同值再改走也持续保留自定义值；
     - 历史存量库中数值已偏离旧套餐默认值的成员自动识别并补记为自定义；
     - 成员单独换套餐（或显式传 `apply_plan_defaults: true` 且未覆盖该项）时自动恢复继承。
3. **保留字段**：
   - `valid_days`（有效天数）**仅用于后续新分配/换套餐**，不修改现有成员的 `expires_at`；
   - 现有成员的已用流量、已绑 HWID 设备记录（`user_devices`）、`sub_token`、`client_uuid`、`xui_email` 均完整保留。
   - 下调 `device_limit` 后同步更新 3x-ui `limitIp`，保留已有 HWID 绑定，已有设备可继续拉取订阅，超限后禁止绑定新设备。
4. **重置周期（`reset_cycle` -> `next_reset_at`）**：
   - 未变更 `reset_cycle` 时保持成员原有 `next_reset_at` 不动；
   - 变更周期时按当前时刻 `now` 以新周期计算后续重置时间（`monthly` 为下月 1 日 `00:00 UTC`，`every_30d` 为 `now + 30d`，`none` 为 `nil`），**不会因编辑立即清零已用流量，也不会延长到期时间**。
5. **倍率与入站变更的流量结算与基线**：
   - 修改 `traffic_rate`、增删唯一 `inbound_id` 或变更成员生效流量上限前，先按**旧套餐倍率**结算 3x-ui 中未同步的增量流量；
   - 3x-ui 客户端按唯一 `inbound_id` 去重（同入站多 CF 入口只同步/计费一次）；
   - **纯修改对外入口参数**（如 `public_host`、端口、别名、SNI、WS/gRPC 覆盖或同入站增删重复入口行）且未改变唯一 `inbound_id` 集合与有效 `Flow` 时，**零 3x-ui 写操作**，绝不重建客户端或重置流量；
   - 移除入站前持久化已结算流量并在每次删除后扣减对应入站原始计数，新增入站后重新读取新套餐入站原始基线（保留入站取 `min(pre, fresh)` 防并发活流漏计，新增入站取 `fresh` 吸收残留计数防基线跳变），彻底防止重计、漏计和基线跳变。
6. **状态安全**：
   - 下调流量上限或结算未同步流量导致 `traffic_used_bytes >= traffic_limit_bytes` 时，立即置为 `traffic_exceeded` 并在 3x-ui 禁用全部入站（含本次新增入站）；
   - 放宽上限（含改为 `0` 不限）时，仅将未到期且未手动停用的 `traffic_exceeded` 成员恢复为 `active` 并重新启用；
   - **`disabled`（手动停用）与 `expired`（已到期）成员绝不会被套餐编辑意外恢复**，新建入站客户端亦以 `enable: false` 下发。

---

## 3. 接口约定与样例

### 3.1 编辑影响预览：`POST /api/admin/plans/{id}/preview`

- **权限**：仅管理员（未登录 `401`，普通成员 `403`）。
- **请求体**：与 `PUT /api/admin/plans/{id}` 完全相同（兼容旧 `inbound_bindings` 与集成后的 `node_ids`）。
- **响应（`200 OK`）**：

```json
{
  "affected_users": 6,
  "over_quota_users": 1,
  "added_inbound_ids": [3],
  "removed_inbound_ids": [2],
  "warnings": [
    "将导致 1 名正常成员因配额下调或未同步流量结算而超限停用",
    "移除入站 #2 将撤销存量成员在对应 3x-ui 入站的客户端权限，移除前会按旧倍率结算未同步流量",
    "流量倍率将由 1.0x 调整为 2.0x：保存前先按旧倍率结算未同步流量，新倍率仅对后续新增流量生效",
    "有 1 名成员配置了自定义流量上限，本次修改将保留其自定义值"
  ]
}
```

- **错误响应**：沿用 `{"error": "..."}` 封装（参数错误 `400`、不存在 `404`、重名 `409`）。若预览时 3x-ui 暂时不可达，仍返回 `200`（按数据库已同步流量估算）并在 `warnings` 中明确提示连接失败风险。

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

- **部分失败 / 上游失败响应（`502 Bad Gateway`）**：**绝不修改 `plans` 表并返回成功**，返回可操作的中文 `error` 与结构化 `sync`：

```json
{
  "error": "同步绑定成员失败（已同步 1/3，失败 1，未处理 1）：bob: add inbound 3: ...。套餐尚未最终提交，修复原因后可直接重试保存以继续同步剩余成员。",
  "sync": {
    "status": "partial_failure",
    "retryable": true,
    "affected_users": 3,
    "synced_users": 1,
    "failed_users": 1,
    "pending_users": 1,
    "over_quota_users": 0,
    "added_inbound_ids": [3],
    "removed_inbound_ids": [2],
    "failures": [
      {
        "user_id": 12,
        "username": "bob",
        "error": "add inbound 3: 3x-ui HTTP 500: ..."
      }
    ]
  }
}
```

### 3.3 另存为新套餐：`POST /api/admin/plans`

- 使用新名称调用 `POST /api/admin/plans`；重名返回 `409 Conflict`；创建成功后返回 `201 Created`（`{"plan": ...}`），**不触碰原套餐、原绑定成员及 3x-ui**。

---

## 4. 失败恢复、并发与幂等机制

- **并发串行**：`PUT /api/admin/plans/{id}`、`SyncOnce`、`PUT /api/admin/users/{id}`、`reset-traffic`、`reset-sub`、`DELETE /api/admin/users/{id}` 及成员注册 `POST /api/auth/register` 均通过 `s.syncer.Lock()` 串行保护，防止竞态与漏同步新注册成员。
- **预检零写入**：重名冲突、入站参数非法、3x-ui 不可达或新增入站 ID 在 3x-ui 中不存在时，在任何写入前即中止，保证数据库与 3x-ui 零改动。
- **部分写入检查点（`plan_sync_state`）**：
  - 3x-ui 同步顺序为「先增新入站 -> 再更新保留入站 -> 持久化结算后删旧入站」，降低中途失败破坏现有连接的风险；
  - 若部分成员已同步成功而后续成员失败，系统将检查点写入 `plan_sync_state` 而不提前覆盖 `plans` 表；
  - 故障窗口内，`SyncOnce`、`/sub/{token}`、单用户操作与 `preview` 均通过 `EffectivePlanForUser` 自动按各成员实际生效版本计费与下发节点，杜绝分裂期重计或订阅失效；
  - 管理员修复 3x-ui 后直接**重放同一 `PUT`**，已同步成员自动跳过（幂等无重复写），剩余成员继续完成同步并在全部成功后提交 `plans` 表、清除检查点；亦支持提交原套餐配置直接回滚已同步成员。

---

## 5. 与 A / C 集成注意事项

- **与入站后端 A 的集成点**：
  - `internal/server/plan_sync.go` 保留单一入口 `(s *Server) resolvePlanFromRequest(ctx, req, existing)`，默认直接调用 `handlers_admin.go` 中的 `buildPlanFromRequest(req, existing)`；
  - 集成 A 时，若 A 将 `buildPlanFromRequest` 扩展为解析 `node_ids` 并展开标准 `InboundBindings`（或改为带 `ctx` 的 `*Server` 方法），**仅需同步调整 `resolvePlanFromRequest` 这一处调用**，`PUT /api/admin/plans/{id}` 与 `POST /api/admin/plans/{id}/preview` 即自动支持 `node_ids`；
  - `store.PlanSyncState` 通过 JSON 序列化完整 `model.Plan`，A 在 `model.Plan` 新增的 `NodeIDs` 字段会自动保留；B 新增的两张独立表（`user_quota_overrides`、`plan_sync_state`）位于 `internal/store/plan_sync.go`，不改动 `plans` / `users` 表结构，避免 DDL 冲突。
- **与前端 C 的集成点**：
  - 保存原套餐前先调用 `POST /api/admin/plans/{id}/preview` 展示 `affected_users`、`over_quota_users`、`added_inbound_ids`、`removed_inbound_ids` 与 `warnings`；
  - 「另存为新套餐」必须要求输入新名称并走 `POST /api/admin/plans`，严禁走 `PUT`；
  - `PUT /api/admin/plans/{id}` 返回非 2xx 时，不得关闭弹窗或清空草稿，直接展示 `error` 及 `sync.failures` 并提供“重试保存”按钮（直接重放同一 `PUT` 请求即可续传）。
