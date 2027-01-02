<template>
  <div class="plans-page" data-testid="admin-plans-page">
    <!-- 顶部紧凑统计摘要卡 -->
    <div class="summary-strip cols-3 plans-summary-strip">
      <div class="summary-item">
        <div class="summary-label">套餐总数</div>
        <div class="summary-value">{{ plans.length }}</div>
      </div>
      <div class="summary-item">
        <div class="summary-label">可选节点目录</div>
        <div class="summary-value">
          <span>{{ readyCatalogNodes.length }}</span>
          <span class="summary-value-unit">条入站 · 共 {{ totalCatalogExpectedNodes }} 个入口</span>
        </div>
      </div>
      <div class="summary-item">
        <div class="summary-label">启用自动重置</div>
        <div class="summary-value">{{ planStats.autoResetCount }}</div>
      </div>
    </div>

    <!-- 主表格卡片 -->
    <div class="card">
      <div class="table-toolbar">
        <div class="table-toolbar-left">
          <button type="button" class="btn btn-primary" data-testid="btn-create-plan" @click="openCreate">
            + 新建套餐
          </button>
          <button type="button" class="btn" :disabled="refreshing" @click="loadAll(true)">
            {{ refreshing ? '刷新中...' : '刷新' }}
          </button>
          <div class="search-input-wrap">
            <span class="search-input-icon" aria-hidden="true">
              <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <circle cx="11" cy="11" r="8" />
                <line x1="21" y1="21" x2="16.65" y2="16.65" />
              </svg>
            </span>
            <input v-model="keyword" class="input search-input" placeholder="搜索套餐名称或说明..." />
          </div>
        </div>
        <div class="table-toolbar-right">
          <router-link to="/admin/inbounds" class="btn btn-sm">管理入站 ↗</router-link>
          <router-link to="/admin/inbounds?tab=pool" class="btn btn-sm">CF 地址池 ↗</router-link>
        </div>
      </div>

      <div v-if="loadError" class="banner banner-danger" style="margin-bottom: 12px;">
        {{ loadError }}
      </div>

      <div class="table-wrap">
        <table class="table">
          <thead>
            <tr>
              <th>名称</th>
              <th>流量额度</th>
              <th>流量倍率</th>
              <th>有效期</th>
              <th>设备上限</th>
              <th>流量重置</th>
              <th>下发节点</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="p in filteredPlans" :key="p.id" :data-plan-row="p.id">
              <td>
                <div style="display: flex; align-items: center; gap: 6px; flex-wrap: wrap;">
                  <strong>{{ p.name }}</strong>
                  <span v-if="isPlanLegacyUnmigrated(p)" class="badge badge-warning" title="保留原有自定义入口绑定，编辑配额不会丢失">
                    历史配置 · 未联动
                  </span>
                </div>
                <div v-if="p.description" class="form-hint" style="margin: 0;">{{ p.description }}</div>
              </td>
              <td>
                <span class="badge badge-purple mono">{{ p.traffic_limit_gb > 0 ? `${p.traffic_limit_gb} GB` : '不限' }}</span>
              </td>
              <td>
                <span class="badge mono" :class="(p.traffic_rate ?? 1) > 1 ? 'badge-warning' : 'badge-muted'">
                  {{ formatRate(p.traffic_rate) }}
                </span>
              </td>
              <td>
                <span class="badge badge-purple">{{ p.valid_days > 0 ? `${p.valid_days} 天` : '长期' }}</span>
              </td>
              <td class="mono">{{ p.device_limit > 0 ? `${p.device_limit} 台` : '不限' }}</td>
              <td>
                <span class="badge badge-info">{{ resetCycleLabel(p.reset_cycle) }}</span>
              </td>
              <td>
                <div style="display: flex; align-items: center; gap: 6px; flex-wrap: wrap;">
                  <span v-if="isPlanLegacyUnmigrated(p)" class="badge badge-muted mono">{{ p.inbound_bindings?.length }} 条历史绑定</span>
                  <span v-else class="badge badge-success mono">{{ planDisplayNodeCount(p) }} 个节点</span>
                  <span v-if="p.node_ids && p.node_ids.length > 0" class="form-hint" style="margin: 0;">
                    {{ p.node_ids.length }} 条入站
                  </span>
                </div>
              </td>
              <td>
                <div class="btn-group">
                  <button type="button" class="btn btn-sm" :data-testid="`btn-edit-plan-${p.id}`" @click="openEdit(p)">
                    编辑
                  </button>
                  <button type="button" class="btn btn-soft-danger btn-sm" @click="onDelete(p)">删除</button>
                </div>
              </td>
            </tr>
            <tr v-if="filteredPlans.length === 0">
              <td colspan="8" style="text-align: center; color: var(--text-muted);">暂无套餐，请点击左上角「+ 新建套餐」。</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- 新建 / 编辑套餐弹窗（仅右上角 × 关闭，保留未保存防丢与焦点锁定） -->
    <PanelModal
      :visible="showModal"
      :title="editingId ? `编辑套餐 #${editingId}` : '新建套餐'"
      :dirty="isFormDirty"
      :busy="isBusy"
      :saved-message="savedMessage"
      box-class="wide"
      test-id="admin-plan-form-modal"
      @close="closeModal"
    >
      <div
        v-if="actionError && !syncFailure && !converting"
        class="banner banner-danger"
        style="margin-bottom: 12px;"
        data-testid="plan-action-error"
      >
        {{ actionError }}
      </div>

      <!-- 原套餐全员同步失败进度与恢复提示（保留当前草稿，仅 sync.retryable=true 可直接重试） -->
      <div
        v-if="syncFailure && editingId && !saveAsNewOpen"
        class="plan-sync-failure-panel"
        :class="syncFailure.isCheckpointAnomaly ? 'is-checkpoint-anomaly' : 'is-retryable'"
        data-testid="plan-sync-failure-panel"
      >
        <div class="plan-sync-failure-head">
          <strong>
            {{
              syncFailure.isCheckpointAnomaly
                ? '同步检查点或数据库异常（已禁止直接重试）'
                : syncFailure.status === 'partial_failure'
                  ? '原套餐部分成员同步失败（当前草稿已保留）'
                  : '原套餐成员同步失败（当前草稿已保留）'
            }}
          </strong>
          <div class="plan-sync-failure-badges">
            <span class="badge badge-info mono">影响 {{ syncFailure.affectedUsers }} 人</span>
            <span class="badge badge-success mono">已同步 {{ syncFailure.syncedUsers }}</span>
            <span v-if="syncFailure.failedUsers > 0" class="badge badge-danger mono">失败 {{ syncFailure.failedUsers }}</span>
            <span v-if="syncFailure.pendingUsers > 0" class="badge badge-warning mono">未处理 {{ syncFailure.pendingUsers }}</span>
          </div>
        </div>

        <div class="plan-sync-failure-msg">{{ syncFailure.message }}</div>

        <div
          v-if="syncFailure.isCheckpointAnomaly"
          class="plan-checkpoint-alert"
          data-testid="plan-checkpoint-error-alert"
        >
          <div><strong>请勿盲目直接重试：</strong>请先排查服务端数据库错误日志，并核对 3x-ui 客户端与各成员实际状态；确认异常恢复后，点击下方「重新计算」刷新影响预览再继续操作。</div>
          <div v-if="syncFailure.checkpointError" class="mono" style="margin-top: 4px; font-size: 12px; overflow-wrap: anywhere;">
            检查点错误：{{ syncFailure.checkpointError }}
          </div>
        </div>

        <ul
          v-if="syncFailure.failures.length > 0"
          class="plan-sync-failure-list"
          data-testid="plan-sync-failure-list"
        >
          <li v-for="(f, idx) in syncFailure.failures" :key="`${f.user_id}-${idx}`">
            <strong>{{ f.username || `成员 #${f.user_id}` }}</strong>：{{ f.error }}
          </li>
        </ul>

        <div class="plan-sync-failure-actions">
          <button
            v-if="syncFailure.canDirectRetry"
            type="button"
            class="btn btn-primary btn-sm"
            :disabled="isBusy"
            data-testid="btn-plan-sync-retry"
            @click="onRetryPlanSync"
          >
            {{ saving ? '重试中...' : '直接重试同步' }}
          </button>
          <button
            v-else
            type="button"
            class="btn btn-sm"
            :disabled="isBusy || previewState.loading"
            data-testid="btn-plan-sync-recheck"
            @click="requestPlanPreviewNow"
          >
            {{ converting ? '重新预览转换' : '核对后重新计算预览' }}
          </button>
        </div>
      </div>

      <form novalidate @submit.prevent="onFormSubmit">
        <fieldset :disabled="isBusy || createdWithoutId" class="panel-form-fieldset">
          <!-- 常显核心配额表单：名称、流量额度、流量倍率、流量重置、有效期、设备上限 -->
          <div class="grid-3 plan-core-fields">
            <div class="form-group">
              <label class="form-label" for="plan-field-name">套餐名称</label>
              <input
                id="plan-field-name"
                v-model="draft.name"
                class="input"
                required
                placeholder="例如：标准套餐"
                data-testid="input-plan-name"
              />
            </div>

            <div class="form-group">
              <label class="form-label" for="plan-field-limit">流量额度 GB（0 表示不限）</label>
              <input
                id="plan-field-limit"
                v-model.number="draft.traffic_limit_gb"
                type="number"
                min="0"
                step="0.5"
                class="input mono"
                data-testid="input-plan-traffic-limit"
              />
            </div>

            <div class="form-group">
              <label class="form-label" for="plan-field-rate">流量倍率（1.0–20.0）</label>
              <input
                id="plan-field-rate"
                v-model="trafficRateInput"
                type="text"
                inputmode="decimal"
                placeholder="例如 1.0 或 1.5"
                class="input mono"
                :class="{ 'is-invalid': Boolean(trafficRateError) }"
                data-testid="input-plan-traffic-rate"
              />
              <div v-if="trafficRateError" class="form-error">{{ trafficRateError }}</div>
            </div>

            <div class="form-group">
              <label class="form-label" for="plan-field-reset">流量重置</label>
              <select id="plan-field-reset" v-model="draft.reset_cycle" class="select" data-testid="select-plan-reset-cycle">
                <option value="monthly">每月 1 日自动重置</option>
                <option value="every_30d">每 30 天自动重置</option>
                <option value="none">不自动重置</option>
              </select>
            </div>

            <div class="form-group">
              <label class="form-label" for="plan-field-days">有效期 天（0 表示长期）</label>
              <input
                id="plan-field-days"
                v-model.number="draft.valid_days"
                type="number"
                min="0"
                step="1"
                class="input mono"
                data-testid="input-plan-valid-days"
              />
            </div>

            <div class="form-group">
              <label class="form-label" for="plan-field-devices">设备上限 台（0 表示不限）</label>
              <input
                id="plan-field-devices"
                v-model.number="draft.device_limit"
                type="number"
                min="0"
                step="1"
                class="input mono"
                data-testid="input-plan-device-limit"
              />
            </div>
          </div>

          <div class="form-group">
            <label class="form-label" for="plan-field-desc">套餐说明（可选）</label>
            <input
              id="plan-field-desc"
              v-model="draft.description"
              class="input"
              placeholder="例如：适用日常办公与团队成员接入"
              data-testid="input-plan-description"
            />
            <div class="form-hint">倍率最多 1 位小数，新流量按新倍率结算。</div>
          </div>

          <!-- =========================================================
               节点选择区（新版勾选已配置节点 / 未迁移旧套餐安全保留）
               ========================================================= -->
          <div class="plan-nodes-section">
            <div class="plan-nodes-header">
              <div>
                <strong style="font-size: 14px;">订阅节点</strong>
                <div class="form-hint" style="margin: 2px 0 0;">
                  勾选已配置节点（每条入站至多一次），支持纯直连、纯 CF 或混合。
                </div>
              </div>
              <div class="btn-group">
                <button
                  type="button"
                  class="btn btn-sm"
                  :disabled="catalogLoading"
                  @click="loadCatalog(true)"
                >
                  {{ catalogLoading ? '刷新节点...' : '刷新节点' }}
                </button>
                <button
                  type="button"
                  class="btn btn-sm"
                  @click="navigateFromModal('/admin/inbounds')"
                >
                  管理入站 ↗
                </button>
              </div>
            </div>

            <div v-if="catalogError" class="banner banner-danger" style="margin-bottom: 10px;">
              读取节点目录失败：{{ catalogError }}
            </div>

            <!-- 历史自定义旧套餐安全保留模式 -->
            <template v-if="draft.binding_mode === 'legacy'">
              <div class="plan-legacy-card" data-testid="plan-legacy-preserved-box">
                <div class="plan-legacy-head">
                  <div>
                    <strong>历史自定义配置 · 未联动</strong>
                    <div class="form-hint" style="margin: 2px 0 0;">
                      全局域名和地址池的变更不会更新此套餐。当前保留 {{ draft.legacy_bindings.length }} 条历史自定义入口。直接修改上方额度、倍率、重置周期、有效期或设备上限并保存，不会丢失这些配置。
                    </div>
                  </div>
                  <button
                    type="button"
                    class="btn btn-sm"
                    data-testid="btn-migrate-legacy-plan"
                    @click="switchLegacyToNodeMode"
                  >
                    预览转换为联动节点
                  </button>
                </div>

                <details class="sub-fallback-details" style="margin-top: 8px;">
                  <summary>查看保留的历史入口摘要（{{ draft.legacy_bindings.length }} 条）</summary>
                  <ul class="plan-preview-node-list" style="margin-top: 8px;">
                    <li v-for="(b, idx) in draft.legacy_bindings" :key="idx">
                      <strong>{{ b.remark || `入站 #${b.inbound_id}` }}</strong>
                      <span class="mono" style="color: var(--text-muted);">
                        #{{ b.inbound_id }} · {{ b.public_host || '跟随默认主机' }}{{ b.public_port > 0 ? `:${b.public_port}` : '' }}
                      </span>
                    </li>
                  </ul>
                </details>
              </div>
            </template>

            <!-- 新版节点勾选模式 -->
            <template v-else>
              <!-- 若由旧套餐切换而来，给出明确提示并允许一键恢复原配置 -->
              <div
                v-if="hasOriginalLegacyBindings"
                class="banner banner-warning"
                style="margin-bottom: 10px; justify-content: space-between; align-items: center;"
                data-testid="plan-legacy-migrating-banner"
              >
                <div style="font-size: 12.5px;">
                  <strong>转换预览</strong> · 确认转换后将以勾选的节点替换原有 {{ originalLegacyBindings.length }} 条自定义入口。
                  <template v-if="legacyUnmatchedIds.length > 0">
                    原配置中有未就绪入站（{{ legacyUnmatchedIds.map((id) => `#${id}`).join('、') }}），请核对。
                  </template>
                </div>
                <button
                  type="button"
                  class="btn btn-sm"
                  data-testid="btn-restore-legacy-plan"
                  @click="restoreLegacyMode"
                >
                  保留历史配置
                </button>
              </div>

              <!-- 快捷组合预设（纯直连 / 纯 CF / 混合） -->
              <div v-if="readyCatalogNodes.length > 0" class="plan-preset-bar">
                <span class="form-hint" style="margin: 0;">快捷组合：</span>
                <button
                  type="button"
                  class="plan-preset-btn"
                  :aria-pressed="isPresetActive('direct')"
                  :disabled="presetDirectIds.length === 0"
                  data-testid="preset-direct"
                  @click="applyPreset('direct')"
                >
                  纯直连
                </button>
                <button
                  type="button"
                  class="plan-preset-btn"
                  :aria-pressed="isPresetActive('cf')"
                  :disabled="presetCFIds.length === 0"
                  data-testid="preset-cf"
                  @click="applyPreset('cf')"
                >
                  纯 CF
                </button>
                <button
                  type="button"
                  class="plan-preset-btn"
                  :aria-pressed="isPresetActive('mixed')"
                  :disabled="presetMixedIds.length === 0"
                  data-testid="preset-mixed"
                  @click="applyPreset('mixed')"
                >
                  混合
                </button>
              </div>

              <div v-if="catalog.nodes.length && !readyCatalogNodes.length && !catalogLoading && !catalogError" class="banner banner-warning">
                目录中暂无可选入口，请核对各入站的分发范围和配置原因。
              </div>
              <!-- 节点目录勾选列表 -->
              <div v-if="catalog.nodes.length === 0 && !catalogLoading" class="empty-guide" style="margin: 8px 0;">
                <div class="empty-guide-title">暂无可选节点</div>
                <div>请先前往「入站管理」为 3x-ui 入站配置对外地址（直连 / CF 业务域名 / CF 地址池）。</div>
                <div class="empty-guide-actions">
                  <button type="button" class="btn btn-primary btn-sm" @click="navigateFromModal('/admin/inbounds')">
                    前往入站管理配置节点
                  </button>
                </div>
              </div>

              <div v-else class="plan-node-list" data-testid="plan-node-list">
                <label
                  v-for="node in sortedCatalogNodes"
                  :key="node.inbound_id"
                  class="plan-node-row"
                  :class="{
                    'is-selected': isNodeChecked(node.inbound_id),
                    'is-disabled': !isNodeSelectable(node) && !isNodeChecked(node.inbound_id),
                    'is-warning': !isNodeSelectable(node) && isNodeChecked(node.inbound_id),
                  }"
                  :data-plan-node="node.inbound_id"
                >
                  <input
                    type="checkbox"
                    class="plan-node-checkbox"
                    :checked="isNodeChecked(node.inbound_id)"
                    :disabled="!isNodeSelectable(node) && !isNodeChecked(node.inbound_id)"
                    @change="onToggleNode(node)"
                  />
                  <div class="plan-node-main">
                    <div class="plan-node-title-row">
                      <strong>{{ node.name || `入站 #${node.inbound_id}` }}</strong>
                      <span class="mono" style="font-size: 11.5px; color: var(--text-muted);">#{{ node.inbound_id }}</span>
                      <span class="badge" :class="nodeModeBadgeClass(node.mode)">
                        {{ nodeModeLabel(node.mode) }}
                      </span>
                      <span v-if="!isNodeSelectable(node)" class="badge badge-warning">不可选</span>
                    </div>
                    <PublishRouteView :route="catalogRoute(node)" />
                    <small v-if="node.mode === 'cf_pool' && node.node_count > 1">首个池入口 · 共 {{ node.node_count }} 个</small>
                    <div v-if="!isNodeSelectable(node)" class="plan-node-reason">
                      {{ getNodeUnavailableReason(node) }}
                    </div>
                  </div>
                  <div class="plan-node-qty mono" :class="{ 'is-active': isNodeChecked(node.inbound_id) }">
                    {{ node.node_count }} 个节点
                  </div>
                </label>
              </div>

              <div v-if="!editingId || saveAsNewOpen" class="form-hint">新套餐尚未绑定成员。</div>

              <!-- 实时节点统计栏 -->
              <div class="plan-node-result" aria-live="polite" data-testid="plan-node-summary">
                <div class="plan-node-result-main">
                  <span>预计下发</span>
                  <strong class="plan-node-total mono" data-testid="plan-total-node-count">{{ nodePreview.totalNodes }}</strong>
                  <span>个节点</span>
                </div>
                <div class="plan-node-result-meta">
                  CF {{ nodePreview.cfNodes }} 个 · 直连 {{ nodePreview.directNodes }} 个
                  <span v-if="nodePreview.selectedInbounds > 0">（已选 {{ nodePreview.selectedInbounds }} 条入站）</span>
                </div>
              </div>

              <div v-if="nodePreview.unavailableSelected.length > 0" class="form-error" style="margin-top: 6px;">
                已勾选节点中存在不可用项：
                {{ nodePreview.unavailableSelected.map((u) => `${u.name}（${u.reason}）`).join('、') }}。
              </div>
              <div v-else-if="nodePreview.selectedInbounds === 0" class="form-error" style="margin-top: 6px;">
                请至少勾选 1 个已配置的可用节点。
              </div>

              <!-- 折叠订阅节点预览 -->
              <details v-if="nodePreview.entries.length > 0" class="sub-fallback-details" style="margin-top: 8px;">
                <summary>查看订阅节点预览（共 {{ nodePreview.entries.length }} 个）</summary>
                <ul class="plan-preview-node-list" style="margin-top: 8px;" data-testid="plan-subscription-preview-list">
                  <li v-for="(entry, idx) in nodePreview.entries" :key="`${entry.inbound_id}-${idx}`">
                    <strong>{{ entry.label }}</strong>
                    <PublishRouteView v-if="entry.route" :route="entry.route" hints />
                    <span v-else class="mono">{{ entry.endpoint }} · 详细参数待确认</span>
                  </li>
                </ul>
              </details>
            </template>
          </div>

          <!-- =========================================================
               编辑套餐时的原套餐影响预览（POST /api/admin/plans/{id}/preview）
               仅编辑原套餐时需要；进入另存为新套餐模式后隐藏并不阻塞另存
               ========================================================= -->
          <div v-if="editingId && !saveAsNewOpen" class="plan-impact-box" data-testid="plan-impact-preview-box">
            <div class="plan-impact-header">
              <strong>保存前影响预览（原套餐 #{{ editingId }}）</strong>
              <button
                type="button"
                class="text-action-btn"
                :disabled="previewState.loading"
                data-testid="btn-plan-preview-refresh"
                @click="requestPlanPreviewNow"
              >
                {{ previewState.loading ? '计算中...' : '重新计算' }}
              </button>
            </div>

            <div v-if="converting && actionError && !syncFailure" class="banner banner-warning" role="alert" data-testid="plan-conversion-notice">
              {{ actionError }}
            </div>
            <div v-if="previewState.pending || previewState.loading" class="form-hint" style="margin: 6px 0 0;" data-testid="plan-preview-loading">
              {{ previewState.pending ? '配置已变更，正在重新计算对已绑定成员的同步影响...' : '正在计算对已绑定成员的同步影响...' }}
            </div>

            <div v-else-if="previewState.error" class="banner banner-danger" style="margin: 8px 0 0;" data-testid="plan-preview-error">
              <div style="flex: 1;">
                <div>影响预览失败：{{ previewState.error }}</div>
                <div style="font-size: 12px; opacity: 0.9; margin-top: 2px;">
                  取得有效预览后可点击「{{ saveActionLabel }}」。也可选择「另存为新套餐」。
                </div>
              </div>
              <button type="button" class="btn btn-sm" data-testid="btn-plan-preview-retry" @click="requestPlanPreviewNow">重试</button>
            </div>

            <div v-else-if="previewState.data && isEditPreviewReady" class="plan-impact-body" aria-live="polite" data-testid="plan-preview-result">
              <div class="plan-impact-metrics">
                <span class="badge badge-info mono">
                  影响已绑定成员：{{ previewState.data.affected_users }} 人
                </span>
                <span
                  v-if="previewState.data.over_quota_users > 0"
                  class="badge badge-danger mono"
                  data-testid="plan-preview-over-quota"
                >
                  超出新流量额度：{{ previewState.data.over_quota_users }} 人
                </span>
              </div>

              <LegacyPlanComparison v-if="converting && previewState.data.before_bindings && previewState.data.after_bindings"
                :before="previewState.data.before_bindings" :after="previewState.data.after_bindings" :nodes="catalog.nodes" :before-routes="previewState.data.before_routes" :after-routes="previewState.data.after_routes" />
              <LegacyPlanComparison v-else-if="previewState.data.before_routes?.length || previewState.data.after_routes?.length"
                :before="[]" :after="[]" :nodes="catalog.nodes" :before-routes="previewState.data.before_routes" :after-routes="previewState.data.after_routes" editing />
              <div v-if="previewAddedLabels.length > 0" class="plan-impact-line">
                <span class="badge badge-success">新增入站</span>
                <span>{{ previewAddedLabels.join('、') }}</span>
              </div>

              <div v-if="previewRemovedLabels.length > 0" class="plan-impact-line">
                <span class="badge badge-warning">移除入站</span>
                <span>{{ previewRemovedLabels.join('、') }}</span>
              </div>

              <ul
                v-if="previewState.data.warnings && previewState.data.warnings.length > 0"
                class="plan-impact-warnings"
                data-testid="plan-preview-warnings"
              >
                <li v-for="(w, idx) in previewState.data.warnings" :key="idx">{{ w }}</li>
              </ul>

              <div class="form-hint" style="margin: 6px 0 0;">
                「{{ saveActionLabel }}」会更新原套餐并同步已绑定成员，保留已用流量与到期日。仅给新成员使用请选「另存为新套餐」。
              </div>
            </div>

            <div v-else class="form-hint" style="margin: 6px 0 0;" data-testid="plan-preview-stale">
              尚未获取与当前配置匹配的影响预览，请点击右上角「重新计算」。
            </div>
          </div>

          <!-- =========================================================
               另存为新套餐面板（互斥模式：仅创建新套餐，绝不更新原套餐）
               ========================================================= -->
          <div v-if="editingId && saveAsNewOpen" class="plan-save-as-box" data-testid="plan-save-as-panel">
            <div class="plan-save-as-head">
              <div style="display: flex; align-items: center; gap: 6px; flex-wrap: wrap;">
                <strong>另存为新套餐</strong>
                <span class="badge badge-info">原套餐已锁定</span>
              </div>
            </div>
            <div class="form-hint" style="margin: 0 0 8px;">
              当前处于另存模式，原套餐「{{ originalEditingName }}」及已绑定成员不会受影响；点击下方按钮将创建独立新套餐。如需修改原套餐，请点击下方按钮返回。
            </div>
            <div class="plan-save-as-row">
              <input
                v-model="saveAsNewName"
                class="input"
                placeholder="请输入新的套餐名称（不能与原套餐重名）"
                data-testid="input-save-as-new-name"
                @keydown.enter.prevent="onSaveAsNew"
              />
              <button
                type="button"
                class="btn btn-primary"
                :disabled="isBusy || createdWithoutId"
                data-testid="btn-confirm-save-as-new"
                @click="onSaveAsNew"
              >
                {{ saveAsNewBusy ? '创建中...' : '确认另存为新套餐' }}
              </button>
            </div>
            <div v-if="saveAsNewError" class="form-error" data-testid="save-as-new-error">
              {{ saveAsNewError }}
            </div>
          </div>

          <!-- 底部操作栏（无取消/关闭按钮，仅右上角 × 关闭；另存模式与原套餐保存严格互斥） -->
          <div class="btn-group plan-footer-actions">
            <template v-if="editingId && saveAsNewOpen">
              <button
                type="button"
                class="btn"
                :disabled="isBusy"
                data-testid="btn-footer-exit-save-as-new"
                @click="closeSaveAsNewPanel"
              >
                退出另存，返回编辑原套餐
              </button>
            </template>
            <template v-else>
              <button
                v-if="editingId"
                type="button"
                class="btn"
                :disabled="isBusy || createdWithoutId"
                data-testid="btn-open-save-as-new"
                @click="openSaveAsNewPanel"
              >
                另存为新套餐
              </button>
              <button
                :type="converting ? 'button' : 'submit'"
                @click="converting && onSave()"
                class="btn btn-primary"
                :disabled="isBusy || createdWithoutId || (Boolean(editingId) && !isEditPreviewReady)"
                data-testid="btn-plan-save-submit"
              >
                {{
                  saving
                    ? '保存中...'
                    : createdWithoutId
                      ? '已创建（请关闭后重新进入编辑）'
                      : editingId
                        ? saveActionLabel
                        : '创建套餐'
                }}
              </button>
            </template>
          </div>
        </fieldset>
      </form>
    </PanelModal>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import PublishRouteView from './PublishRouteView.vue'
import { catalogRoute, originFromInbound } from '../../utils/publishRoute'
import LegacyPlanComparison from './LegacyPlanComparison.vue'
import PanelModal from '../PanelModal.vue'
import { apiDelete, apiGetCached, apiPost, apiPut, peekApiCache } from '../../api/client'
import { showToast } from '../../stores/auth'
import type {
  NodeCatalogItem,
  NodeCatalogResponse,
  Plan,
  PlanInboundBinding,
  PlanPreviewResponse,
  PlanSyncSummary,
  XUIInboundSummary,
} from '../../types'
import { resetCycleLabel } from '../../utils/format'
import { isReliableEntityId, serializeBaseline } from '../../utils/panelCloseGuard'
import {
  createEmptyPoolConfig,
  nodeModeBadgeClass,
  nodeModeLabel,
  normalizeNodeCatalogResponse,
} from '../../utils/nodeCatalog'
import {
  buildPlanPreviewSignature,
  buildPlanSubmitPayload,
  computePlanNodePreview,
  confirmedPlanUpdate,
  computePresetNodeIds,
  deduplicateNodeIds,
  detectPlanBindingMode,
  evaluateOriginalPlanSaveGate,
  extractMigratableNodeIdsFromLegacy,
  extractPlanSyncFailureState,
  formatInboundIdLabels,
  getNodeUnavailableReason,
  isNodeSelectable,
  isPlanLegacyUnmigrated,
  matchesPresetSelection,
  parseTrafficRate,
  toggleNodeIdSelection,
  validatePlanPreviewResponse,
  validatePlanSave,
  validateSaveAsNewName,
  type PlanBindingMode,
  type PlanPresetKey,
  type PlanSyncFailureView,
} from '../../utils/planEditor'

const router = useRouter()

const cachedPlans = peekApiCache<{ plans: Plan[] }>('/api/admin/plans')
const cachedCatalog = peekApiCache<NodeCatalogResponse>('/api/admin/node-catalog')

const plans = ref<Plan[]>(cachedPlans?.plans || [])
const catalog = ref<NodeCatalogResponse>(
  cachedCatalog ? normalizeNodeCatalogResponse(cachedCatalog) : { nodes: [], pool: createEmptyPoolConfig() },
)

let unmounted = false
let loadSeq = 0
let plansLoadSeq = 0
let catalogLoadSeq = 0
let previewSeq = 0
let previewTimer: ReturnType<typeof setTimeout> | null = null
let previewAbortController: AbortController | null = null

const keyword = ref('')
const refreshing = ref(false)
const loadError = ref('')
const catalogLoading = ref(false)
const catalogError = ref('')

// Modal & submit state
const showModal = ref(false)
const editingId = ref<number | null>(null)
const originalEditingName = ref('')
const originalLegacyBindings = ref<PlanInboundBinding[]>([])
const legacyUnmatchedIds = ref<number[]>([])
const createdWithoutId = ref(false)
const saving = ref(false)
const saveAsNewBusy = ref(false)
const saveAsNewOpen = ref(false)
const saveAsNewName = ref('')
const saveAsNewError = ref('')
const savedMessage = ref('')
const actionError = ref('')
const syncFailure = ref<PlanSyncFailureView | null>(null)
const cleanSnapshot = ref('')

const isBusy = computed(() => saving.value || saveAsNewBusy.value)

const draft = reactive<{
  name: string
  description: string
  traffic_limit_gb: number
  traffic_rate: number
  valid_days: number
  device_limit: number
  reset_cycle: 'monthly' | 'every_30d' | 'none'
  binding_mode: PlanBindingMode
  node_ids: number[]
  legacy_bindings: PlanInboundBinding[]
}>({
  name: '',
  description: '',
  traffic_limit_gb: 100,
  traffic_rate: 1,
  valid_days: 0,
  device_limit: 3,
  reset_cycle: 'monthly',
  binding_mode: 'nodes',
  node_ids: [],
  legacy_bindings: [],
})

const trafficRateInput = ref('1')

// --- Preview state (POST /api/admin/plans/{id}/preview) ---
const previewState = reactive<{
  pending: boolean
  loading: boolean
  error: string
  data: PlanPreviewResponse | null
  matchedSignature: string
}>({
  pending: false,
  loading: false,
  error: '',
  data: null,
  matchedSignature: '',
})

// --- Catalog derived ---
const readyCatalogNodes = computed(() => catalog.value.nodes.filter(isNodeSelectable))

const totalCatalogExpectedNodes = computed(() =>
  readyCatalogNodes.value.reduce((acc, n) => acc + (n.node_count || 0), 0),
)

const sortedCatalogNodes = computed(() => {
  return [...catalog.value.nodes].sort((a, b) => {
    const aSel = isNodeSelectable(a) ? 0 : 1
    const bSel = isNodeSelectable(b) ? 0 : 1
    if (aSel !== bSel) return aSel - bSel
    return a.inbound_id - b.inbound_id
  })
})

const presetDirectIds = computed(() => computePresetNodeIds('direct', catalog.value.nodes))
const presetCFIds = computed(() => computePresetNodeIds('cf', catalog.value.nodes))
const presetMixedIds = computed(() => computePresetNodeIds('mixed', catalog.value.nodes))

function isPresetActive(preset: PlanPresetKey): boolean {
  return matchesPresetSelection(draft.node_ids, preset, catalog.value.nodes)
}

function applyPreset(preset: PlanPresetKey) {
  draft.node_ids = computePresetNodeIds(preset, catalog.value.nodes)
  actionError.value = ''
}

const nodePreview = computed(() =>
  computePlanNodePreview(draft.node_ids, catalog.value.nodes, catalog.value.pool),
)

const hasOriginalLegacyBindings = computed(() => originalLegacyBindings.value.length > 0)

const converting = computed(() => hasOriginalLegacyBindings.value && draft.binding_mode === 'nodes')

const saveActionLabel = computed(() => converting.value ? '确认转换并同步' : '保存并同步')

const previewAddedLabels = computed(() =>
  formatInboundIdLabels(previewState.data?.added_inbound_ids, catalog.value.nodes),
)
const previewRemovedLabels = computed(() =>
  formatInboundIdLabels(previewState.data?.removed_inbound_ids, catalog.value.nodes),
)

const currentEditPreviewSignature = computed(() => {
  if (!showModal.value || !editingId.value || saveAsNewOpen.value) return ''
  const check = validatePlanSave(draft, trafficRateInput.value, catalog.value.nodes)
  if (!check.valid || check.rateValue === undefined) return ''
  const payload = buildPlanSubmitPayload({
    ...draft,
    traffic_rate: check.rateValue,
  })
  return buildPlanPreviewSignature(editingId.value, payload)
})

const isEditPreviewReady = computed(() => {
  if (!editingId.value) return true
  const gate = evaluateOriginalPlanSaveGate({
    editingId: editingId.value,
    saveAsNewOpen: saveAsNewOpen.value,
    createdWithoutId: createdWithoutId.value,
    previewPending: previewState.pending,
    previewLoading: previewState.loading,
    previewError: previewState.error,
    previewData: previewState.data,
    previewMatchedSignature: previewState.matchedSignature,
    currentSignature: currentEditPreviewSignature.value,
  })
  return gate.allowed
})

const catalogReadinessSignature = computed(() =>
  serializeBaseline(
    catalog.value.nodes.map((n) => ({
      id: n.inbound_id,
      mode: n.mode,
      ready: n.ready,
      enabled: n.enabled,
      count: n.node_count,
      bindings: n.bindings,
      protocol: n.protocol,
      domain: n.effective_cf_domain,
      distribution: n.distribution,
      routes: n.routes,
      origin: n.origin,
      support: n.client_support,
    })),
  ),
)

// --- Table stats & filtering ---
const planStats = computed(() => {
  let autoResetCount = 0
  for (const p of plans.value) {
    if (p.reset_cycle && p.reset_cycle !== 'none') autoResetCount++
  }
  return { autoResetCount }
})

const filteredPlans = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return plans.value
  return plans.value.filter(
    (p) => p.name.toLowerCase().includes(kw) || (p.description || '').toLowerCase().includes(kw),
  )
})

function planDisplayNodeCount(p: Plan): number {
  if (Array.isArray(p.node_ids) && p.node_ids.length > 0) {
    return computePlanNodePreview(p.node_ids, catalog.value.nodes, catalog.value.pool).totalNodes
  }
  return 0
}

// --- Dirty tracking ---
function serializePlanMainDraft(): string {
  return serializeBaseline({
    name: draft.name,
    description: draft.description,
    traffic_limit_gb: draft.traffic_limit_gb,
    valid_days: draft.valid_days,
    device_limit: draft.device_limit,
    reset_cycle: draft.reset_cycle,
    traffic_rate_input: trafficRateInput.value,
    binding_mode: draft.binding_mode,
    node_ids: deduplicateNodeIds(draft.node_ids),
    legacy_bindings: draft.legacy_bindings.map((b) => ({ ...b })),
  })
}

const currentPlanMainSnapshot = computed(() => serializePlanMainDraft())

const hasUnappliedSaveAsNewInput = computed(
  () => saveAsNewOpen.value && saveAsNewName.value.trim().length > 0,
)

const isMainFormDirty = computed(
  () => showModal.value && cleanSnapshot.value !== '' && currentPlanMainSnapshot.value !== cleanSnapshot.value,
)

const isFormDirty = computed(
  () => isMainFormDirty.value || (showModal.value && hasUnappliedSaveAsNewInput.value),
)

watch(
  [currentPlanMainSnapshot, () => saveAsNewName.value],
  ([nextMain, nextSaveAs], [prevMain, prevSaveAs]) => {
    if (
      showModal.value &&
      savedMessage.value &&
      ((nextMain !== prevMain && nextMain !== cleanSnapshot.value) ||
        (nextSaveAs !== prevSaveAs && nextSaveAs.trim().length > 0))
    ) {
      savedMessage.value = ''
    }
    if (
      showModal.value &&
      editingId.value &&
      nextMain !== prevMain &&
      !saving.value &&
      !saveAsNewBusy.value
    ) {
      if (saveAsNewOpen.value) {
        invalidatePlanPreview(false)
      } else {
        schedulePlanPreview()
      }
    }
  },
)

watch(catalogReadinessSignature, (next, prev) => {
  if (
    prev &&
    next !== prev &&
    showModal.value &&
    editingId.value &&
    !saveAsNewOpen.value &&
    !saving.value &&
    !saveAsNewBusy.value
  ) {
    schedulePlanPreview()
  }
})

const trafficRateCheck = computed(() => parseTrafficRate(trafficRateInput.value))
const trafficRateError = computed(() => trafficRateCheck.value.error)

function formatRate(rate?: number): string {
  const val = typeof rate === 'number' && Number.isFinite(rate) && rate >= 1 ? rate : 1
  return `${Number(val.toFixed(1))}x`
}

function normalizeBinding(b: Partial<PlanInboundBinding>): PlanInboundBinding {
  return {
    inbound_id: b.inbound_id ?? 1,
    remark: b.remark ?? '',
    public_host: b.public_host ?? '',
    public_port: b.public_port ?? 0,
    sni: b.sni ?? '',
    ws_host: b.ws_host ?? '',
    ws_path: b.ws_path ?? '',
    flow: b.flow ?? '',
    tls_override: b.tls_override ?? '',
    grpc_user_agent: b.grpc_user_agent ?? '',
    ...(b.grpc_authority !== undefined ? { grpc_authority: b.grpc_authority } : {}),
    grpc_service_name: b.grpc_service_name ?? '',
  }
}

// --- Loaders (monotonic sequence guards prevent stale/out-of-order overwrites) ---
async function loadPlans(force = false) {
  const seq = ++plansLoadSeq
  loadError.value = ''
  try {
    const res = await apiGetCached<{ plans: Plan[] }>('/api/admin/plans', {
      force,
      onRevalidate: (fresh) => {
        if (!unmounted && seq === plansLoadSeq) {
          plans.value = fresh.plans || []
        }
      },
    })
    if (!unmounted && seq === plansLoadSeq) {
      plans.value = res.plans || []
    }
  } catch (err: any) {
    if (!unmounted && seq === plansLoadSeq) {
      loadError.value = err?.message || '读取套餐失败'
      showToast(loadError.value, 'error')
    }
  }
}

// Older catalogs have no origin projection. Read the authorized inbound list on demand
// and retain only displayable listener fields in the plan editor.
async function applyCatalog(raw: NodeCatalogResponse, seq: number, force: boolean) {
  if (unmounted || seq !== catalogLoadSeq) return
  const normalized = normalizeNodeCatalogResponse(raw)
  catalog.value = normalized
  if (!normalized.nodes.some(n => !n.origin && !n.routes)) return
  try {
    const source = await apiGetCached<{inbounds: XUIInboundSummary[]}>('/api/admin/xui/inbounds', { force })
    if (unmounted || seq !== catalogLoadSeq || catalog.value.nodes.some(n => n.routes)) return
    const origins = new Map(source.inbounds.map(n => [n.id, originFromInbound(n)]))
    catalog.value = {...catalog.value, nodes: catalog.value.nodes.map(n => ({...n, origin: n.origin || origins.get(n.inbound_id)}))}
  } catch { /* Keep bindings visible when an older panel cannot supply origins. */ }
}

async function loadCatalog(force = false) {
  const seq = ++catalogLoadSeq
  catalogLoading.value = true
  catalogError.value = ''
  try {
    const res = await apiGetCached<NodeCatalogResponse>('/api/admin/node-catalog', {
      force,
      onRevalidate: (fresh) => {
        if (!unmounted && seq === catalogLoadSeq) {
          void applyCatalog(fresh, seq, force)
        }
      },
    })
    if (!unmounted && seq === catalogLoadSeq) {
      await applyCatalog(res, seq, force)
    }
  } catch (err: any) {
    if (!unmounted && seq === catalogLoadSeq) {
      catalogError.value = err?.message || '读取节点目录失败'
    }
  } finally {
    if (!unmounted && seq === catalogLoadSeq) {
      catalogLoading.value = false
    }
  }
}

async function loadAll(force = false) {
  const seq = ++loadSeq
  refreshing.value = true
  await Promise.allSettled([loadPlans(force), loadCatalog(force)])
  if (!unmounted && seq === loadSeq) {
    refreshing.value = false
  }
}

// --- Modal lifecycle ---
function clearPreviewTimer() {
  if (previewTimer !== null) {
    clearTimeout(previewTimer)
    previewTimer = null
  }
}

function abortPreviewRequest() {
  if (previewAbortController) {
    previewAbortController.abort()
    previewAbortController = null
  }
}

function invalidatePlanPreview(pending = false) {
  clearPreviewTimer()
  previewSeq++
  abortPreviewRequest()
  previewState.pending = pending
  previewState.loading = false
  previewState.error = ''
  previewState.data = null
  previewState.matchedSignature = ''
}

function resetPreviewState() {
  invalidatePlanPreview(false)
}

function closeModal() {
  resetPreviewState()
  showModal.value = false
  editingId.value = null
  originalEditingName.value = ''
  originalLegacyBindings.value = []
  legacyUnmatchedIds.value = []
  createdWithoutId.value = false
  saveAsNewOpen.value = false
  saveAsNewName.value = ''
  saveAsNewError.value = ''
  savedMessage.value = ''
  actionError.value = ''
  syncFailure.value = null
  cleanSnapshot.value = ''
}

function navigateFromModal(targetPath: string) {
  if (isBusy.value) return
  if (isFormDirty.value) {
    showToast('当前套餐有未保存修改，请先保存或点击右上角 × 处理后再跳转', 'info')
    return
  }
  closeModal()
  void router.push(targetPath)
}

function openCreate() {
  resetPreviewState()
  editingId.value = null
  originalEditingName.value = ''
  originalLegacyBindings.value = []
  legacyUnmatchedIds.value = []
  createdWithoutId.value = false
  saveAsNewOpen.value = false
  saveAsNewName.value = ''
  saveAsNewError.value = ''
  savedMessage.value = ''
  actionError.value = ''
  syncFailure.value = null

  draft.name = ''
  draft.description = ''
  draft.traffic_limit_gb = 100
  draft.traffic_rate = 1
  trafficRateInput.value = '1'
  draft.valid_days = 0
  draft.device_limit = 3
  draft.reset_cycle = 'monthly'
  draft.binding_mode = 'nodes'
  draft.node_ids = []
  draft.legacy_bindings = []

  cleanSnapshot.value = serializePlanMainDraft()
  showModal.value = true
  void loadCatalog(false)
}

function openEdit(p: Plan) {
  resetPreviewState()
  editingId.value = p.id
  originalEditingName.value = p.name
  createdWithoutId.value = false
  saveAsNewOpen.value = false
  saveAsNewName.value = ''
  saveAsNewError.value = ''
  savedMessage.value = ''
  actionError.value = ''
  syncFailure.value = null

  const mode = detectPlanBindingMode(p)
  const normalizedBindings = (p.inbound_bindings || []).map((item) => normalizeBinding(item))
  originalLegacyBindings.value = mode === 'legacy' ? normalizedBindings.map((b) => ({ ...b })) : []
  legacyUnmatchedIds.value = []

  draft.name = p.name
  draft.description = p.description || ''
  draft.traffic_limit_gb = p.traffic_limit_gb
  const rateVal =
    typeof p.traffic_rate === 'number' && Number.isFinite(p.traffic_rate) && p.traffic_rate >= 1
      ? p.traffic_rate
      : 1
  draft.traffic_rate = rateVal
  trafficRateInput.value = String(Number(rateVal.toFixed(1)))
  draft.valid_days = p.valid_days
  draft.device_limit = p.device_limit
  draft.reset_cycle = p.reset_cycle
  draft.binding_mode = mode
  draft.node_ids = mode === 'nodes' ? deduplicateNodeIds(p.node_ids || []) : []
  draft.legacy_bindings = mode === 'legacy' ? normalizedBindings : []

  cleanSnapshot.value = serializePlanMainDraft()
  showModal.value = true
  void loadCatalog(false)
  void requestPlanPreviewNow()
}

// --- Node selection & Legacy migration ---
function isNodeChecked(inboundId: number): boolean {
  return draft.node_ids.includes(inboundId)
}

function onToggleNode(node: NodeCatalogItem) {
  draft.node_ids = toggleNodeIdSelection(draft.node_ids, node)
  actionError.value = ''
}

function switchLegacyToNodeMode() {
  const { matchedIds, unmatchedIds } = extractMigratableNodeIdsFromLegacy(
    originalLegacyBindings.value,
    catalog.value.nodes,
  )
  legacyUnmatchedIds.value = unmatchedIds
  draft.binding_mode = 'nodes'
  draft.node_ids = matchedIds
  actionError.value = ''
}

function restoreLegacyMode() {
  draft.binding_mode = 'legacy'
  draft.legacy_bindings = originalLegacyBindings.value.map((b) => ({ ...b }))
  draft.node_ids = []
  legacyUnmatchedIds.value = []
  actionError.value = ''
}

// --- Edit Preview (POST /api/admin/plans/{id}/preview) ---
function schedulePlanPreview() {
  // Immediately clear stale result & invalidate any in-flight preview response!
  invalidatePlanPreview(false)
  if (!showModal.value || !editingId.value || saveAsNewOpen.value) return

  const check = validatePlanSave(draft, trafficRateInput.value, catalog.value.nodes)
  if (!check.valid || check.rateValue === undefined) {
    previewState.error = check.error
    return
  }

  previewState.pending = true
  previewTimer = setTimeout(() => {
    previewTimer = null
    void requestPlanPreviewNow()
  }, 280)
}

async function requestPlanPreviewNow() {
  // Always invalidate prior timer, seq, and in-flight fetch before even checking validation!
  invalidatePlanPreview(false)
  const targetId = editingId.value
  if (!showModal.value || !targetId || saveAsNewOpen.value) return

  const check = validatePlanSave(draft, trafficRateInput.value, catalog.value.nodes)
  if (!check.valid || check.rateValue === undefined) {
    previewState.error = check.error
    return
  }

  const seq = previewSeq
  const controller = new AbortController()
  previewAbortController = controller
  previewState.loading = true
  previewState.error = ''

  const payload = buildPlanSubmitPayload({
    ...draft,
    traffic_rate: check.rateValue,
  })
  const requestSignature = buildPlanPreviewSignature(targetId, payload)

  try {
    const res = await apiPost<PlanPreviewResponse>(
      `/api/admin/plans/${targetId}/preview`,
      payload,
      { signal: controller.signal },
    )
    if (
      unmounted ||
      !showModal.value ||
      editingId.value !== targetId ||
      saveAsNewOpen.value ||
      seq !== previewSeq
    ) {
      return
    }
    if (currentEditPreviewSignature.value !== requestSignature) {
      return
    }
    const validated = validatePlanPreviewResponse(res, converting.value)
    if (!validated.valid || !validated.data) {
      previewState.data = null
      previewState.matchedSignature = ''
      previewState.error = validated.error
      return
    }
    previewState.data = validated.data
    previewState.matchedSignature = requestSignature
    previewState.error = ''
    if (syncFailure.value?.isCheckpointAnomaly) {
      syncFailure.value = null
      actionError.value = ''
    }
  } catch (err: any) {
    if (
      unmounted ||
      !showModal.value ||
      editingId.value !== targetId ||
      saveAsNewOpen.value ||
      seq !== previewSeq
    ) {
      return
    }
    previewState.data = null
    previewState.matchedSignature = ''
    previewState.error = err?.message || '无法获取同步影响预览，请稍后重试'
  } finally {
    if (previewAbortController === controller) {
      previewAbortController = null
    }
    if (!unmounted && seq === previewSeq) {
      previewState.loading = false
      previewState.pending = false
    }
  }
}

// --- Form submit dispatcher (strictly isolated when Save-As-New mode is open) ---
function onFormSubmit() {
  if (converting.value || saveAsNewOpen.value) {
    // In Save-As-New mode, form submission / Enter in main form fields must NEVER PUT the original plan.
    return
  }
  void onSave()
}

function onRetryPlanSync() {
  if (converting.value || !syncFailure.value?.canDirectRetry) return
  void onSave()
}

// --- Save / Save & Sync ---
async function onSave() {
  if (saveAsNewOpen.value) return
  if (saving.value || saveAsNewBusy.value) return
  if (createdWithoutId.value) {
    showToast('套餐已创建但未返回可靠 ID，请点击右上角 × 关闭后从列表重新进入编辑', 'info')
    return
  }

  savedMessage.value = ''
  actionError.value = ''

  if (syncFailure.value?.isCheckpointAnomaly) {
    const msg = '检测到同步检查点或数据库异常，禁止直接重试；请先排查数据库并核对成员状态，再点击「重新计算」影响预览'
    actionError.value = msg
    showToast(msg, 'error')
    return
  }

  const check = validatePlanSave(draft, trafficRateInput.value, catalog.value.nodes)
  if (!check.valid || check.rateValue === undefined) {
    actionError.value = check.error
    showToast(check.error, 'error')
    return
  }

  const normalizedDraft = {
    ...draft,
    traffic_rate: check.rateValue,
    traffic_limit_gb: Number(draft.traffic_limit_gb),
    valid_days: Number(draft.valid_days),
    device_limit: Number(draft.device_limit),
  }
  const payload = buildPlanSubmitPayload(normalizedDraft)

  if (editingId.value) {
    const submitSignature = buildPlanPreviewSignature(editingId.value, payload)
    const gate = evaluateOriginalPlanSaveGate({
      editingId: editingId.value,
      saveAsNewOpen: saveAsNewOpen.value,
      createdWithoutId: createdWithoutId.value,
      previewPending: previewState.pending,
      previewLoading: previewState.loading,
      previewError: previewState.error,
      previewData: previewState.data,
      previewMatchedSignature: previewState.matchedSignature,
      currentSignature: submitSignature,
    })
    if (!gate.allowed) {
      actionError.value = gate.reason
      showToast(gate.reason, 'error')
      if (gate.needsPreviewRefresh && !previewState.loading) {
        void requestPlanPreviewNow()
      }
      return
    }
  }

  saving.value = true
  try {
    draft.traffic_rate = normalizedDraft.traffic_rate
    draft.traffic_limit_gb = normalizedDraft.traffic_limit_gb
    draft.valid_days = normalizedDraft.valid_days
    draft.device_limit = normalizedDraft.device_limit
    trafficRateInput.value = String(Number(draft.traffic_rate.toFixed(1)))

    const submittedMainSnapshot = serializePlanMainDraft()

    if (editingId.value) {
      const targetId = editingId.value
      const confirmed = confirmedPlanUpdate(payload, converting.value, previewState.data)
      if (converting.value) invalidatePlanPreview()
      const res = await apiPut<{ plan?: Plan; sync?: PlanSyncSummary }>(`/api/admin/plans/${targetId}`, confirmed)
      if (unmounted) return
      syncFailure.value = null
      originalEditingName.value = res?.plan?.name || draft.name.trim()
      if (draft.binding_mode === 'nodes') {
        originalLegacyBindings.value = []
        legacyUnmatchedIds.value = []
      }
      cleanSnapshot.value = submittedMainSnapshot
      const syncedUsers = res?.sync?.synced_users ?? 0
      const affectedUsers = res?.sync?.affected_users ?? 0
      const syncDetail =
        affectedUsers > 0 ? `（已同步 ${syncedUsers}/${affectedUsers} 名绑定成员）` : ''
      if (serializePlanMainDraft() === submittedMainSnapshot && !hasUnappliedSaveAsNewInput.value) {
        savedMessage.value = `套餐 #${targetId} 已保存并同步${syncDetail}，可继续编辑或点击右上角 × 关闭`
      }
      showToast(affectedUsers > 0 ? `套餐已保存并同步 ${syncedUsers}/${affectedUsers} 名成员` : '套餐已保存并同步')
      invalidatePlanPreview(false)
      await loadAll(true)
      if (!unmounted && showModal.value && editingId.value === targetId && !saveAsNewOpen.value) {
        void requestPlanPreviewNow()
      }
    } else {
      const res = await apiPost<{ plan?: Plan }>('/api/admin/plans', payload)
      if (unmounted) return
      syncFailure.value = null
      if (isReliableEntityId(res?.plan?.id)) {
        editingId.value = res.plan.id
        originalEditingName.value = res.plan.name || draft.name.trim()
      } else {
        createdWithoutId.value = true
      }
      cleanSnapshot.value = submittedMainSnapshot
      if (serializePlanMainDraft() === submittedMainSnapshot) {
        savedMessage.value = editingId.value
          ? `套餐已创建（#${editingId.value}），继续修改并保存将更新此套餐`
          : '套餐已创建，但服务端未返回套餐 ID；为防重复创建，请点击右上角 × 关闭后从列表重新进入编辑'
      }
      showToast(
        createdWithoutId.value
          ? '套餐已创建（未返回套餐 ID，请关闭后从列表重新进入编辑）'
          : '套餐已创建',
      )
      await loadAll(true)
      if (!unmounted && showModal.value && editingId.value && !createdWithoutId.value) {
        void requestPlanPreviewNow()
      }
    }
  } catch (err: any) {
    const failureState = extractPlanSyncFailureState(err, converting.value)
    syncFailure.value = failureState
    const msg = failureState?.message || err?.message || '保存套餐失败'
    actionError.value = msg
    if (converting.value && !failureState && err?.status === 409 && err.data?.error === '转换预览已失效，请重新预览') {
      invalidatePlanPreview()
      actionError.value = '转换预览已失效。草稿已保留，请核对最新节点与成员影响，再次确认转换。'
      await loadCatalog(true)
      await requestPlanPreviewNow()
      return
    }
    if (converting.value && !failureState) {
      actionError.value = `${msg} 草稿已保留，请核对套餐当前状态，重新预览后再次确认转换。`
      return
    }
    if (failureState?.isCheckpointAnomaly) {
      // Lock blind re-submit until the admin verifies DB & explicitly recomputes impact preview
      previewState.matchedSignature = ''
    }
    if (!failureState) {
      showToast(msg, 'error')
    }
  } finally {
    saving.value = false
  }
}

// --- Save As New Plan (mutually exclusive mode; creates new plan only, never updates original) ---
function openSaveAsNewPanel() {
  if (isBusy.value || createdWithoutId.value) return
  actionError.value = ''
  saveAsNewError.value = ''
  syncFailure.value = null
  // Cancel any in-flight original-plan preview when entering Save-As-New mode
  invalidatePlanPreview(false)
  const base = (draft.name || originalEditingName.value || '套餐').trim()
  saveAsNewName.value = `${base} - 新版`
  saveAsNewOpen.value = true
}

function closeSaveAsNewPanel() {
  if (isBusy.value) return
  saveAsNewOpen.value = false
  saveAsNewName.value = ''
  saveAsNewError.value = ''
  actionError.value = ''
  if (showModal.value && editingId.value && !createdWithoutId.value) {
    void requestPlanPreviewNow()
  }
}

async function onSaveAsNew() {
  if (saving.value || saveAsNewBusy.value) return
  if (createdWithoutId.value) {
    showToast('套餐已创建但未返回可靠 ID，请点击右上角 × 关闭后从列表重新进入编辑', 'info')
    return
  }

  saveAsNewError.value = ''
  actionError.value = ''
  savedMessage.value = ''

  const nameErr = validateSaveAsNewName(saveAsNewName.value, originalEditingName.value, plans.value)
  if (nameErr) {
    saveAsNewError.value = nameErr
    showToast(nameErr, 'error')
    return
  }

  const check = validatePlanSave(draft, trafficRateInput.value, catalog.value.nodes, saveAsNewName.value)
  if (!check.valid || check.rateValue === undefined) {
    saveAsNewError.value = check.error
    showToast(check.error, 'error')
    return
  }

  const sourceEditingId = editingId.value
  const newName = saveAsNewName.value.trim()
  const payload = buildPlanSubmitPayload(
    {
      ...draft,
      traffic_rate: check.rateValue,
      traffic_limit_gb: Number(draft.traffic_limit_gb),
      valid_days: Number(draft.valid_days),
      device_limit: Number(draft.device_limit),
    },
    newName,
  )

  saveAsNewBusy.value = true
  try {
    const res = await apiPost<{ plan?: Plan }>('/api/admin/plans', payload)
    if (unmounted) return

    const createdId = res?.plan?.id
    const hasReliableNewId = isReliableEntityId(createdId) && createdId !== sourceEditingId

    // Always clear original-plan preview and leave Save-As-New mode only on confirmed creation
    resetPreviewState()
    saveAsNewOpen.value = false
    saveAsNewName.value = ''
    saveAsNewError.value = ''

    draft.name = newName
    draft.traffic_rate = check.rateValue
    draft.traffic_limit_gb = Number(draft.traffic_limit_gb)
    draft.valid_days = Number(draft.valid_days)
    draft.device_limit = Number(draft.device_limit)
    trafficRateInput.value = String(Number(check.rateValue.toFixed(1)))

    if (hasReliableNewId) {
      editingId.value = createdId
      originalEditingName.value = res?.plan?.name || newName
      if (draft.binding_mode === 'nodes') {
        originalLegacyBindings.value = []
        legacyUnmatchedIds.value = []
      }
      cleanSnapshot.value = serializePlanMainDraft()
      savedMessage.value = `已另存为新套餐「${originalEditingName.value}」（#${editingId.value}），原套餐未受影响；继续保存将更新此新套餐`
      showToast(`已另存为新套餐「${originalEditingName.value}」`)
    } else {
      // Detach from original plan ID so subsequent actions can NEVER touch the original plan
      editingId.value = null
      originalEditingName.value = ''
      createdWithoutId.value = true
      cleanSnapshot.value = serializePlanMainDraft()
      savedMessage.value = `已另存为新套餐「${newName}」，但服务端未返回可靠新套餐 ID（原套餐未受影响）；请点击右上角 × 关闭后从列表重新进入`
      showToast('已另存为新套餐（未返回可靠新套餐 ID，请关闭后从列表重新进入）')
    }

    await loadAll(true)
    if (!unmounted && showModal.value && editingId.value && !createdWithoutId.value) {
      void requestPlanPreviewNow()
    }
  } catch (err: any) {
    // Stay in Save-As-New mode on failure so user never accidentally PUTs the original plan
    const msg = err?.message || '另存为新套餐失败'
    saveAsNewError.value = msg
    actionError.value = msg
    showToast(msg, 'error')
  } finally {
    saveAsNewBusy.value = false
  }
}

async function onDelete(p: Plan) {
  if (!window.confirm(`确定删除套餐「${p.name}」吗？`)) return
  try {
    await apiDelete(`/api/admin/plans/${p.id}`)
    showToast('套餐已删除')
    await loadAll(true)
  } catch (err: any) {
    showToast(err?.message || '删除失败', 'error')
  }
}

onMounted(() => {
  void loadAll()
})

onBeforeUnmount(() => {
  unmounted = true
  resetPreviewState()
})
</script>
