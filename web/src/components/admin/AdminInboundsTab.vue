<template>
  <div class="inbounds-page" data-testid="admin-inbounds-page">
    <!-- 顶部两页标签导航（沿用现有软件管理/运维概览/系统设置 .tabs / .tab-btn 样式） -->
    <div class="settings-tabs-bar">
      <div class="tabs settings-tabs" role="tablist" aria-label="入站管理分组">
        <button
          v-for="(tab, idx) in INBOUNDS_TABS"
          :id="`inbounds-tab-${tab.key}`"
          :key="tab.key"
          :ref="(el) => setTabBtnRef(tab.key, el)"
          type="button"
          role="tab"
          class="tab-btn"
          :class="{ active: activeTab === tab.key }"
          :aria-selected="activeTab === tab.key"
          :aria-controls="`inbounds-panel-${tab.key}`"
          :tabindex="activeTab === tab.key ? 0 : -1"
          :data-inbounds-tab="tab.key"
          @click="selectTab(tab.key)"
          @keydown="onTabKeydown($event, idx)"
        >
          <span>{{ tab.label }}</span>
          <span
            v-if="tab.key === 'pool' && isPoolDirty"
            class="settings-tab-dirty-dot"
            title="CF 地址池有未保存更改"
            aria-label="CF 地址池有未保存更改"
          />
        </button>
      </div>
    </div>

    <!-- =========================================================
         Tab 1：入站列表（3x-ui 入站管理 + Portal 节点对接状态）
         ========================================================= -->
    <section
      id="inbounds-panel-inbounds"
      role="tabpanel"
      aria-labelledby="inbounds-tab-inbounds"
      :hidden="activeTab !== 'inbounds'"
      v-show="activeTab === 'inbounds'"
      data-testid="inbounds-panel-inbounds"
    >
      <!-- 顶部摘要卡（窄屏紧凑 2×2） -->
      <div class="summary-strip cols-4 inbounds-summary-strip">
        <div class="summary-item">
          <div class="summary-label">总流量</div>
          <div class="summary-value">
            <span class="mono summary-traffic-num">
              {{ formatBytes(summary.totalUp + summary.totalDown) }}
            </span>
          </div>
          <div class="summary-sub mono">
            ↑ {{ formatBytes(summary.totalUp) }} / ↓ {{ formatBytes(summary.totalDown) }}
          </div>
        </div>

        <div class="summary-item">
          <div class="summary-label">3x-ui 入站</div>
          <div class="summary-value">
            <span>{{ inbounds.length }}</span>
            <span class="summary-value-unit">启用 {{ summary.enabled }}</span>
          </div>
          <div class="summary-sub">原始启停与流量管理</div>
        </div>

        <div class="summary-item">
          <div class="summary-label">可选节点</div>
          <div class="summary-value">
            <span>{{ catalogStats.readyCount }}</span>
            <span class="summary-value-unit">/ {{ inbounds.length }} 就绪</span>
          </div>
          <div class="summary-sub">展开 {{ catalogStats.totalExpectedNodes }} 个入口</div>
        </div>

        <div class="summary-item">
          <div class="summary-label">CF 地址池</div>
          <div class="summary-value">
            <span>{{ catalog.pool.addresses.length }}</span>
            <span class="summary-value-unit">地址 · {{ catalog.pool.ref_count }} 引用</span>
          </div>
          <div class="summary-sub">
            <button type="button" class="text-action-btn" @click="selectTab('pool')">
              管理地址池 →
            </button>
          </div>
        </div>
      </div>

      <!-- 主白色内容卡 -->
      <div class="card">
        <div class="table-toolbar">
          <div class="table-toolbar-left">
            <button type="button" class="btn btn-primary" data-testid="btn-add-inbound" @click="openCreate">
              <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <line x1="12" y1="5" x2="12" y2="19" />
                <line x1="5" y1="12" x2="19" y2="12" />
              </svg>
              添加入站
            </button>

            <button type="button" class="btn" :disabled="loading" @click="loadAll(true)">
              <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                <polyline points="23 4 23 10 17 10" />
                <polyline points="1 20 1 14 7 14" />
                <path d="M3.51 9a9 9 0 0 1 14.85-3.36L23 10M1 14l4.64 4.36A9 9 0 0 0 20.49 15" />
              </svg>
              {{ loading ? '刷新中...' : '刷新' }}
            </button>

            <div class="search-input-wrap">
              <span class="search-input-icon" aria-hidden="true">
                <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                  <circle cx="11" cy="11" r="8" />
                  <line x1="21" y1="21" x2="16.65" y2="16.65" />
                </svg>
              </span>
              <input v-model="keyword" class="input search-input" placeholder="搜索备注 / 节点名 / 地址 / 端口..." />
            </div>
          </div>

          <div class="table-toolbar-right">
            <router-link to="/admin/plans" class="btn btn-sm">前往套餐管理 ↗</router-link>
          </div>
        </div>

        <div class="portal-scope-note">
          仅保存 Portal 节点映射与订阅参数，不会自动修改 Cloudflare DNS 或 Nginx。
        </div>

        <div v-if="loadError" class="banner banner-danger" style="margin-bottom: 12px;">
          {{ loadError }}
        </div>
        <div v-if="catalogError" class="banner banner-warning" style="margin-bottom: 12px;">
          <span>节点目录读取失败：{{ catalogError }}（3x-ui 原始入站列表仍可正常查看与操作）</span>
        </div>
        <div
          v-if="catalog.pool.projection_pending"
          class="banner banner-warning"
          style="margin-bottom: 12px; justify-content: space-between; align-items: center;"
          data-testid="inbounds-projection-pending-banner"
        >
          <div style="min-width: 0;">
            <div style="font-weight: 600; color: var(--warning);">套餐节点映射待恢复</div>
            <div style="font-size: 12.5px; color: var(--text-secondary); margin-top: 2px; overflow-wrap: anywhere;">
              {{ catalog.pool.projection_error || '最近一次更新未能同步写回全部套餐的节点快照，订阅、成员面板与探测仍按最新目录实时解析不受影响，后台将自动重试恢复。' }}
            </div>
          </div>
          <button type="button" class="btn btn-sm" :disabled="loading" @click="loadAll(true)">刷新状态</button>
        </div>

        <div class="table-wrap inbounds-table-wrap">
          <table class="table inbounds-table">
            <thead>
              <tr>
                <th>ID</th>
                <th>入站 / 节点名</th>
                <th>Portal 节点对接</th>
                <th>启用</th>
                <th>操作</th>
                <th>监听端口</th>
                <th>协议</th>
                <th>客户端</th>
                <th>流量</th>
                <th>到期时间</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="row in filteredRows"
                :key="row.inbound.id"
                class="inbound-row"
                :class="{ 'is-expanded': Boolean(expandedInboundRows[row.inbound.id]) }"
                :data-inbound-row="row.inbound.id"
              >
                <td class="mono col-id">{{ row.inbound.id }}</td>
                <td class="col-name">
                  <div class="inbound-name-head">
                    <strong class="inbound-name-title">{{ row.catalog?.name || row.inbound.remark || row.inbound.tag || `入站 #${row.inbound.id}` }}</strong>
                    <span class="mono mobile-inbound-id">#{{ row.inbound.id }}</span>
                  </div>
                  <div
                    v-if="row.catalog?.name && row.inbound.remark && row.catalog.name !== row.inbound.remark"
                    class="form-hint inbound-remark-sub"
                  >
                    3x-ui：{{ row.inbound.remark }}
                  </div>
                </td>
                <td class="col-status">
                  <div class="node-catalog-cell">
                    <div class="node-catalog-badges">
                      <span class="badge" :class="nodeModeBadgeClass(row.catalog?.mode || 'unconfigured')">
                        {{ nodeModeLabel(row.catalog?.mode || 'unconfigured') }}
                      </span>
                      <span
                        v-if="row.catalog?.ready && row.inbound.enable"
                        class="badge badge-success"
                      >
                        可选 · {{ row.catalog.node_count }} 入口
                      </span>
                      <span v-else class="badge badge-warning">
                        不可选
                      </span>
                    </div>
                    <div
                      v-if="row.catalog && row.catalog.mode !== 'unconfigured'"
                      class="mono node-catalog-endpoint"
                    >
                      <template v-if="row.catalog.mode === 'cf_pool'">
                        {{ row.catalog.host || '未填业务域名' }}:{{ row.catalog.port || 443 }} · 池 {{ catalog.pool.addresses.length }}
                      </template>
                      <template v-else>
                        {{ row.catalog.host || '未填地址' }}:{{ row.catalog.port || row.inbound.port }}
                      </template>
                    </div>
                    <div
                      v-if="row.unavailableReason"
                      class="node-catalog-reason"
                    >
                      {{ row.unavailableReason }}
                    </div>
                  </div>
                </td>
                <td class="col-enable">
                  <button
                    type="button"
                    role="switch"
                    class="ant-switch"
                    :class="{ 'is-checked': row.inbound.enable }"
                    :aria-checked="row.inbound.enable"
                    :title="row.inbound.enable ? '点击停用入站' : '点击启用入站'"
                    :disabled="busyMap[`enable-${row.inbound.id}`]"
                    @click="onToggleEnable(row.inbound)"
                  >
                    <span class="ant-switch-handle" />
                  </button>
                </td>
                <td class="col-actions">
                  <div class="inbound-row-actions">
                    <button
                      type="button"
                      class="btn btn-sm"
                      :class="row.catalog?.ready ? '' : 'btn-outline-primary'"
                      :data-testid="`btn-config-node-${row.inbound.id}`"
                      @click="openNodeConfig(row.inbound)"
                    >
                      {{ row.catalog && row.catalog.mode !== 'unconfigured' ? '节点配置' : '对接节点' }}
                    </button>
                    <button
                      type="button"
                      class="icon-action-btn"
                      title="编辑 3x-ui 入站"
                      aria-label="编辑 3x-ui 入站"
                      @click="openEdit(row.inbound)"
                    >
                      <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                        <path d="M12 20h9" />
                        <path d="M16.5 3.5a2.121 2.121 0 0 1 3 3L7 19l-4 1 1-4L16.5 3.5z" />
                      </svg>
                    </button>
                    <button
                      type="button"
                      class="icon-action-btn"
                      title="重置入站流量"
                      aria-label="重置入站流量"
                      :disabled="busyMap[`reset-${row.inbound.id}`]"
                      @click="onResetTraffic(row.inbound)"
                    >
                      <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                        <polyline points="1 4 1 10 7 10" />
                        <path d="M3.51 15a9 9 0 1 0 2.13-9.36L1 10" />
                      </svg>
                    </button>
                    <button
                      type="button"
                      class="icon-action-btn is-danger"
                      title="删除入站"
                      aria-label="删除入站"
                      @click="openDeleteModal(row.inbound)"
                    >
                      <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                        <polyline points="3 6 5 6 21 6" />
                        <path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6" />
                        <path d="M10 11v6" />
                        <path d="M14 11v6" />
                        <path d="M9 6V4a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2" />
                      </svg>
                    </button>
                    <button
                      type="button"
                      class="btn btn-sm mobile-expand-btn"
                      :aria-expanded="Boolean(expandedInboundRows[row.inbound.id])"
                      :data-testid="`btn-inbound-details-${row.inbound.id}`"
                      @click="toggleInboundRowDetails(row.inbound.id)"
                    >
                      {{ expandedInboundRows[row.inbound.id] ? '收起' : '详情' }}
                    </button>
                  </div>
                </td>
                <td class="mono col-low-freq" data-label="监听端口">
                  <div>
                    {{ row.inbound.port }}
                    <span v-if="row.inbound.listen" style="font-size: 11px; color: var(--text-muted);">({{ row.inbound.listen }})</span>
                  </div>
                </td>
                <td class="col-low-freq" data-label="协议">
                  <div style="display: inline-flex; align-items: center; gap: 4px; flex-wrap: wrap;">
                    <span class="badge badge-purple">{{ row.inbound.protocol }}</span>
                    <span class="badge badge-success">{{ (row.inbound.network || 'tcp').toUpperCase() }}</span>
                    <span v-if="row.inbound.security && row.inbound.security !== 'none'" class="badge badge-info">{{ row.inbound.security.toUpperCase() }}</span>
                  </div>
                </td>
                <td class="col-low-freq" data-label="客户端">
                  <span style="display: inline-flex; align-items: center; gap: 4px; color: var(--text-secondary);">
                    <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                      <path d="M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2" />
                      <circle cx="9" cy="7" r="4" />
                      <path d="M23 21v-2a4 4 0 0 0-3-3.87" />
                      <path d="M16 3.13a4 4 0 0 1 0 7.75" />
                    </svg>
                    <span class="mono">{{ row.inbound.client_count }}</span>
                  </span>
                </td>
                <td class="col-low-freq" data-label="流量">
                  <span class="badge badge-purple mono">
                    {{ formatBytes((row.inbound.up || 0) + (row.inbound.down || 0)) }} /
                    {{ row.inbound.total && row.inbound.total > 0 ? formatBytes(row.inbound.total) : '∞' }}
                  </span>
                </td>
                <td class="col-low-freq" data-label="到期时间">
                  <span class="badge badge-purple mono">
                    {{ formatExpiryMs(row.inbound.expiry_time) }}
                  </span>
                </td>
              </tr>
              <tr v-if="!loading && filteredRows.length === 0" class="inbound-empty-row">
                <td colspan="10" style="text-align: center; color: var(--text-muted);">
                  {{ inbounds.length === 0 ? '暂无入站，请点击左上角「+ 添加入站」。' : '没有匹配的入站记录。' }}
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </section>

    <!-- =========================================================
         Tab 2：CF 地址池（无三网排名、无虚假测速，仅 Portal 配置）
         ========================================================= -->
    <section
      id="inbounds-panel-pool"
      role="tabpanel"
      aria-labelledby="inbounds-tab-pool"
      :hidden="activeTab !== 'pool'"
      v-show="activeTab === 'pool'"
      data-testid="inbounds-panel-pool"
    >
      <!-- 顶部状态与保存条 -->
      <div class="status-bar-card">
        <div class="status-bar-left">
          <strong style="font-size: 14px;">共享 CF 地址池</strong>
          <span class="badge badge-purple mono">{{ poolDraft.addresses.length }} 个地址</span>
          <span
            v-if="poolOriginCounts.source > 0 || poolOriginCounts.manual > 0"
            class="badge badge-muted mono"
            data-testid="pool-origin-summary"
          >
            手动 {{ poolOriginCounts.manual }} · 来源 {{ poolOriginCounts.source }}
          </span>
          <span class="badge badge-info">
            {{ catalog.pool.ref_count }} 条入站引用
          </span>
          <span v-if="isPoolDirty" class="badge badge-warning">未保存更改</span>
          <span v-if="catalog.pool.last_success_at" class="status-bar-meta">
            上次更新：{{ formatDate(catalog.pool.last_success_at) }}
          </span>
          <span v-else class="status-bar-meta">
            尚未从来源拉取
          </span>
        </div>
        <div class="status-bar-actions">
          <button
            type="button"
            class="btn btn-sm"
            :disabled="poolMutationLocked || (!poolDraft.source_url.trim() && !catalog.pool.source_url.trim())"
            :title="!poolDraft.source_url.trim() && !catalog.pool.source_url.trim() ? '请先填写并保存可信来源 URL' : '按服务端已保存来源手动拉取（不会自动保存本地草稿）'"
            data-testid="btn-pool-refresh"
            @click="onRefreshPool"
          >
            {{ poolRefreshing ? '拉取中...' : '手动刷新来源' }}
          </button>
          <button
            type="button"
            class="btn btn-primary btn-sm"
            :disabled="poolMutationLocked"
            data-testid="btn-pool-save"
            @click="onSavePool"
          >
            {{ poolSaving ? '保存中...' : '保存地址池' }}
          </button>
        </div>
      </div>

      <div class="portal-scope-note" style="margin-bottom: 12px;">
        仅保存连接地址（优选 IP / 域名），业务域名由各入站独立配置；不会自动修改 Cloudflare DNS 或 Nginx。
      </div>

      <!-- 草稿/未应用输入显式操作提示（绝不隐式 PUT 覆盖） -->
      <div
        v-if="poolGuardNotice"
        class="banner banner-warning pool-guard-banner"
        style="margin-bottom: 12px;"
        data-testid="pool-guard-banner"
      >
        <span class="banner-icon banner-icon-warning" aria-hidden="true">!</span>
        <div class="pool-guard-body">
          <div style="font-weight: 600; color: var(--warning);">请先确认本地未保存内容</div>
          <div style="font-size: 12.5px; color: var(--text-secondary); margin-top: 2px;">
            {{ poolGuardNotice }}
          </div>
          <div class="btn-group" style="margin-top: 8px;">
            <button
              v-if="hasUnappliedPoolBatchInput"
              type="button"
              class="btn btn-sm"
              :disabled="poolMutationLocked"
              data-testid="btn-pool-clear-unapplied"
              @click="onClearUnappliedPoolInputs"
            >
              清空未应用输入
            </button>
            <button
              v-if="hasPoolDraftChanges"
              type="button"
              class="btn btn-sm"
              :disabled="poolMutationLocked"
              data-testid="btn-pool-discard-draft"
              @click="onDiscardPoolDraft"
            >
              放弃未保存修改
            </button>
          </div>
        </div>
      </div>

      <!-- 切源 409 冲突提示 -->
      <div
        v-if="poolConflictNotice"
        class="banner banner-warning"
        style="margin-bottom: 12px;"
        data-testid="pool-conflict-banner"
      >
        <span class="banner-icon banner-icon-warning" aria-hidden="true">!</span>
        <div style="min-width: 0; flex: 1;">
          <div style="font-weight: 600; color: var(--warning);">来源已切换，旧来源刷新结果已忽略</div>
          <div style="font-size: 12.5px; color: var(--text-secondary); margin-top: 2px; overflow-wrap: anywhere;">
            {{ poolConflictNotice }}
          </div>
        </div>
        <button type="button" class="btn btn-sm" :disabled="poolMutationLocked" @click="poolConflictNotice = ''">知道了</button>
      </div>

      <!-- 套餐投影待恢复状态提示 -->
      <div
        v-if="catalog.pool.projection_pending"
        class="banner banner-warning"
        style="margin-bottom: 12px;"
        data-testid="pool-projection-pending-banner"
      >
        <span class="banner-icon banner-icon-warning" aria-hidden="true">!</span>
        <div style="min-width: 0; flex: 1;">
          <div style="font-weight: 600; color: var(--warning);">部分套餐的节点映射投影待恢复</div>
          <div style="font-size: 12.5px; color: var(--text-secondary); margin-top: 2px; overflow-wrap: anywhere;">
            {{ catalog.pool.projection_error || '最近一次更新未能写回全部套餐的节点绑定快照；订阅、成员面板和探测仍按当前地址池实时解析不受影响，后台会自动重试恢复。' }}
          </div>
        </div>
        <button type="button" class="btn btn-sm" :disabled="poolMutationLocked" @click="loadCatalog(true, false)">刷新状态</button>
      </div>

      <!-- 失败保留提示 -->
      <div
        v-if="poolLastError"
        class="banner banner-warning"
        style="margin-bottom: 12px;"
        data-testid="pool-last-error-banner"
      >
        <span class="banner-icon banner-icon-warning" aria-hidden="true">!</span>
        <div style="min-width: 0;">
          <div style="font-weight: 600; color: var(--warning);">上次拉取失败，已保留当前有效地址列表</div>
          <div style="font-size: 12.5px; color: var(--text-secondary); margin-top: 2px; overflow-wrap: anywhere;">
            {{ poolLastError }}
          </div>
        </div>
      </div>

      <div
        v-if="showPoolActionErrorBanner"
        class="banner banner-danger"
        style="margin-bottom: 12px;"
        data-testid="pool-action-error-banner"
      >
        {{ poolActionError }}
      </div>

      <div class="grid-2 cf-pool-grid">
        <!-- 左卡：地址列表与单条/批量导入 -->
        <div class="card">
          <div class="card-header">
            <h3 class="card-title">连接地址列表</h3>
            <div class="btn-group">
              <button
                type="button"
                class="btn btn-sm"
                :disabled="poolMutationLocked || poolDraft.addresses.length < 2"
                @click="onDeduplicatePool"
              >
                整理去重
              </button>
              <button type="button" class="btn btn-sm" @click="selectTab('inbounds')">
                ← 返回入站列表
              </button>
            </div>
          </div>

          <!-- 单个添加 -->
          <div class="cf-pool-add-row">
            <input
              v-model="singleAddressInput"
              class="input mono"
              :disabled="poolMutationLocked"
              placeholder="输入单个 IP 或域名，如 198.51.100.11 或 edge-cf.example.com"
              data-testid="input-pool-single-address"
              @keydown.enter.prevent="onAddSingleAddress"
            />
            <button
              type="button"
              class="btn btn-primary"
              :disabled="poolMutationLocked || !singleAddressInput.trim()"
              data-testid="btn-pool-add-single"
              @click="onAddSingleAddress"
            >
              添加
            </button>
          </div>
          <div v-if="singleAddressError" class="form-error" style="margin-bottom: 8px;">
            {{ singleAddressError }}
          </div>

          <!-- 批量导入 -->
          <details class="sub-fallback-details cf-pool-batch-details" :open="batchImportOpen" @toggle="batchImportOpen = ($event.target as HTMLDetailsElement).open">
            <summary>批量导入地址（支持换行 / 逗号分隔，自动去重与忽略 # 注释）</summary>
            <div style="margin-top: 10px;">
              <textarea
                v-model="poolBatchText"
                class="textarea mono"
                :disabled="poolMutationLocked"
                style="min-height: 92px;"
                placeholder="198.51.100.11&#10;198.51.100.12&#10;198.51.100.13"
                data-testid="textarea-pool-batch"
              />
              <div class="cf-pool-batch-bar">
                <span class="form-hint" style="margin: 0;">
                  有效 {{ parsedPoolBatch.valid.length }} 个
                  <template v-if="parsedPoolBatch.duplicates.length > 0">
                    · 批内重复 {{ parsedPoolBatch.duplicates.length }} 个
                  </template>
                  <template v-if="parsedPoolBatch.invalid.length > 0">
                    · 无效 {{ parsedPoolBatch.invalid.length }} 个
                  </template>
                </span>
                <div class="btn-group">
                  <button
                    v-if="poolBatchText.trim()"
                    type="button"
                    class="btn btn-sm"
                    :disabled="poolMutationLocked"
                    @click="poolBatchText = ''"
                  >
                    清空输入
                  </button>
                  <button
                    type="button"
                    class="btn btn-primary btn-sm"
                    :disabled="poolMutationLocked || parsedPoolBatch.valid.length === 0"
                    data-testid="btn-pool-batch-apply"
                    @click="onApplyPoolBatch"
                  >
                    导入 {{ parsedPoolBatch.valid.length }} 个地址
                  </button>
                </div>
              </div>
              <div v-if="parsedPoolBatch.invalid.length > 0" class="rules-feedback-list is-error">
                <div v-for="(item, idx) in parsedPoolBatch.invalid.slice(0, 5)" :key="idx">
                  <span class="mono">{{ item.raw }}</span>：{{ item.reason }}
                </div>
                <div v-if="parsedPoolBatch.invalid.length > 5">
                  其余 {{ parsedPoolBatch.invalid.length - 5 }} 条格式无效已略去
                </div>
              </div>
            </div>
          </details>

          <div
            v-if="poolDraft.addresses.length === 0 && catalog.pool.ref_count > 0"
            class="banner banner-danger"
            style="margin: 12px 0 8px;"
          >
            当前仍有 {{ catalog.pool.ref_count }} 条入站引用此地址池，不能保存为空列表；请先添加地址，或在入站列表切换为「CF 业务域名」。
          </div>

          <!-- 池内筛选（地址较多时方便查找） -->
          <div v-if="poolDraft.addresses.length > 6" style="margin: 10px 0 8px;">
            <input v-model="poolFilterKeyword" class="input mono" placeholder="筛选当前池内地址..." />
          </div>

          <div class="cf-pool-address-list" data-testid="pool-address-list">
            <div
              v-for="item in filteredPoolAddresses"
              :key="item.address"
              class="cf-pool-address-row"
              :data-pool-address="item.address"
              :data-pool-origin="item.origin"
            >
              <span class="cf-pool-index mono">#{{ String(item.index + 1).padStart(2, '0') }}</span>
              <span class="cf-pool-value mono">{{ item.address }}</span>
              <span
                class="badge"
                :class="item.origin === 'source' ? 'badge-purple' : 'badge-info'"
                :title="item.origin === 'source' ? '来自可信 HTTPS 来源拉取，下次拉取成功将随来源更新' : '手工维护项，来源拉取失败或切换来源时均会保留'"
              >
                {{ item.origin === 'source' ? '来源' : '手动' }}
              </span>
              <span class="badge badge-muted">{{ classifyAddressKind(item.address) }}</span>
              <button
                type="button"
                class="btn btn-soft-danger btn-sm"
                :disabled="poolMutationLocked"
                :aria-label="`移除地址 ${item.address}`"
                @click="onRemovePoolAddress(item.index)"
              >
                删除
              </button>
            </div>
            <div v-if="poolDraft.addresses.length === 0" class="cf-pool-empty">
              暂无 CF 连接地址，可在上方单个添加、批量导入，或配置可信来源后手动拉取。
            </div>
            <div v-else-if="filteredPoolAddresses.length === 0" class="cf-pool-empty">
              没有匹配的池内地址。
            </div>
          </div>
        </div>

        <!-- 右卡：可信来源自动拉取 + 引用影响 -->
        <div style="display: flex; flex-direction: column; gap: 12px;">
          <div class="card">
            <div class="card-header">
              <h3 class="card-title">可信来源自动拉取（可选）</h3>
            </div>
            <fieldset :disabled="poolMutationLocked" class="panel-form-fieldset">
              <div class="form-group">
                <label class="form-label" for="cf-pool-source-url">可信来源 URL</label>
                <input
                  id="cf-pool-source-url"
                  v-model="poolDraft.source_url"
                  class="input mono"
                  placeholder="https://example.com/cf-addresses.txt"
                  data-testid="input-pool-source-url"
                />
                <div class="form-hint">
                  留空则仅手工维护。仅支持可信 HTTPS 纯文本列表（每行一个 IP 或域名），自动拦截内网/官方全网段；手动项始终保留，来源拉取失败时保留上次可用结果。
                </div>
              </div>

              <div class="grid-2" style="align-items: end;">
                <div class="form-group" style="display: flex; align-items: center; gap: 10px; margin-bottom: 4px; min-height: 32px;">
                  <button
                    type="button"
                    role="switch"
                    class="ant-switch"
                    :class="{ 'is-checked': poolDraft.auto_refresh }"
                    :aria-checked="poolDraft.auto_refresh"
                    data-testid="switch-pool-auto-refresh"
                    @click="poolDraft.auto_refresh = !poolDraft.auto_refresh"
                  >
                    <span class="ant-switch-handle" />
                  </button>
                  <span style="font-size: 13px; color: var(--text-secondary);">
                    {{ poolDraft.auto_refresh ? '已启用定时自动拉取' : '仅手动维护与刷新' }}
                  </span>
                </div>

                <div class="form-group" style="margin-bottom: 4px;">
                  <label class="form-label" for="cf-pool-interval">拉取间隔（小时，1–168）</label>
                  <input
                    id="cf-pool-interval"
                    v-model.number="poolDraft.interval_hours"
                    type="number"
                    min="1"
                    max="168"
                    step="1"
                    class="input mono"
                    data-testid="input-pool-interval"
                  />
                </div>
              </div>
            </fieldset>
          </div>

          <div class="card">
            <div class="card-header">
              <h3 class="card-title">引用此地址池的入站</h3>
              <span class="badge badge-info">{{ poolReferencedNodes.length }} 条</span>
            </div>

            <div v-if="poolReferencedNodes.length === 0" style="font-size: 13px; color: var(--text-muted);">
              暂无入站引用此地址池。可在「入站列表」中为 WS / gRPC / XHTTP 入站选择「CF 地址池」模式。
            </div>
            <div v-else class="cf-pool-ref-list">
              <div
                v-for="node in poolReferencedNodes"
                :key="node.inbound_id"
                class="cf-pool-ref-item"
              >
                <div>
                  <strong>#{{ node.inbound_id }} {{ node.name || `入站 #${node.inbound_id}` }}</strong>
                  <div class="form-hint mono" style="margin: 0;">
                    业务域名：{{ node.host || '未填' }}:{{ node.port || 443 }}
                  </div>
                </div>
                <span class="badge" :class="poolDraft.addresses.length > 0 ? 'badge-success' : 'badge-warning'">
                  预计 {{ poolDraft.addresses.length }} 个节点
                </span>
              </div>
            </div>

            <div class="form-hint" style="margin-top: 10px;">
              每条引用此池的入站会按当前地址列表展开对应数量的订阅节点；直连入站与单业务域名入站不受影响。
            </div>

            <div style="margin-top: 10px;">
              <router-link to="/admin/plans" class="text-action-btn">前往套餐管理查看节点数量 →</router-link>
            </div>
          </div>
        </div>
      </div>
    </section>

    <!-- =========================================================
         弹窗 1：新建 / 编辑 3x-ui 入站（含常用模板与低频字段折叠）
         ========================================================= -->
    <PanelModal
      :visible="formModal.visible"
      :title="formModal.editingId ? `编辑 3x-ui 入站 #${formModal.editingId}` : '添加入站'"
      :dirty="isFormDirty"
      :busy="saving"
      :saved-message="formModal.savedMessage"
      box-class="wide"
      test-id="admin-inbound-form-modal"
      @close="closeFormModal"
    >
      <div
        v-if="formModal.editingId"
        style="margin-bottom: 12px; padding: 8px 12px; border-radius: 6px; background: var(--primary-soft); color: var(--primary); font-size: 12.5px;"
      >
        提示：保存编辑时后端会自动保留该入站下现有的全部成员客户端，不会影响团队成员已有节点。
      </div>

      <!-- 常用模板选择（新建模式） -->
      <div v-if="!formModal.editingId" class="inbound-template-section">
        <div class="form-label" style="margin-bottom: 6px;">选择常用模板（切换模板会自动清理不相关协议残留字段）</div>
        <div class="inbound-template-grid">
          <button
            v-for="tpl in INBOUND_TEMPLATES"
            :key="tpl.key"
            type="button"
            class="inbound-template-btn"
            :class="{ active: activeTemplate === tpl.key }"
            :disabled="saving || formModal.createdWithoutId"
            :data-template-key="tpl.key"
            @click="applyInboundTemplate(tpl.key)"
          >
            <div class="inbound-template-head">
              <strong>{{ tpl.label }}</strong>
              <span class="badge" :class="tpl.badge === '直连' ? 'badge-success' : tpl.badge === 'CF' ? 'badge-purple' : 'badge-muted'">
                {{ tpl.badge }}
              </span>
            </div>
            <div class="inbound-template-desc">{{ tpl.description }}</div>
          </button>
        </div>
      </div>

      <div v-if="formModal.errorMessage" class="banner banner-danger" style="margin-bottom: 12px;">
        {{ formModal.errorMessage }}
      </div>

      <form @submit.prevent="onSubmitForm">
        <fieldset :disabled="saving || formModal.createdWithoutId" class="panel-form-fieldset">
          <!-- 基本配置 -->
          <div class="grid-3">
            <div class="form-group">
              <label class="form-label">备注 / 节点名称</label>
              <input v-model="draft.remark" class="input" placeholder="例如：美国 REALITY 或 美国 WS-CF" />
            </div>

            <div class="form-group">
              <label class="form-label">入站监听端口</label>
              <div style="display: flex; gap: 6px;">
                <input v-model.number="draft.port" type="number" min="1" max="65535" required class="input mono" />
                <button type="button" class="btn btn-sm" style="height: 32px;" @click="randomizePort">随机</button>
              </div>
            </div>

            <div class="form-group" style="display: flex; align-items: flex-end; gap: 10px; padding-bottom: 6px;">
              <button
                type="button"
                role="switch"
                class="ant-switch"
                :class="{ 'is-checked': draft.enable }"
                :aria-checked="draft.enable"
                @click="draft.enable = !draft.enable"
              >
                <span class="ant-switch-handle" />
              </button>
              <span style="font-size: 13px; color: var(--text-secondary);">
                {{ draft.enable ? '启用该入站' : '暂不启用' }}
              </span>
            </div>
          </div>

          <!-- 协议 / 传输 / 安全 -->
          <div class="grid-3">
            <div class="form-group">
              <label class="form-label">协议</label>
              <select v-model="draft.protocol" class="select" @change="onInboundProtocolChange">
                <option value="vless">vless</option>
                <option value="vmess">vmess</option>
                <option value="trojan">trojan</option>
                <option value="shadowsocks">shadowsocks</option>
              </select>
            </div>

            <div class="form-group">
              <label class="form-label">传输方式</label>
              <select v-model="draft.network" class="select" @change="onInboundNetworkChange">
                <option value="ws">WS (WebSocket)</option>
                <option value="grpc">gRPC</option>
                <option value="xhttp">XHTTP (SplitHTTP)</option>
                <option value="tcp">TCP (RAW)</option>
              </select>
            </div>

            <div class="form-group">
              <label class="form-label">传输安全</label>
              <select v-model="draft.security" class="select" @change="onInboundSecurityChange">
                <option value="none">无（前置反代 TLS 时推荐）</option>
                <option value="tls">TLS</option>
                <option value="reality">REALITY</option>
              </select>
            </div>
          </div>

          <!-- Shadowsocks 专属参数 -->
          <div
            v-if="draft.protocol === 'shadowsocks'"
            style="border-top: 1px solid var(--border-subtle); padding-top: 12px; margin-top: 4px;"
          >
            <div class="grid-2">
              <div class="form-group">
                <label class="form-label">Shadowsocks 加密方式</label>
                <select v-model="draft.ss_method" class="select mono">
                  <option value="aes-256-gcm">aes-256-gcm</option>
                  <option value="aes-128-gcm">aes-128-gcm</option>
                  <option value="chacha20-ietf-poly1305">chacha20-ietf-poly1305</option>
                  <option value="2022-blake3-aes-128-gcm">2022-blake3-aes-128-gcm</option>
                  <option value="2022-blake3-aes-256-gcm">2022-blake3-aes-256-gcm</option>
                </select>
              </div>
              <div class="form-group">
                <label class="form-label">Shadowsocks 服务端密码</label>
                <input v-model="draft.ss_password" class="input mono" placeholder="留空或填写主密码" />
              </div>
            </div>
          </div>

          <!-- 核心传输参数（仅展示当前传输方式必需项） -->
          <div
            v-if="draft.network !== 'tcp'"
            style="border-top: 1px solid var(--border-subtle); padding-top: 12px; margin-top: 4px;"
          >
            <div v-if="draft.network === 'ws'" class="form-group">
              <label class="form-label">WebSocket Path</label>
              <input v-model="draft.ws_path" class="input mono" placeholder="/ws" />
            </div>

            <div v-else-if="draft.network === 'grpc'" class="form-group">
              <label class="form-label">gRPC ServiceName</label>
              <input v-model="draft.grpc_service_name" class="input mono" placeholder="例如：grpc-service" />
            </div>

            <div v-else-if="draft.network === 'xhttp'" class="form-group">
              <label class="form-label">XHTTP Path</label>
              <input v-model="draft.xhttp_path" class="input mono" placeholder="/xhttp" />
            </div>
          </div>

          <!-- 核心安全参数（仅展示当前安全类型必需项） -->
          <div
            v-if="draft.security !== 'none'"
            style="border-top: 1px solid var(--border-subtle); padding-top: 12px; margin-top: 4px;"
          >
            <div v-if="draft.security === 'tls'" class="form-group">
              <label class="form-label">TLS SNI 域名</label>
              <input v-model="draft.sni" class="input mono" placeholder="node.example.com" />
            </div>

            <div v-else-if="draft.security === 'reality'">
              <div class="grid-2">
                <div class="form-group">
                  <label class="form-label">REALITY Dest（目标站:端口）</label>
                  <input v-model="draft.reality_dest" class="input mono" placeholder="www.cloudflare.com:443" />
                </div>
                <div class="form-group">
                  <label class="form-label">ServerNames（逗号分隔）</label>
                  <input v-model="draft.reality_server_names_text" class="input mono" placeholder="www.cloudflare.com" />
                </div>
              </div>
              <div class="grid-2">
                <div class="form-group">
                  <label class="form-label">REALITY PrivateKey</label>
                  <input v-model="draft.reality_private_key" class="input mono" placeholder="X25519 Private Key" />
                </div>
                <div class="form-group">
                  <label class="form-label">ShortIDs（逗号分隔）</label>
                  <input v-model="draft.reality_short_ids_text" class="input mono" placeholder="例如：abcd1234" />
                </div>
              </div>
            </div>
          </div>

          <!-- 新建时同步配置 Portal 节点对接（可选） -->
          <div
            v-if="!formModal.editingId"
            class="inbound-create-sync-box"
          >
            <div class="inbound-create-sync-head">
              <strong>创建后同步 Portal 节点配置</strong>
              <span class="form-hint" style="margin: 0;">仅保存在 Portal，不会修改 DNS / Nginx</span>
            </div>

            <div class="grid-3">
              <div class="form-group" style="margin-bottom: 6px;">
                <label class="form-label">对外接入模式</label>
                <select v-model="draft.sync_mode" class="select" @change="onCreateSyncModeChange">
                  <option value="unconfigured">暂不配置（稍后在列表中对接）</option>
                  <option value="direct">直连（VPS 公网 IP / 域名）</option>
                  <option value="cf_pool" :disabled="!createCanUseCF">
                    CF 地址池（当前 {{ catalog.pool.addresses.length }} 个）{{ createCanUseCF ? '' : ' · 不适用' }}
                  </option>
                  <option value="cf_domain" :disabled="!createCanUseCF">
                    CF 业务域名{{ createCanUseCF ? '' : ' · 不适用' }}
                  </option>
                </select>
              </div>

              <div v-if="draft.sync_mode !== 'unconfigured'" class="form-group" style="margin-bottom: 6px;">
                <label class="form-label">
                  {{ draft.sync_mode === 'direct' ? '对外直连地址' : 'CF 业务域名' }}
                </label>
                <input
                  v-model="draft.sync_host"
                  class="input mono"
                  :placeholder="draft.sync_mode === 'direct' ? '例如：203.0.113.10 或 direct.example.com' : '例如：edge.example.com'"
                />
              </div>

              <div v-if="draft.sync_mode !== 'unconfigured'" class="form-group" style="margin-bottom: 6px;">
                <label class="form-label">对外端口</label>
                <input
                  v-model.number="draft.sync_port"
                  type="number"
                  min="1"
                  max="65535"
                  class="input mono"
                  :placeholder="draft.sync_mode === 'direct' ? '以实际对外端口为准' : '443'"
                />
              </div>
            </div>

            <div v-if="draft.sync_mode === 'direct'" class="form-hint" style="margin: 0;">
              直连端口请按服务器实际开放端口填写；REALITY 模式自动保持 TLS 覆盖为「跟随入站」。
            </div>
            <div v-else-if="draft.sync_mode === 'cf_pool' && catalog.pool.addresses.length === 0" class="form-error">
              当前 CF 地址池为空；创建后请前往「CF 地址池」添加地址，该节点才会变为套餐可选。
            </div>
          </div>

          <!-- 低频技术字段（默认折叠，需要补值或微调时展开） -->
          <details class="sub-fallback-details" style="margin-top: 10px;" :open="inboundAdvancedOpen" @toggle="inboundAdvancedOpen = ($event.target as HTMLDetailsElement).open">
            <summary>低频技术字段与高级 JSON 覆盖（可选，默认跟随模板自动设置）</summary>
            <div style="margin-top: 10px;">
              <div class="grid-2">
                <div class="form-group">
                  <label class="form-label">监听地址（listen）</label>
                  <input v-model="draft.listen" class="input mono" placeholder="留空监听全部，前置反代推荐 127.0.0.1" />
                </div>
                <div class="form-group">
                  <label class="form-label">入站总流量上限 GB（0 表示不限）</label>
                  <input v-model.number="draft.total_gb" type="number" min="0" step="0.5" class="input" />
                </div>
              </div>

              <div v-if="draft.network === 'ws'" class="form-group">
                <label class="form-label">WebSocket Host（可选）</label>
                <input v-model="draft.ws_host" class="input mono" placeholder="ws.example.com" />
              </div>

              <div v-if="draft.network === 'xhttp'" class="grid-2">
                <div class="form-group">
                  <label class="form-label">XHTTP Host（可选）</label>
                  <input v-model="draft.xhttp_host" class="input mono" placeholder="cdn.example.com" />
                </div>
                <div class="form-group">
                  <label class="form-label">XHTTP Mode</label>
                  <select v-model="draft.xhttp_mode" class="select mono">
                    <option value="auto">auto</option>
                    <option value="packet-up">packet-up</option>
                    <option value="stream-up">stream-up</option>
                    <option value="stream-one">stream-one</option>
                  </select>
                </div>
              </div>

              <div v-if="draft.security === 'tls'" class="grid-2">
                <div class="form-group">
                  <label class="form-label">公钥证书路径（Cert File）</label>
                  <input v-model="draft.cert_file" class="input mono" placeholder="/root/cert/fullchain.pem" />
                </div>
                <div class="form-group">
                  <label class="form-label">私钥文件路径（Key File）</label>
                  <input v-model="draft.key_file" class="input mono" placeholder="/root/cert/privkey.pem" />
                </div>
              </div>

              <div v-if="draft.security === 'reality'" class="form-group">
                <label class="form-label">最小客户端版本（minClientVer，留空在 Xray 26.7+ 可能拒绝 Mihomo）</label>
                <input v-model="draft.reality_min_client_ver" class="input mono" placeholder="0.0.0" />
              </div>

              <div v-if="formModal.editingId" style="margin-bottom: 10px; display: flex; justify-content: flex-end;">
                <button type="button" class="btn btn-sm" @click="fillCurrentRawJSON">
                  填入当前原始 JSON 以便微调
                </button>
              </div>
              <div class="form-group">
                <label class="form-label">streamSettings JSON 覆盖</label>
                <textarea
                  v-model="draft.raw_stream_settings"
                  class="textarea mono"
                  style="min-height: 76px;"
                  placeholder="留空则按上方传输/安全表单生成"
                />
              </div>
              <div class="form-group">
                <label class="form-label">settings JSON 覆盖（编辑时后端仍自动保留已有 clients）</label>
                <textarea
                  v-model="draft.raw_settings"
                  class="textarea mono"
                  style="min-height: 72px;"
                  placeholder="留空则按协议自动生成"
                />
              </div>
              <div class="form-group" style="margin-bottom: 0;">
                <label class="form-label">sniffing JSON 覆盖</label>
                <textarea
                  v-model="draft.raw_sniffing"
                  class="textarea mono"
                  style="min-height: 60px;"
                  placeholder="留空使用默认流量探测配置"
                />
              </div>
            </div>
          </details>

          <div class="btn-group" style="justify-content: flex-end; margin-top: 16px;">
            <button class="btn btn-primary" :disabled="saving || formModal.createdWithoutId">
              {{
                saving
                  ? '保存中...'
                  : formModal.createdWithoutId
                    ? '已创建（请关闭后重新进入编辑）'
                    : formModal.editingId
                      ? '保存修改'
                      : '确认创建'
              }}
            </button>
          </div>
        </fieldset>
      </form>
    </PanelModal>

    <!-- =========================================================
         弹窗 2：Portal 节点对接配置（PUT /api/admin/node-catalog/{id}）
         ========================================================= -->
    <PanelModal
      :visible="nodeConfigModal.visible"
      :title="nodeConfigModal.inbound ? `节点对接配置 · 入站 #${nodeConfigModal.inbound.id}` : '节点对接配置'"
      :dirty="isNodeConfigDirty"
      :busy="nodeConfigModal.saving"
      :saved-message="nodeConfigModal.savedMessage"
      box-class="wide"
      test-id="admin-node-config-modal"
      @close="closeNodeConfigModal"
    >
      <template v-if="nodeConfigModal.inbound">
        <div class="node-config-summary">
          <div class="node-config-summary-tags">
            <span class="badge badge-purple">{{ nodeConfigModal.inbound.protocol }}</span>
            <span class="badge badge-success">{{ (nodeConfigModal.inbound.network || 'tcp').toUpperCase() }}</span>
            <span v-if="nodeConfigModal.inbound.security && nodeConfigModal.inbound.security !== 'none'" class="badge badge-info">
              {{ nodeConfigModal.inbound.security.toUpperCase() }}
            </span>
            <span class="badge" :class="nodeConfigModal.inbound.enable ? 'badge-success' : 'badge-warning'">
              {{ nodeConfigModal.inbound.enable ? '已启用' : '已停用' }}
            </span>
            <span class="mono" style="font-size: 12px; color: var(--text-muted);">
              监听 {{ nodeConfigModal.inbound.listen || '*' }}:{{ nodeConfigModal.inbound.port }}
            </span>
          </div>
          <div class="node-config-count-preview">
            预计展开 <strong>{{ nodeConfigPreviewCount }}</strong> 个订阅节点
          </div>
        </div>

        <div class="portal-scope-note" style="margin-bottom: 12px;">
          仅保存 Portal 对外入口与订阅映射，不会自动修改 Cloudflare DNS 或 Nginx 配置。
        </div>

        <div v-if="!nodeConfigCanUseCF" class="banner banner-warning" style="margin-bottom: 12px;">
          <span>该入站为 REALITY 或原生 TCP 传输，不可经 Cloudflare 代理，已自动禁用 CF 模式并锁定 TLS 覆盖，防止误覆盖 REALITY 参数。</span>
        </div>

        <div v-if="nodeConfigMissingHints.length > 0" class="banner banner-warning" style="margin-bottom: 12px; flex-direction: column; gap: 4px;">
          <strong style="color: var(--warning);">需补齐或确认的项：</strong>
          <ul style="margin: 0; padding-left: 18px; font-size: 12.5px; color: var(--text-secondary);">
            <li v-for="(hint, idx) in nodeConfigMissingHints" :key="idx">{{ hint }}</li>
          </ul>
        </div>

        <div v-if="nodeConfigModal.errorMessage" class="banner banner-danger" style="margin-bottom: 12px;">
          {{ nodeConfigModal.errorMessage }}
        </div>

        <form @submit.prevent="onSaveNodeConfig">
          <fieldset :disabled="nodeConfigModal.saving" class="panel-form-fieldset">
            <div class="grid-2">
              <div class="form-group">
                <label class="form-label">节点显示名称</label>
                <input
                  v-model="nodeDraft.name"
                  class="input"
                  required
                  placeholder="例如：美国 gRPC 或 美国 REALITY"
                  data-testid="input-node-config-name"
                />
              </div>

              <div class="form-group">
                <label class="form-label">对外接入模式</label>
                <select
                  :value="nodeDraft.mode"
                  class="select"
                  data-testid="select-node-config-mode"
                  @change="onNodeConfigModeChange(($event.target as HTMLSelectElement).value as NodeCatalogMode)"
                >
                  <option value="direct">直连（独立公网地址与端口）</option>
                  <option value="cf_pool" :disabled="!nodeConfigCanUseCF">
                    CF 地址池（共享 {{ catalog.pool.addresses.length }} 个连接地址）{{ nodeConfigCanUseCF ? '' : ' · 不可用' }}
                  </option>
                  <option value="cf_domain" :disabled="!nodeConfigCanUseCF">
                    CF 业务域名（单入口 443）{{ nodeConfigCanUseCF ? '' : ' · 不可用' }}
                  </option>
                  <option value="unconfigured">未配置（暂不在套餐中可选）</option>
                </select>
              </div>
            </div>

            <div v-if="nodeDraft.mode !== 'unconfigured'" class="grid-2">
              <div class="form-group">
                <label class="form-label">
                  {{ nodeDraft.mode === 'direct' ? '对外直连地址（IP 或域名）' : 'CF 业务域名（回源 Host / SNI）' }}
                </label>
                <input
                  v-model="nodeDraft.host"
                  class="input mono"
                  :placeholder="nodeDraft.mode === 'direct' ? '例如：203.0.113.10 或 direct.example.com' : '例如：edge.example.com'"
                  data-testid="input-node-config-host"
                />
              </div>

              <div class="form-group">
                <label class="form-label">对外端口</label>
                <input
                  v-model.number="nodeDraft.port"
                  type="number"
                  min="1"
                  max="65535"
                  class="input mono"
                  data-testid="input-node-config-port"
                />
                <div class="form-hint">
                  {{ nodeDraft.mode === 'direct' ? '请确认与服务器实际对外开放端口一致' : 'Cloudflare HTTPS 反代通常为 443' }}
                </div>
              </div>
            </div>

            <!-- 低频覆盖字段（仅显示与当前协议匹配的参数，默认折叠） -->
            <details
              v-if="nodeDraft.mode !== 'unconfigured'"
              class="sub-fallback-details"
              style="margin-top: 6px;"
              :open="nodeOverridesOpen"
              @toggle="nodeOverridesOpen = ($event.target as HTMLDetailsElement).open"
            >
              <summary>高级覆盖参数（低频，留空则自动继承入站配置）</summary>
              <div style="margin-top: 10px;">
                <div class="grid-2">
                  <div class="form-group">
                    <label class="form-label">SNI 覆盖（可选）</label>
                    <input v-model="nodeDraft.sni" class="input mono" placeholder="留空自动使用业务域名或入站 SNI" />
                  </div>

                  <div v-if="!isRealityInbound(nodeConfigModal.inbound)" class="form-group">
                    <label class="form-label">TLS 覆盖</label>
                    <select v-model="nodeDraft.tls_override" class="select">
                      <option value="">跟随入站</option>
                      <option value="tls">强制开启 TLS（反代 443）</option>
                      <option value="none">关闭 TLS</option>
                    </select>
                  </div>
                  <div v-else class="form-group">
                    <label class="form-label">Flow（可选）</label>
                    <input v-model="nodeDraft.flow" class="input mono" placeholder="例如：xtls-rprx-vision" />
                  </div>
                </div>

                <div
                  v-if="nodeConfigNetwork === 'ws' || nodeConfigNetwork === 'xhttp'"
                  class="grid-2"
                >
                  <div class="form-group" style="margin-bottom: 0;">
                    <label class="form-label">{{ nodeConfigNetwork === 'xhttp' ? 'XHTTP Host 覆盖' : 'WS Host 覆盖' }}</label>
                    <input v-model="nodeDraft.ws_host" class="input mono" placeholder="留空跟随业务域名或入站配置" />
                  </div>
                  <div class="form-group" style="margin-bottom: 0;">
                    <label class="form-label">{{ nodeConfigNetwork === 'xhttp' ? 'XHTTP Path 覆盖' : 'WS Path 覆盖' }}</label>
                    <input v-model="nodeDraft.ws_path" class="input mono" placeholder="留空跟随入站 Path" />
                  </div>
                </div>

                <div v-if="nodeConfigNetwork === 'grpc'" class="grid-2">
                  <div class="form-group" style="margin-bottom: 0;">
                    <label class="form-label">gRPC ServiceName 覆盖</label>
                    <input v-model="nodeDraft.grpc_service_name" class="input mono" placeholder="留空跟随入站 ServiceName" />
                  </div>
                  <div class="form-group" style="margin-bottom: 0;">
                    <label class="form-label">gRPC User-Agent 覆盖</label>
                    <input v-model="nodeDraft.grpc_user_agent" class="input mono" placeholder="留空使用默认浏览器 UA" />
                  </div>
                </div>

                <div v-if="nodeConfigNetwork === 'tcp' && !isRealityInbound(nodeConfigModal.inbound)" class="form-group" style="margin-bottom: 0;">
                  <label class="form-label">Flow（可选）</label>
                  <input v-model="nodeDraft.flow" class="input mono" placeholder="可选" />
                </div>
              </div>
            </details>

            <div class="btn-group" style="justify-content: flex-end; margin-top: 16px;">
              <button type="submit" class="btn btn-primary" :disabled="nodeConfigModal.saving" data-testid="btn-node-config-save">
                {{ nodeConfigModal.saving ? '保存中...' : '保存节点配置' }}
              </button>
            </div>
          </fieldset>
        </form>
      </template>
    </PanelModal>

    <!-- =========================================================
         弹窗 3：删除入站二次确认 & 套餐引用保护
         ========================================================= -->
    <PanelModal
      :visible="Boolean(deleteModal.target)"
      title="确认删除入站？"
      :busy="deleteModal.busy"
      box-style="max-width: 460px;"
      test-id="admin-inbound-delete-modal"
      @close="closeDeleteModal"
    >
      <template v-if="deleteModal.target">
        <p style="margin-top: 0; color: var(--text-secondary); font-size: 13.5px;">
          即将从 3x-ui 删除入站
          <strong>#{{ deleteModal.target.id }} {{ deleteModal.target.remark || `端口 ${deleteModal.target.port}` }}</strong>
          （{{ deleteModal.target.protocol.toUpperCase() }} / 端口 {{ deleteModal.target.port }}）。此操作不可撤销。
        </p>

        <div v-if="deleteModal.boundPlans.length > 0" class="banner banner-danger" style="flex-direction: column; align-items: flex-start; gap: 6px;">
          <div>
            <strong>该入站正被以下套餐绑定：</strong>{{ deleteModal.boundPlans.join('、') }}
          </div>
          <div style="font-size: 12.5px;">
            建议先前往「套餐管理」解绑，或者直接点击下方「强制删除」同步清理这些套餐中的无效引用。
          </div>
        </div>

        <div class="btn-group" style="justify-content: flex-end; margin-top: 16px;">
          <router-link
            v-if="deleteModal.boundPlans.length > 0"
            to="/admin/plans"
            class="btn"
            @click="closeDeleteModal"
          >
            前往套餐管理解绑
          </router-link>
          <button
            v-if="deleteModal.boundPlans.length > 0"
            type="button"
            class="btn btn-danger"
            :disabled="deleteModal.busy"
            @click="onConfirmDelete(true)"
          >
            {{ deleteModal.busy ? '删除中...' : '强制删除并清理引用' }}
          </button>
          <button
            v-else
            type="button"
            class="btn btn-danger"
            :disabled="deleteModal.busy"
            @click="onConfirmDelete(false)"
          >
            {{ deleteModal.busy ? '删除中...' : '确认删除' }}
          </button>
        </div>
      </template>
    </PanelModal>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch, type ComponentPublicInstance } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import PanelModal from '../PanelModal.vue'
import { ApiError, apiDelete, apiGetCached, apiPost, apiPut, peekApiCache } from '../../api/client'
import { showToast } from '../../stores/auth'
import type {
  CFPoolConfig,
  CFPoolUpdatePayload,
  NodeCatalogItem,
  NodeCatalogMode,
  NodeCatalogResponse,
  XUIInboundSummary,
} from '../../types'
import { formatBytes, formatDate } from '../../utils/format'
import { isReliableEntityId, serializeBaseline } from '../../utils/panelCloseGuard'
import {
  INBOUNDS_TABS,
  INBOUND_TEMPLATES,
  applyNodeModeTransition,
  buildNodeConfigDraft,
  classifyAddressKind,
  classifyCFPoolAddressOrigin,
  createEmptyPoolConfig,
  deduplicateCFAddresses,
  evaluateCFPoolRefreshGuard,
  evaluateCFPoolSaveGuard,
  getInboundTemplate,
  getMissingNodeHints,
  getNextInboundsTabKeyForKeyboard,
  isRealityInbound,
  mergeCFAddresses,
  nodeModeBadgeClass,
  nodeModeLabel,
  normalizeCFPoolConfig,
  normalizeNodeCatalogResponse,
  parseCFAddresses,
  parseInboundsTab,
  previewNodeCountForMode,
  shouldShowPoolActionErrorBanner,
  supportsCFMode,
  validateAndBuildNodeCatalogPayload,
  validateCFPoolDraft,
  validateEndpointHost,
  type InboundTemplateKey,
  type InboundsTabKey,
  type NodeConfigDraft,
} from '../../utils/nodeCatalog'

const route = useRoute()
const router = useRouter()

// --- Tabs (仅「入站列表」「CF 地址池」两页) ---
const activeTab = ref<InboundsTabKey>(parseInboundsTab(route.query.tab))
const tabBtnRefs = reactive<Partial<Record<InboundsTabKey, HTMLButtonElement | null>>>({})

function setTabBtnRef(key: InboundsTabKey, el: Element | ComponentPublicInstance | null) {
  tabBtnRefs[key] = el instanceof HTMLButtonElement ? el : null
}

function selectTab(tab: InboundsTabKey) {
  if (activeTab.value === tab) return
  activeTab.value = tab
  const nextQuery = { ...route.query, tab }
  void router.replace({ query: nextQuery })
}

function onTabKeydown(e: KeyboardEvent, currentIndex: number) {
  const nextKey = getNextInboundsTabKeyForKeyboard(currentIndex, e.key)
  if (!nextKey) return
  e.preventDefault()
  selectTab(nextKey)
  void nextTick(() => {
    tabBtnRefs[nextKey]?.focus()
  })
}

watch(
  () => route.query.tab,
  (q) => {
    const parsed = parseInboundsTab(q)
    if (parsed !== activeTab.value) {
      activeTab.value = parsed
    }
  },
)

// --- Data state ---
const cachedInbounds = peekApiCache<{ inbounds: XUIInboundSummary[] }>('/api/admin/xui/inbounds')
const cachedCatalog = peekApiCache<NodeCatalogResponse>('/api/admin/node-catalog')

const loading = ref(!cachedInbounds)
const loadError = ref('')
const catalogError = ref('')
const inbounds = ref<XUIInboundSummary[]>(cachedInbounds?.inbounds || [])
const catalog = ref<NodeCatalogResponse>(
  cachedCatalog ? normalizeNodeCatalogResponse(cachedCatalog) : { nodes: [], pool: createEmptyPoolConfig() },
)

let unmounted = false
let loadSeq = 0
let inboundsLoadSeq = 0
let catalogLoadSeq = 0
const keyword = ref('')
const saving = ref(false)
const busyMap = reactive<Record<string, boolean>>({})
const expandedInboundRows = reactive<Record<number, boolean>>({})

function toggleInboundRowDetails(id: number) {
  expandedInboundRows[id] = !expandedInboundRows[id]
}

// --- CF Pool state ---
const poolDraft = reactive<CFPoolUpdatePayload>({
  addresses: [...catalog.value.pool.addresses],
  source_url: catalog.value.pool.source_url,
  auto_refresh: catalog.value.pool.auto_refresh,
  interval_hours: catalog.value.pool.interval_hours,
})
const poolCleanSnapshot = ref(serializePoolState(poolDraft))
const singleAddressInput = ref('')
const singleAddressError = ref('')
const poolBatchText = ref('')
const batchImportOpen = ref(false)
const poolFilterKeyword = ref('')
const poolSaving = ref(false)
const poolRefreshing = ref(false)
const poolActionError = ref('')
const poolGuardNotice = ref('')
const poolConflictNotice = ref('')

function serializePoolState(p: CFPoolUpdatePayload): string {
  return serializeBaseline({
    addresses: [...p.addresses],
    source_url: p.source_url,
    auto_refresh: p.auto_refresh,
    interval_hours: Number(p.interval_hours) || 6,
  })
}

const hasPoolDraftChanges = computed(
  () => serializePoolState(poolDraft) !== poolCleanSnapshot.value,
)

const hasUnappliedSingleInput = computed(() => singleAddressInput.value.trim().length > 0)
const hasUnappliedBatchInput = computed(() => poolBatchText.value.trim().length > 0)

const hasUnappliedPoolBatchInput = computed(
  () => hasUnappliedBatchInput.value || hasUnappliedSingleInput.value,
)

const isPoolDirty = computed(
  () => hasPoolDraftChanges.value || hasUnappliedPoolBatchInput.value,
)

const poolMutationLocked = computed(() => poolSaving.value || poolRefreshing.value)

const poolLastError = computed(() => catalog.value.pool.last_error || '')

const showPoolActionErrorBanner = computed(() =>
  !poolGuardNotice.value &&
  !poolConflictNotice.value &&
  shouldShowPoolActionErrorBanner(poolActionError.value, poolLastError.value),
)

const parsedPoolBatch = computed(() => parseCFAddresses(poolBatchText.value))

const filteredPoolAddresses = computed(() => {
  const kw = poolFilterKeyword.value.trim().toLowerCase()
  const manualList = catalog.value.pool.manual_addresses
  const sourceList = catalog.value.pool.source_addresses
  return poolDraft.addresses
    .map((address, index) => ({
      address,
      index,
      origin: classifyCFPoolAddressOrigin(address, manualList, sourceList),
    }))
    .filter((item) => !kw || item.address.toLowerCase().includes(kw))
})

const poolOriginCounts = computed(() => {
  const manualList = catalog.value.pool.manual_addresses
  const sourceList = catalog.value.pool.source_addresses
  let manual = 0
  let source = 0
  for (const addr of poolDraft.addresses) {
    if (classifyCFPoolAddressOrigin(addr, manualList, sourceList) === 'source') {
      source++
    } else {
      manual++
    }
  }
  return { manual, source }
})

const poolReferencedNodes = computed(() =>
  catalog.value.nodes.filter((n) => n.mode === 'cf_pool'),
)

watch(
  [() => serializePoolState(poolDraft), singleAddressInput, poolBatchText],
  () => {
    if (poolGuardNotice.value) {
      poolGuardNotice.value = ''
    }
  },
)

function syncPoolDraftFromServer(forceReset = false) {
  const incoming: CFPoolUpdatePayload = {
    addresses: [...catalog.value.pool.addresses],
    source_url: catalog.value.pool.source_url,
    auto_refresh: catalog.value.pool.auto_refresh,
    interval_hours: catalog.value.pool.interval_hours,
  }
  if (forceReset || (!isPoolDirty.value && !poolMutationLocked.value)) {
    poolDraft.addresses = incoming.addresses
    poolDraft.source_url = incoming.source_url
    poolDraft.auto_refresh = incoming.auto_refresh
    poolDraft.interval_hours = incoming.interval_hours
    poolCleanSnapshot.value = serializePoolState(poolDraft)
  }
}

function onClearUnappliedPoolInputs() {
  if (poolMutationLocked.value) return
  singleAddressInput.value = ''
  singleAddressError.value = ''
  poolBatchText.value = ''
  poolGuardNotice.value = ''
  poolActionError.value = ''
}

function onDiscardPoolDraft() {
  if (poolMutationLocked.value) return
  poolGuardNotice.value = ''
  poolActionError.value = ''
  syncPoolDraftFromServer(true)
  showToast('已放弃未保存的地址池修改', 'info')
}

function onAddSingleAddress() {
  if (poolMutationLocked.value) return
  singleAddressError.value = ''
  poolActionError.value = ''
  poolGuardNotice.value = ''
  const raw = singleAddressInput.value.trim()
  if (!raw) return
  const err = validateEndpointHost(raw)
  if (err) {
    singleAddressError.value = err
    return
  }
  const res = mergeCFAddresses(poolDraft.addresses, [raw])
  if (res.addedCount === 0) {
    singleAddressError.value = `地址「${raw}」已在地址池中`
    return
  }
  poolDraft.addresses = res.next
  singleAddressInput.value = ''
}

function onApplyPoolBatch() {
  if (poolMutationLocked.value) return
  poolActionError.value = ''
  poolGuardNotice.value = ''
  const parsed = parsedPoolBatch.value
  if (parsed.valid.length === 0) {
    showToast('没有可导入的有效地址', 'error')
    return
  }
  const res = mergeCFAddresses(poolDraft.addresses, parsed.valid)
  poolDraft.addresses = res.next
  poolBatchText.value = ''
  const msgParts = [`已导入 ${res.addedCount} 个地址`]
  if (res.duplicateCount > 0) msgParts.push(`跳过已存在 ${res.duplicateCount} 个`)
  if (parsed.invalid.length > 0) msgParts.push(`忽略无效 ${parsed.invalid.length} 个`)
  showToast(msgParts.join('，'))
}

function onRemovePoolAddress(idx: number) {
  if (poolMutationLocked.value) return
  poolActionError.value = ''
  poolGuardNotice.value = ''
  poolDraft.addresses.splice(idx, 1)
}

function onDeduplicatePool() {
  if (poolMutationLocked.value) return
  poolGuardNotice.value = ''
  const res = deduplicateCFAddresses(poolDraft.addresses)
  poolDraft.addresses = res.next
  if (res.removedCount > 0) {
    showToast(`已移除 ${res.removedCount} 个重复地址`)
  } else {
    showToast('当前地址池没有重复项', 'info')
  }
}

async function onSavePool(): Promise<boolean> {
  if (poolMutationLocked.value) return false
  poolActionError.value = ''
  poolGuardNotice.value = ''
  poolConflictNotice.value = ''

  const saveGuard = evaluateCFPoolSaveGuard({
    hasUnappliedSingleInput: hasUnappliedSingleInput.value,
    hasUnappliedBatchInput: hasUnappliedBatchInput.value,
  })
  if (!saveGuard.allowed) {
    poolGuardNotice.value = saveGuard.reason
    return false
  }

  const deduped = deduplicateCFAddresses(poolDraft.addresses)
  poolDraft.addresses = deduped.next

  const payload: CFPoolUpdatePayload = {
    addresses: [...poolDraft.addresses],
    source_url: poolDraft.source_url.trim(),
    auto_refresh: poolDraft.auto_refresh,
    interval_hours: Number(poolDraft.interval_hours) || 6,
  }
  const check = validateCFPoolDraft(payload, catalog.value.pool.ref_count)
  if (!check.valid) {
    poolActionError.value = check.error
    return false
  }

  // Invalidate any earlier in-flight catalog GET so stale responses cannot overwrite the saved state.
  catalogLoadSeq++
  poolSaving.value = true
  try {
    const res = await apiPut<{ pool?: CFPoolConfig }>('/api/admin/cf-pool', payload)
    if (unmounted) return true
    if (res?.pool) {
      catalog.value.pool = normalizeCFPoolConfig(res.pool)
    } else {
      catalog.value.pool = {
        ...catalog.value.pool,
        addresses: [...payload.addresses],
        source_url: payload.source_url,
        auto_refresh: payload.auto_refresh,
        interval_hours: payload.interval_hours,
      }
    }
    syncPoolDraftFromServer(true)
    await loadCatalog(true, true)
    showToast('CF 地址池已保存')
    return true
  } catch (err: any) {
    if (!unmounted) {
      if (err instanceof ApiError && err.data?.pool) {
        catalog.value.pool = normalizeCFPoolConfig(err.data.pool)
      }
      const msg = err?.message || '保存 CF 地址池失败'
      poolActionError.value = msg
    }
    return false
  } finally {
    poolSaving.value = false
  }
}

async function onRefreshPool() {
  if (poolMutationLocked.value) return
  poolActionError.value = ''
  poolGuardNotice.value = ''
  poolConflictNotice.value = ''

  // Never implicitly PUT unconfirmed pool edits or unapplied inputs when clicking Manual Refresh!
  const refreshGuard = evaluateCFPoolRefreshGuard({
    hasDraftChanges: hasPoolDraftChanges.value,
    hasUnappliedSingleInput: hasUnappliedSingleInput.value,
    hasUnappliedBatchInput: hasUnappliedBatchInput.value,
    savedSourceUrl: catalog.value.pool.source_url,
    draftSourceUrl: poolDraft.source_url,
  })
  if (!refreshGuard.allowed) {
    if (refreshGuard.hint === 'missing_source_url') {
      poolActionError.value = refreshGuard.reason
    } else {
      poolGuardNotice.value = refreshGuard.reason
    }
    return
  }

  // Invalidate any earlier in-flight catalog GET while refresh runs
  catalogLoadSeq++
  poolRefreshing.value = true
  try {
    const res = await apiPost<{ pool?: CFPoolConfig }>('/api/admin/cf-pool/refresh')
    if (unmounted) return
    if (res?.pool) {
      catalog.value.pool = normalizeCFPoolConfig(res.pool)
    }
    await loadCatalog(true, true)
    showToast(`手动拉取成功，当前共 ${catalog.value.pool.addresses.length} 个地址`)
  } catch (err: any) {
    if (!unmounted) {
      if (err instanceof ApiError && err.data?.pool) {
        catalog.value.pool = normalizeCFPoolConfig(err.data.pool)
      }
      if (err instanceof ApiError && err.status === 409) {
        const msg =
          err.message ||
          '刷新过程中管理员已切换或清空来源地址，旧来源结果已安全忽略，已同步最新地址池状态。'
        poolConflictNotice.value = msg
        try {
          await loadCatalog(true, !isPoolDirty.value)
        } catch {
          // keep server pool payload already applied above
        }
        return
      }
      const msg = err?.message || '手动拉取 CF 地址池失败（已保留原有地址列表）'
      // Re-fetch catalog silently so backend last_error is reflected without wiping local valid list
      try {
        await loadCatalog(true, false)
      } catch {
        // keep existing state
      }
      if (shouldShowPoolActionErrorBanner(msg, catalog.value.pool.last_error || '')) {
        poolActionError.value = msg
      }
    }
  } finally {
    poolRefreshing.value = false
  }
}

// --- Catalog / Table computed ---
const catalogById = computed(() => {
  const map = new Map<number, NodeCatalogItem>()
  for (const n of catalog.value.nodes) {
    map.set(n.inbound_id, n)
  }
  return map
})

const summary = computed(() => {
  let totalUp = 0
  let totalDown = 0
  let enabled = 0
  for (const ib of inbounds.value) {
    totalUp += ib.up || 0
    totalDown += ib.down || 0
    if (ib.enable) enabled++
  }
  return { totalUp, totalDown, enabled }
})

const catalogStats = computed(() => {
  let readyCount = 0
  let totalExpectedNodes = 0
  for (const ib of inbounds.value) {
    const cat = catalogById.value.get(ib.id)
    if (cat && cat.ready && ib.enable) {
      readyCount++
      totalExpectedNodes += cat.node_count || 0
    }
  }
  return { readyCount, totalExpectedNodes }
})

const mergedRows = computed(() => {
  return inbounds.value.map((ib) => {
    const cat = catalogById.value.get(ib.id) || null
    let unavailableReason = ''
    if (!ib.enable) {
      unavailableReason = cat?.reason || '入站已停用，套餐中不可选'
    } else if (!cat || cat.mode === 'unconfigured') {
      unavailableReason = cat?.reason || '尚未对接对外地址，点击「对接节点」配置'
    } else if (!cat.ready) {
      unavailableReason = cat.reason || '节点配置未就绪'
    }
    return { inbound: ib, catalog: cat, unavailableReason }
  })
})

const filteredRows = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return mergedRows.value
  return mergedRows.value.filter(({ inbound: ib, catalog: cat }) => {
    return (
      (ib.remark || '').toLowerCase().includes(kw) ||
      (cat?.name || '').toLowerCase().includes(kw) ||
      (cat?.host || '').toLowerCase().includes(kw) ||
      nodeModeLabel(cat?.mode || 'unconfigured').toLowerCase().includes(kw) ||
      String(ib.port).includes(kw) ||
      (ib.protocol || '').toLowerCase().includes(kw) ||
      (ib.network || '').toLowerCase().includes(kw) ||
      (ib.tag || '').toLowerCase().includes(kw) ||
      (ib.listen || '').toLowerCase().includes(kw)
    )
  })
})

function formatExpiryMs(ms?: number): string {
  if (!ms || ms <= 0) return '∞'
  const d = new Date(ms)
  if (Number.isNaN(d.getTime())) return '∞'
  return d.toLocaleDateString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit' })
}

// --- Loaders (monotonic sequence guards prevent delayed responses from clobbering newer state) ---
async function loadCatalog(force = false, forceResetPool = false) {
  const seq = ++catalogLoadSeq
  catalogError.value = ''
  try {
    const res = await apiGetCached<NodeCatalogResponse>('/api/admin/node-catalog', {
      force,
      onRevalidate: (fresh) => {
        if (!unmounted && seq === catalogLoadSeq) {
          catalog.value = normalizeNodeCatalogResponse(fresh)
          syncPoolDraftFromServer(false)
        }
      },
    })
    if (!unmounted && seq === catalogLoadSeq) {
      catalog.value = normalizeNodeCatalogResponse(res)
      syncPoolDraftFromServer(forceResetPool)
    }
  } catch (err: any) {
    if (!unmounted && seq === catalogLoadSeq) {
      catalogError.value = err?.message || '读取节点目录失败'
    }
  }
}

async function loadAll(force = false) {
  const seq = ++loadSeq
  const ibSeq = ++inboundsLoadSeq
  const catSeq = ++catalogLoadSeq
  if (force || inbounds.value.length === 0) {
    loading.value = true
  }
  loadError.value = ''
  catalogError.value = ''

  const [inboundsResult, catalogResult] = await Promise.allSettled([
    apiGetCached<{ inbounds: XUIInboundSummary[] }>('/api/admin/xui/inbounds', {
      force,
      onRevalidate: (fresh) => {
        if (!unmounted && ibSeq === inboundsLoadSeq) {
          inbounds.value = fresh.inbounds || []
        }
      },
    }),
    apiGetCached<NodeCatalogResponse>('/api/admin/node-catalog', {
      force,
      onRevalidate: (fresh) => {
        if (!unmounted && catSeq === catalogLoadSeq) {
          catalog.value = normalizeNodeCatalogResponse(fresh)
          syncPoolDraftFromServer(false)
        }
      },
    }),
  ])

  if (unmounted) return

  if (ibSeq === inboundsLoadSeq) {
    if (inboundsResult.status === 'fulfilled') {
      inbounds.value = inboundsResult.value.inbounds || []
    } else {
      loadError.value = (inboundsResult.reason as any)?.message || '读取 3x-ui 入站列表失败'
      showToast(loadError.value, 'error')
    }
  }

  if (catSeq === catalogLoadSeq) {
    if (catalogResult.status === 'fulfilled') {
      catalog.value = normalizeNodeCatalogResponse(catalogResult.value)
      syncPoolDraftFromServer(false)
    } else {
      catalogError.value = (catalogResult.reason as any)?.message || '读取节点目录失败'
    }
  }

  if (seq === loadSeq) {
    loading.value = false
  }
}

// --- Modal 1: Create / Edit 3x-ui Inbound ---
const activeTemplate = ref<InboundTemplateKey>('direct_reality')
const inboundAdvancedOpen = ref(false)

const formModal = reactive<{
  visible: boolean
  editingId: number | null
  editingSource: XUIInboundSummary | null
  savedMessage: string
  errorMessage: string
  createdWithoutId: boolean
}>({
  visible: false,
  editingId: null,
  editingSource: null,
  savedMessage: '',
  errorMessage: '',
  createdWithoutId: false,
})
const formCleanSnapshot = ref('')

const draft = reactive({
  remark: '',
  enable: true,
  listen: '',
  port: 20000,
  protocol: 'vless',
  total_gb: 0,
  expiry_time: 0,
  network: 'tcp',
  security: 'reality',
  ws_path: '',
  ws_host: '',
  grpc_service_name: '',
  xhttp_path: '',
  xhttp_host: '',
  xhttp_mode: 'auto',
  sni: '',
  cert_file: '',
  key_file: '',
  reality_dest: 'www.cloudflare.com:443',
  reality_server_names_text: 'www.cloudflare.com',
  reality_private_key: '',
  reality_short_ids_text: '',
  reality_min_client_ver: '0.0.0',
  ss_method: 'aes-256-gcm',
  ss_password: '',
  raw_settings: '',
  raw_stream_settings: '',
  raw_sniffing: '',
  // Create-time optional Portal node sync
  sync_mode: 'direct' as NodeCatalogMode,
  sync_host: '',
  sync_port: 20000,
})

const createCanUseCF = computed(() =>
  supportsCFMode({ network: draft.network, security: draft.security }),
)

function serializeDraft(): string {
  return serializeBaseline({ ...draft })
}

const currentDraftSnapshot = computed(() => serializeDraft())

const isFormDirty = computed(
  () => formModal.visible && formCleanSnapshot.value !== '' && currentDraftSnapshot.value !== formCleanSnapshot.value,
)

watch(currentDraftSnapshot, (next, prev) => {
  if (formModal.visible && prev && next !== prev && next !== formCleanSnapshot.value && formModal.savedMessage) {
    formModal.savedMessage = ''
  }
})

function closeFormModal() {
  formModal.visible = false
  formModal.savedMessage = ''
  formModal.errorMessage = ''
  formModal.createdWithoutId = false
  formCleanSnapshot.value = ''
}

function randomizePort() {
  const next = Math.floor(10000 + Math.random() * 50000)
  draft.port = next
  if (!formModal.editingId && draft.sync_mode === 'direct') {
    draft.sync_port = next
  }
}

function parseCSVList(raw: string): string[] {
  return raw
    .split(/[,，\n]+/)
    .map((s) => s.trim())
    .filter(Boolean)
}

function applyInboundTemplate(key: InboundTemplateKey) {
  activeTemplate.value = key
  const tpl = getInboundTemplate(key)
  const d = tpl.inboundDefaults
  draft.protocol = d.protocol
  draft.network = d.network
  draft.security = d.security
  draft.listen = d.listen
  // Cleanly reset all protocol/transport fields to prevent cross-protocol residue
  draft.ws_path = d.ws_path
  draft.ws_host = d.ws_host
  draft.grpc_service_name = d.grpc_service_name
  draft.xhttp_path = d.xhttp_path
  draft.xhttp_host = d.xhttp_host
  draft.xhttp_mode = d.xhttp_mode
  draft.sni = d.sni
  draft.cert_file = d.cert_file
  draft.key_file = d.key_file
  draft.reality_dest = d.reality_dest
  draft.reality_server_names_text = d.reality_server_names_text
  draft.reality_min_client_ver = d.reality_min_client_ver
  draft.reality_private_key = ''
  draft.reality_short_ids_text = ''
  draft.ss_method = 'aes-256-gcm'
  draft.ss_password = ''
  draft.sync_mode = tpl.defaultNodeMode
  draft.sync_port = tpl.defaultPublicPort ?? draft.port
  formModal.errorMessage = ''
}

function onInboundProtocolChange() {
  if (draft.protocol !== 'shadowsocks') {
    draft.ss_password = ''
  }
}

function onInboundNetworkChange() {
  if (draft.network !== 'ws') {
    draft.ws_path = ''
    draft.ws_host = ''
  } else if (!draft.ws_path) {
    draft.ws_path = '/ws'
  }
  if (draft.network !== 'grpc') {
    draft.grpc_service_name = ''
  }
  if (draft.network !== 'xhttp') {
    draft.xhttp_path = ''
    draft.xhttp_host = ''
  } else if (!draft.xhttp_path) {
    draft.xhttp_path = '/xhttp'
  }
  if (!createCanUseCF.value && (draft.sync_mode === 'cf_pool' || draft.sync_mode === 'cf_domain')) {
    draft.sync_mode = 'direct'
    draft.sync_port = draft.port
  }
}

function onInboundSecurityChange() {
  if (draft.security !== 'tls') {
    draft.sni = ''
    draft.cert_file = ''
    draft.key_file = ''
  }
  if (draft.security !== 'reality') {
    draft.reality_dest = ''
    draft.reality_server_names_text = ''
    draft.reality_private_key = ''
    draft.reality_short_ids_text = ''
    draft.reality_min_client_ver = ''
  } else {
    if (!draft.reality_dest) draft.reality_dest = 'www.cloudflare.com:443'
    if (!draft.reality_server_names_text) draft.reality_server_names_text = 'www.cloudflare.com'
    if (!draft.reality_min_client_ver) draft.reality_min_client_ver = '0.0.0'
    if (draft.sync_mode === 'cf_pool' || draft.sync_mode === 'cf_domain') {
      draft.sync_mode = 'direct'
      draft.sync_port = draft.port
    }
  }
}

function onCreateSyncModeChange() {
  if (draft.sync_mode === 'cf_pool' || draft.sync_mode === 'cf_domain') {
    draft.sync_port = 443
  } else if (draft.sync_mode === 'direct') {
    draft.sync_port = draft.port
  }
}

function openCreate() {
  formModal.editingId = null
  formModal.editingSource = null
  formModal.savedMessage = ''
  formModal.errorMessage = ''
  formModal.createdWithoutId = false
  inboundAdvancedOpen.value = false
  draft.remark = ''
  draft.enable = true
  draft.total_gb = 0
  draft.expiry_time = 0
  draft.raw_settings = ''
  draft.raw_stream_settings = ''
  draft.raw_sniffing = ''
  draft.sync_host = ''
  randomizePort()
  applyInboundTemplate('direct_reality')
  formCleanSnapshot.value = serializeDraft()
  formModal.visible = true
}

function openEdit(ib: XUIInboundSummary) {
  formModal.editingId = ib.id
  formModal.editingSource = ib
  formModal.savedMessage = ''
  formModal.errorMessage = ''
  formModal.createdWithoutId = false
  inboundAdvancedOpen.value = false
  draft.remark = ib.remark || ''
  draft.enable = ib.enable
  draft.listen = ib.listen || ''
  draft.port = ib.port
  draft.protocol = (ib.protocol || 'vless').toLowerCase()
  draft.total_gb = ib.total && ib.total > 0 ? Number((ib.total / 1024 ** 3).toFixed(2)) : 0
  draft.expiry_time = ib.expiry_time || 0
  draft.network = (ib.network || 'tcp').toLowerCase()
  draft.security = (ib.security || 'none').toLowerCase()
  draft.ws_path = draft.network === 'ws' ? ib.ws_path || '/' : ''
  draft.ws_host = draft.network === 'ws' ? ib.ws_host || '' : ''
  draft.grpc_service_name = draft.network === 'grpc' ? ib.grpc_service_name || '' : ''
  draft.xhttp_path = draft.network === 'xhttp' ? ib.xhttp_path || '/' : ''
  draft.xhttp_host = draft.network === 'xhttp' ? ib.xhttp_host || '' : ''
  draft.xhttp_mode = ib.xhttp_mode || 'auto'
  draft.sni = draft.security === 'tls' ? ib.sni || '' : ''
  draft.cert_file = draft.security === 'tls' ? ib.cert_file || '' : ''
  draft.key_file = draft.security === 'tls' ? ib.key_file || '' : ''
  draft.reality_dest = draft.security === 'reality' ? ib.reality_dest || '' : ''
  draft.reality_server_names_text = draft.security === 'reality' ? (ib.reality_server_names || []).join(', ') : ''
  draft.reality_private_key = draft.security === 'reality' ? ib.reality_private_key || '' : ''
  draft.reality_short_ids_text = draft.security === 'reality' ? (ib.reality_short_ids || []).join(', ') : ''
  draft.reality_min_client_ver = draft.security === 'reality' ? ib.reality_min_client_ver || '' : ''
  draft.ss_method = ib.ss_method || 'aes-256-gcm'
  draft.ss_password = draft.protocol === 'shadowsocks' ? ib.ss_password || '' : ''
  draft.raw_settings = ''
  draft.raw_stream_settings = ''
  draft.raw_sniffing = ''
  draft.sync_mode = 'unconfigured'
  draft.sync_host = ''
  draft.sync_port = ib.port
  formCleanSnapshot.value = serializeDraft()
  formModal.visible = true
}

function prettyJSON(raw?: string): string {
  if (!raw || !raw.trim()) return ''
  try {
    return JSON.stringify(JSON.parse(raw), null, 2)
  } catch {
    return raw
  }
}

function fillCurrentRawJSON() {
  const src = formModal.editingSource
  if (!src) return
  draft.raw_stream_settings = prettyJSON(src.raw_stream_settings)
  draft.raw_settings = prettyJSON(src.raw_settings)
  draft.raw_sniffing = prettyJSON(src.raw_sniffing)
}

function validateOptionalJSON(val: string, label: string): boolean {
  const t = val.trim()
  if (!t) return true
  try {
    const parsed = JSON.parse(t)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      formModal.errorMessage = `${label} 必须是 JSON 对象`
      showToast(formModal.errorMessage, 'error')
      inboundAdvancedOpen.value = true
      return false
    }
    return true
  } catch {
    formModal.errorMessage = `${label} 不是合法的 JSON 格式`
    showToast(formModal.errorMessage, 'error')
    inboundAdvancedOpen.value = true
    return false
  }
}

async function onSubmitForm() {
  if (saving.value) return
  if (!formModal.editingId && formModal.createdWithoutId) {
    showToast('入站已创建但未返回入站 ID，请点击右上角 × 关闭后从列表重新进入编辑', 'info')
    return
  }
  formModal.errorMessage = ''
  formModal.savedMessage = ''

  if (
    !validateOptionalJSON(draft.raw_stream_settings, 'streamSettings') ||
    !validateOptionalJSON(draft.raw_settings, 'settings') ||
    !validateOptionalJSON(draft.raw_sniffing, 'sniffing')
  ) {
    return
  }

  // Validate create-time node sync fields before calling 3x-ui create
  const wantsSyncNode = !formModal.editingId && draft.sync_mode !== 'unconfigured'
  if (wantsSyncNode) {
    if ((draft.sync_mode === 'cf_pool' || draft.sync_mode === 'cf_domain') && !createCanUseCF.value) {
      formModal.errorMessage = 'REALITY 或原生 TCP 入站不可经 Cloudflare 代理，请改为直连或暂不配置'
      showToast(formModal.errorMessage, 'error')
      return
    }
    const hostErr = validateEndpointHost(draft.sync_host)
    if (hostErr) {
      formModal.errorMessage = hostErr
      showToast(hostErr, 'error')
      return
    }
    const sp = Number(draft.sync_port)
    if (!Number.isFinite(sp) || !Number.isInteger(sp) || sp < 1 || sp > 65535) {
      formModal.errorMessage = '对外端口必须为 1 至 65535 之间的整数'
      showToast(formModal.errorMessage, 'error')
      return
    }
  }

  const submittedSnapshot = serializeDraft()
  const payload = {
    remark: draft.remark.trim(),
    enable: draft.enable,
    listen: draft.listen.trim(),
    port: Number(draft.port),
    protocol: draft.protocol,
    total: draft.total_gb > 0 ? Math.round(draft.total_gb * 1024 ** 3) : 0,
    expiry_time: draft.expiry_time || 0,
    network: draft.network,
    security: draft.security,
    ws_path: draft.network === 'ws' ? draft.ws_path.trim() : '',
    ws_host: draft.network === 'ws' ? draft.ws_host.trim() : '',
    grpc_service_name: draft.network === 'grpc' ? draft.grpc_service_name.trim() : '',
    xhttp_path: draft.network === 'xhttp' ? draft.xhttp_path.trim() : '',
    xhttp_host: draft.network === 'xhttp' ? draft.xhttp_host.trim() : '',
    xhttp_mode: draft.network === 'xhttp' ? draft.xhttp_mode : '',
    sni: draft.security === 'tls' ? draft.sni.trim() : '',
    cert_file: draft.security === 'tls' ? draft.cert_file.trim() : '',
    key_file: draft.security === 'tls' ? draft.key_file.trim() : '',
    reality_dest: draft.security === 'reality' ? draft.reality_dest.trim() : '',
    reality_server_names: draft.security === 'reality' ? parseCSVList(draft.reality_server_names_text) : [],
    reality_private_key: draft.security === 'reality' ? draft.reality_private_key.trim() : '',
    reality_short_ids: draft.security === 'reality' ? parseCSVList(draft.reality_short_ids_text) : [],
    reality_min_client_ver: draft.security === 'reality' ? draft.reality_min_client_ver.trim() : '',
    ss_method: draft.protocol === 'shadowsocks' ? draft.ss_method : '',
    ss_password: draft.protocol === 'shadowsocks' ? draft.ss_password.trim() : '',
    raw_settings: draft.raw_settings.trim(),
    raw_stream_settings: draft.raw_stream_settings.trim(),
    raw_sniffing: draft.raw_sniffing.trim(),
  }

  saving.value = true
  try {
    if (formModal.editingId) {
      const res = await apiPut<{ status: string; inbound?: XUIInboundSummary }>(
        `/api/admin/xui/inbounds/${formModal.editingId}`,
        payload,
      )
      if (res?.inbound) {
        formModal.editingSource = res.inbound
      }
      formCleanSnapshot.value = submittedSnapshot
      if (serializeDraft() === submittedSnapshot) {
        formModal.savedMessage = `入站 #${formModal.editingId} 已保存，可继续编辑或点击右上角 × 关闭`
      }
      showToast('入站已更新（已保留原客户端列表）')
      await loadAll(true)
    } else {
      const res = await apiPost<{ status: string; inbound?: XUIInboundSummary }>('/api/admin/xui/inbounds', payload)
      if (isReliableEntityId(res?.inbound?.id)) {
        const createdId = res.inbound.id
        formModal.editingId = createdId
        formModal.editingSource = res.inbound

        if (wantsSyncNode) {
          const tpl = getInboundTemplate(activeTemplate.value)
          const overrides: Record<string, string> = {}
          if (draft.security === 'reality' && tpl.inboundDefaults.flow) {
            overrides.flow = tpl.inboundDefaults.flow
          } else if (draft.security === 'none' && (draft.sync_mode === 'cf_pool' || draft.sync_mode === 'cf_domain')) {
            overrides.tls_override = 'tls'
          }
          try {
            await apiPut(`/api/admin/node-catalog/${createdId}`, {
              name: draft.remark.trim() || `入站 #${createdId}`,
              mode: draft.sync_mode,
              host: draft.sync_host.trim(),
              port: Number(draft.sync_port),
              ...(Object.keys(overrides).length > 0 ? { overrides } : {}),
            })
            formCleanSnapshot.value = serializeDraft()
            formModal.savedMessage = `入站 #${createdId} 已创建并同步 Portal 节点配置，继续修改并保存将更新此入站`
            showToast('入站已创建并同步节点配置')
          } catch (syncErr: any) {
            const msg = `3x-ui 入站 #${createdId} 已创建，但同步 Portal 节点配置失败：${syncErr?.message || '未知错误'}（请稍后在列表点击「对接节点」补齐）`
            formModal.errorMessage = msg
            formCleanSnapshot.value = serializeDraft()
            showToast(msg, 'error')
          }
        } else {
          formCleanSnapshot.value = submittedSnapshot
          if (serializeDraft() === submittedSnapshot) {
            formModal.savedMessage = `入站 #${createdId} 已创建，继续修改并保存将更新此入站`
          }
          showToast('入站已创建')
        }
      } else {
        // 3x-ui may return 201 without inbound object/ID: never guess by port; lock further POST/PUT safely.
        formModal.createdWithoutId = true
        formCleanSnapshot.value = submittedSnapshot
        if (serializeDraft() === submittedSnapshot) {
          formModal.savedMessage = wantsSyncNode
            ? '入站已创建，但 3x-ui 未返回入站 ID，未能自动同步节点配置；请点击右上角 × 关闭后从列表点击「对接节点」'
            : '入站已创建，但 3x-ui 未返回入站 ID；为防重复创建或误改其他入站，请点击右上角 × 关闭后从列表重新进入编辑'
        }
        showToast('入站已创建（未返回入站 ID，请关闭后从列表重新进入编辑）')
      }
      await loadAll(true)
    }
  } catch (err: any) {
    const msg = err?.message || '保存入站失败'
    formModal.errorMessage = msg
    showToast(msg, 'error')
  } finally {
    saving.value = false
  }
}

// --- Modal 2: Portal Node Config (PUT /api/admin/node-catalog/{id}) ---
const nodeConfigModal = reactive<{
  visible: boolean
  inbound: XUIInboundSummary | null
  saving: boolean
  savedMessage: string
  errorMessage: string
}>({
  visible: false,
  inbound: null,
  saving: false,
  savedMessage: '',
  errorMessage: '',
})

const nodeDraft = reactive<NodeConfigDraft>({
  name: '',
  mode: 'unconfigured',
  host: '',
  port: 443,
  sni: '',
  ws_host: '',
  ws_path: '',
  grpc_service_name: '',
  grpc_user_agent: '',
  flow: '',
  tls_override: '',
})
const nodeConfigCleanSnapshot = ref('')
const nodeOverridesOpen = ref(false)

function serializeNodeDraft(): string {
  return serializeBaseline({ ...nodeDraft })
}

const currentNodeDraftSnapshot = computed(() => serializeNodeDraft())

const isNodeConfigDirty = computed(
  () =>
    nodeConfigModal.visible &&
    nodeConfigCleanSnapshot.value !== '' &&
    currentNodeDraftSnapshot.value !== nodeConfigCleanSnapshot.value,
)

watch(currentNodeDraftSnapshot, (next, prev) => {
  if (
    nodeConfigModal.visible &&
    prev &&
    next !== prev &&
    next !== nodeConfigCleanSnapshot.value &&
    nodeConfigModal.savedMessage
  ) {
    nodeConfigModal.savedMessage = ''
  }
})

const nodeConfigCanUseCF = computed(() => supportsCFMode(nodeConfigModal.inbound))
const nodeConfigNetwork = computed(() => (nodeConfigModal.inbound?.network || 'tcp').toLowerCase())
const nodeConfigPreviewCount = computed(() =>
  previewNodeCountForMode(nodeDraft.mode, catalog.value.pool.addresses.length),
)
const nodeConfigMissingHints = computed(() => {
  if (!nodeConfigModal.inbound) return []
  return getMissingNodeHints(nodeDraft, nodeConfigModal.inbound, catalog.value.pool.addresses.length)
})

function openNodeConfig(ib: XUIInboundSummary) {
  const cat = catalogById.value.get(ib.id) || null
  const built = buildNodeConfigDraft(ib, cat)
  nodeConfigModal.inbound = ib
  nodeConfigModal.savedMessage = ''
  nodeConfigModal.errorMessage = ''
  Object.assign(nodeDraft, built)
  nodeOverridesOpen.value = Boolean(
    built.sni || built.ws_host || built.ws_path || built.grpc_service_name || built.grpc_user_agent || built.flow,
  )
  nodeConfigCleanSnapshot.value = serializeNodeDraft()
  nodeConfigModal.visible = true
}

function closeNodeConfigModal() {
  nodeConfigModal.visible = false
  nodeConfigModal.inbound = null
  nodeConfigModal.savedMessage = ''
  nodeConfigModal.errorMessage = ''
  nodeConfigCleanSnapshot.value = ''
}

function onNodeConfigModeChange(nextMode: NodeCatalogMode) {
  if (!nodeConfigModal.inbound) return
  nodeConfigModal.errorMessage = ''
  applyNodeModeTransition(nodeDraft, nextMode, nodeConfigModal.inbound)
}

async function onSaveNodeConfig() {
  if (nodeConfigModal.saving || !nodeConfigModal.inbound) return
  nodeConfigModal.errorMessage = ''
  nodeConfigModal.savedMessage = ''

  const check = validateAndBuildNodeCatalogPayload(nodeDraft, nodeConfigModal.inbound)
  if (!check.valid || !check.payload) {
    nodeConfigModal.errorMessage = check.error
    showToast(check.error, 'error')
    return
  }

  const targetId = nodeConfigModal.inbound.id
  const submittedSnapshot = serializeNodeDraft()
  nodeConfigModal.saving = true
  try {
    const res = await apiPut<{ node?: NodeCatalogItem; pool?: CFPoolConfig }>(`/api/admin/node-catalog/${targetId}`, check.payload)
    if (res?.pool) {
      catalog.value.pool = normalizeCFPoolConfig(res.pool)
    }
    nodeConfigCleanSnapshot.value = submittedSnapshot
    if (serializeNodeDraft() === submittedSnapshot) {
      nodeConfigModal.savedMessage = `入站 #${targetId} 节点配置已保存，可继续微调或点击右上角 × 关闭`
    }
    showToast(`入站 #${targetId} 节点配置已更新`)
    await loadCatalog(true, false)
  } catch (err: any) {
    const msg = err?.message || '保存节点配置失败'
    nodeConfigModal.errorMessage = msg
    showToast(msg, 'error')
  } finally {
    nodeConfigModal.saving = false
  }
}

// --- Existing 3x-ui row operations ---
async function onToggleEnable(ib: XUIInboundSummary) {
  const key = `enable-${ib.id}`
  if (busyMap[key]) return
  busyMap[key] = true
  const nextEnable = !ib.enable
  try {
    await apiPost(`/api/admin/xui/inbounds/${ib.id}/enable`, { enable: nextEnable })
    ib.enable = nextEnable
    showToast(nextEnable ? `已启用入站 ${ib.remark || `#${ib.id}`}` : `已停用入站 ${ib.remark || `#${ib.id}`}`)
    await loadCatalog(true, false)
  } catch (err: any) {
    showToast(err?.message || '切换启停状态失败', 'error')
  } finally {
    busyMap[key] = false
  }
}

async function onResetTraffic(ib: XUIInboundSummary) {
  if (!window.confirm(`确定重置入站「${ib.remark || `#${ib.id}`}」的流量统计吗？`)) return
  const key = `reset-${ib.id}`
  if (busyMap[key]) return
  busyMap[key] = true
  try {
    await apiPost(`/api/admin/xui/inbounds/${ib.id}/reset-traffic`)
    showToast('入站流量已重置')
    await loadAll(true)
  } catch (err: any) {
    showToast(err?.message || '重置流量失败', 'error')
  } finally {
    busyMap[key] = false
  }
}

// --- Modal 3: Delete Inbound ---
const deleteModal = reactive<{
  target: XUIInboundSummary | null
  boundPlans: string[]
  busy: boolean
}>({
  target: null,
  boundPlans: [],
  busy: false,
})

function openDeleteModal(ib: XUIInboundSummary) {
  deleteModal.target = ib
  deleteModal.boundPlans = []
  deleteModal.busy = false
}

function closeDeleteModal() {
  if (deleteModal.busy) return
  deleteModal.target = null
  deleteModal.boundPlans = []
}

async function onConfirmDelete(force: boolean) {
  if (deleteModal.busy || !deleteModal.target) return
  deleteModal.busy = true
  try {
    const query = force ? '?force=true' : ''
    const res = await apiDelete<{ status: string; cleaned_plans?: string[] }>(
      `/api/admin/xui/inbounds/${deleteModal.target.id}${query}`,
    )
    const cleaned =
      res.cleaned_plans && res.cleaned_plans.length > 0
        ? `，并已清理套餐 ${res.cleaned_plans.join('、')} 中的绑定`
        : ''
    showToast(`入站已删除${cleaned}`)
    deleteModal.target = null
    deleteModal.boundPlans = []
    await loadAll(true)
  } catch (err: any) {
    if (err instanceof ApiError && err.status === 409 && Array.isArray(err.data?.bound_plans)) {
      deleteModal.boundPlans = err.data.bound_plans
      showToast(err.message, 'error')
    } else {
      showToast(err?.message || '删除入站失败', 'error')
    }
  } finally {
    deleteModal.busy = false
  }
}

onMounted(() => loadAll())
onBeforeUnmount(() => {
  unmounted = true
})
</script>
