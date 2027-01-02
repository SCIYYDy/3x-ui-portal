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
            <span class="summary-value-unit">/ {{ inbounds.length }} 已配置</span>
          </div>
          <div class="summary-sub">展开 {{ catalogStats.totalExpectedNodes }} 个入口</div>
        </div>

        <div class="summary-item">
          <div class="summary-label">CF 地址池</div>
          <div class="summary-value">
            <span>{{ catalog.pool.addresses.length }}</span>
            <span class="summary-value-unit">个已启用地址</span>
          </div>
          <div class="summary-sub">
            {{ catalog.pool.ref_count }} 条入站引用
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
                        v-if="row.catalog?.ready && !noCompatibleTarget(row.catalog.client_support) && row.inbound.enable && row.capability.kind !== 'unsupported'"
                        class="badge badge-success"
                      >
                        可选 · {{ row.catalog.node_count }} 入口
                      </span>
                      <span v-else class="badge badge-warning">
                        {{ row.capability.kind === 'unsupported' ? '仅管理 · 不分发' : '不可选' }}
                      </span>
                    </div>
                    <PublishRouteView :route="catalogRoute(row.catalog, row.inbound)" />
                    <small v-if="row.catalog?.ref_count" class="form-hint">引用 {{ row.catalog.ref_count }} 个套餐 · 配置中核对受影响成员</small>
                    <small v-if="row.catalog?.mode === 'cf_pool' && row.catalog.node_count > 1">显示首个池入口，共 {{ row.catalog.node_count }} 个</small>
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
                      v-if="row.capability.kind !== 'unsupported'"
                      :disabled="loading || !!catalogError"
                      :data-testid="`btn-config-node-${row.inbound.id}`"
                      @click="openNodeConfig(row.inbound)"
                    >
                      配置节点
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
      <CFPoolPanel :active="activeTab === 'pool'" :nodes="catalog.nodes" @dirty="isPoolDirty = $event" @changed="onPoolChanged" />
    </section>

    <InboundFormModal
      v-if="inboundForm"
      :source="inboundForm.source"
      @close="inboundForm = null"
      @saved="onInboundSaved"
    />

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
            <template v-if="hasPreviewAPI && !nodePreview && nodeDraftCheck.valid">订阅映射待核对</template>
            <template v-else>预计展开 <strong>{{ nodePreview?.node.node_count ?? nodeConfigPreviewCount }}</strong> 个订阅入口</template>
          </div>
        </div>

        <div class="portal-scope-note" style="margin-bottom: 12px;">
          仅保存 Portal 对外入口与订阅映射，不会自动修改 Cloudflare DNS 或 Nginx 配置。
        </div>

        <div v-if="!nodeConfigCanUseCF" class="banner banner-warning" style="margin-bottom: 12px;">
          <span>{{ nodeCapability?.reason || '此组合仅支持直连。' }}</span>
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
                  <option value="direct">直连（对外地址，可经前置转发）</option>
                  <option v-if="nodeConfigCanUseCF" value="cf_pool">
                    CF 地址池（共享 {{ catalog.pool.addresses.length }} 个连接地址）
                  </option>
                  <option v-if="nodeConfigCanUseCF" value="cf_domain">
                    CF 业务域名（单入口）
                  </option>
                  <option v-if="nodeDraft.mode === 'unconfigured'" disabled value="unconfigured">将解除对接</option>
                </select>
              </div>
            </div>

            <div v-if="nodeDraft.mode !== 'unconfigured'" class="grid-2">
              <div v-if="nodeDraft.mode === 'direct'" class="form-group">
                <label for="node-direct-host" class="form-label">对外直连地址</label>
                <input id="node-direct-host" v-model="nodeDraft.host" class="input mono" placeholder="IP 或域名" data-testid="input-node-config-host" />
              </div>
              <div v-else class="form-group">
                <div class="form-label">生效的 CF 业务域名</div>
                <strong class="mono">{{ (nodeDraft.inherit_cf_domain ? catalog.pool.default_cf_domain : nodeDraft.host) || '未设置' }}</strong>
                <div class="form-hint">{{ nodeDraft.inherit_cf_domain ? '继承全局业务域名' : '使用本入站覆盖域名' }}</div>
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
              v-if="nodeDraft.mode !== 'unconfigured' && !nodeIsShadowsocks"
              class="sub-fallback-details"
              style="margin-top: 6px;"
              :open="nodeOverridesOpen"
              @toggle="nodeOverridesOpen = ($event.target as HTMLDetailsElement).open"
            >
              <summary>高级设置</summary>
              <div v-if="isCFMode(nodeDraft.mode)" class="form-group" style="margin-top: 10px;">
                <label><input v-model="nodeDraft.inherit_cf_domain" type="checkbox" /> 继承全局业务域名</label>
                <template v-if="!nodeDraft.inherit_cf_domain">
                  <label for="node-domain-override" class="form-label">本入站业务域名</label>
                  <input id="node-domain-override" v-model="nodeDraft.host" class="input mono" placeholder="edge.example.com" />
                </template>
              </div>
              <div style="margin-top: 10px;">
                <div class="grid-2">
                  <div class="form-group">
                    <label class="form-label">SNI 覆盖（可选）</label>
                    <input v-model="nodeDraft.sni" class="input mono" placeholder="留空自动使用业务域名或入站 SNI" />
                  </div>

                  <div v-if="!isRealityInbound(nodeConfigModal.inbound)" class="form-group">
                    <label class="form-label">TLS 覆盖</label>
                    <select v-model="nodeDraft.tls_override" class="select">
                      <option value="">{{ isCFMode(nodeDraft.mode) ? '默认使用对外 TLS' : '跟随入站' }}</option>
                      <option value="tls">强制开启 TLS（反代 443）</option>
                      <option v-if="!isCFMode(nodeDraft.mode) || nodeConfigNetwork !== 'grpc'" value="none">关闭 TLS</option>
                    </select>
                  </div>
                  <div v-else-if="nodeConfigNetwork === 'tcp' && nodeConfigModal.inbound.protocol === 'vless'" class="form-group">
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

                <div v-if="nodeConfigModal.inbound.protocol === 'vless' && nodeConfigNetwork === 'tcp' && !isRealityInbound(nodeConfigModal.inbound)" class="form-group" style="margin-bottom: 0;">
                  <label class="form-label">Flow（可选）</label>
                  <input v-model="nodeDraft.flow" class="input mono" placeholder="可选" />
                </div>
              </div>
            </details>

            <div class="form-section" aria-live="polite" data-testid="node-route-preview">
              <strong>发布前核对</strong>
              <PublishRouteView v-if="draftRoutes[0]" :route="draftRoutes[0]" :draft="!nodePreview" hints />
              <details v-if="draftRoutes.length > 1" class="sub-fallback-details">
                <summary>其余 {{ draftRoutes.length - 1 }} 个入口</summary>
                <PublishRouteView v-for="(route, index) in draftRoutes.slice(1)" :key="index" :route="route" :draft="!nodePreview" hints />
              </details>
              <div v-if="nodeItem?.mode !== 'unconfigured' && nodeItem?.bindings?.length && isNodeConfigDirty" class="form-hint">
                当前入口：{{ endpointText(catalogRoute(nodeItem, nodeConfigModal.inbound).public, nodeConfigNetwork) }}
              </div>
              <div class="form-hint">引用套餐 {{ nodeItem?.ref_count ?? '未知' }} 个 · 受影响成员 {{ nodePreview ? nodePreview.affected_users + ' 人' : '待确认' }}</div>
              <div v-if="nodePreview?.affected_plans?.length" class="form-hint">受影响套餐：{{ nodePreview.affected_plans.map(p => p.name || '#' + p.id).join('、') }}</div>
              <div v-if="previewBusy" class="form-hint">正在核对最新映射…</div>
              <div v-if="previewError" class="form-error" role="alert">{{ previewError }}
                <button class="btn btn-sm" type="button" @click="previewRevision++">重新预览</button>
              </div>
            </div>
            <div class="btn-group" style="justify-content: flex-end; margin-top: 16px;">
              <button v-if="nodeItem && nodeItem.mode !== 'unconfigured' && nodeDraft.mode !== 'unconfigured'"
                type="button" class="btn" @click="onNodeConfigModeChange('unconfigured')">解除对接</button>
              <button type="submit" class="btn btn-primary" :disabled="nodeConfigModal.saving || !canSaveNode" data-testid="btn-node-config-save">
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
            可以先解除套餐绑定。强制删除将同步清理上述套餐中的无效引用。
          </div>
        </div>

        <div class="btn-group" style="justify-content: flex-end; margin-top: 16px;">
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
import PublishRouteView from './PublishRouteView.vue'
import { catalogRoute, draftEndpoint, endpointText, noCompatibleTarget, originFromInbound } from '../../utils/publishRoute'
import InboundFormModal from './InboundFormModal.vue'
import PanelModal from '../PanelModal.vue'
import CFPoolPanel from './CFPoolPanel.vue'
import { ApiError, apiDelete, apiGetCached, apiPost, apiPut, peekApiCache } from '../../api/client'
import { showToast } from '../../stores/auth'
import type {
  PublishRoute,
  CFPoolConfig,
  NodeCatalogItem,
  NodeCatalogMode,
  NodeCatalogResponse,
  XUIInboundSummary,
} from '../../types'
import { formatBytes } from '../../utils/format'
import { serializeBaseline } from '../../utils/panelCloseGuard'
import {
  INBOUNDS_TABS,
  applyNodeModeTransition,
  buildNodeConfigDraft,
  distributionFor,
  isCFMode,
  createEmptyPoolConfig,
  getMissingNodeHints,
  getNextInboundsTabKeyForKeyboard,
  isRealityInbound,
  nodeModeBadgeClass,
  nodeModeLabel,
  normalizeCFPoolConfig,
  normalizeNodeCatalogResponse,
  parseInboundsTab,
  previewNodeCountForMode,
  switchNodeDraftMode,
  validateAndBuildNodeCatalogPayload,
  type EndpointDrafts,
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
const busyMap = reactive<Record<string, boolean>>({})
const expandedInboundRows = reactive<Record<number, boolean>>({})

function toggleInboundRowDetails(id: number) {
  expandedInboundRows[id] = !expandedInboundRows[id]
}

const isPoolDirty = ref(false)

function onPoolChanged(pool: CFPoolConfig) {
  catalog.value.pool = pool
  void loadCatalog(true)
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
    if (cat && cat.ready && !noCompatibleTarget(cat.client_support) && ib.enable && distributionFor(ib, cat).kind !== 'unsupported') {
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
    const capability = distributionFor(ib, cat)
    if (capability.kind === 'unsupported') {
      unavailableReason = capability.reason || '此组合暂不支持分发，可继续管理入站。'
    } else if (noCompatibleTarget(cat?.client_support)) {
      unavailableReason = '已支持的客户端均无兼容格式，请核对目标与映射。'
    } else if (!ib.enable) {
      unavailableReason = cat?.reason || '入站已停用，套餐中不可选'
    } else if (!cat || cat.mode === 'unconfigured') {
      unavailableReason = cat?.reason || '尚未对接对外地址，点击「配置节点」填写'
    } else if (!cat.ready) {
      unavailableReason = cat.reason || '节点配置未就绪'
    }
    return { inbound: ib, catalog: cat, capability, unavailableReason }
  })
})

const filteredRows = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return mergedRows.value
  return mergedRows.value.filter(({ inbound: ib, catalog: cat }) => {
    return (
      (ib.remark || '').toLowerCase().includes(kw) ||
      (cat?.name || '').toLowerCase().includes(kw) ||
      (cat?.effective_cf_domain || cat?.host || '').toLowerCase().includes(kw) ||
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
async function loadCatalog(force = false) {
  const seq = ++catalogLoadSeq
  catalogError.value = ''
  try {
    const res = await apiGetCached<NodeCatalogResponse>('/api/admin/node-catalog', {
      force,
      onRevalidate: (fresh) => {
        if (!unmounted && seq === catalogLoadSeq) {
          catalog.value = normalizeNodeCatalogResponse(fresh)
        }
      },
    })
    if (!unmounted && seq === catalogLoadSeq) {
      catalog.value = normalizeNodeCatalogResponse(res)
    }
  } catch (err: any) {
    if (!unmounted && seq === catalogLoadSeq) {
      catalogError.value = err?.message || '读取节点目录失败'
    }
  }
}

async function loadAll(force = false, afterCreate = false) {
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
      if (afterCreate) loadError.value = `入站已创建，列表刷新失败。请刷新列表。 ${loadError.value}`
      showToast(loadError.value, 'error')
    }
  }

  if (catSeq === catalogLoadSeq) {
    if (catalogResult.status === 'fulfilled') {
      catalog.value = normalizeNodeCatalogResponse(catalogResult.value)
    } else {
      catalogError.value = (catalogResult.reason as any)?.message || '读取节点目录失败'
    }
  }

  if (seq === loadSeq) {
    loading.value = false
  }
}

const inboundForm = ref<{ source: XUIInboundSummary | null } | null>(null)

function openCreate() {
  inboundForm.value = { source: null }
}

function openEdit(inbound: XUIInboundSummary) {
  inboundForm.value = { source: inbound }
}

function onInboundSaved(created: boolean, inbound?: XUIInboundSummary) {
  if (created) {
    inboundForm.value = null
    if (inbound?.id && !inbounds.value.some((row) => row.id === inbound.id)) {
      inbounds.value = [...inbounds.value, inbound]
    }
    showToast('入站已创建，Portal 节点未配置')
  } else {
    showToast('入站已保存')
  }
  void loadAll(true, created)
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
  inherit_cf_domain: true,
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

const nodeItem = computed(() => catalogById.value.get(nodeConfigModal.inbound?.id || 0))
const nodeCapability = computed(() => nodeConfigModal.inbound && distributionFor(nodeConfigModal.inbound, nodeItem.value))
const nodeIsShadowsocks = computed(() => ['ss', 'shadowsocks'].includes(nodeConfigModal.inbound?.protocol.toLowerCase() || ''))
const nodeConfigCanUseCF = computed(() => nodeCapability.value?.kind === 'cf')
let endpointDrafts: EndpointDrafts = {}
const nodeConfigNetwork = computed(() => (nodeConfigModal.inbound?.network || 'tcp').toLowerCase())
const nodeDraftCheck = computed(() => nodeConfigModal.inbound
  ? validateAndBuildNodeCatalogPayload(nodeDraft, nodeConfigModal.inbound, catalog.value.pool.default_cf_domain, nodeItem.value)
  : { valid: false, error: '' })
const nodeConfigPreviewCount = computed(() =>
  nodeConfigModal.inbound?.enable && nodeDraftCheck.value.valid
    ? previewNodeCountForMode(nodeDraft.mode, catalog.value.pool.addresses.length) : 0,
)
const nodeConfigMissingHints = computed(() => {
  if (!nodeConfigModal.inbound) return []
  const hints = getMissingNodeHints(nodeDraft, nodeConfigModal.inbound, catalog.value.pool.addresses.length, catalog.value.pool.default_cf_domain)
  if (!hints.length && !nodeDraftCheck.value.valid) hints.push(nodeDraftCheck.value.error)
  return hints
})

interface NodePreview {
  affected_plans?: {id: number; name: string}[]
  node: NodeCatalogItem
  affected_users: number
  preview_id: string
}
const nodePreview = ref<NodePreview | null>(null)
const previewError = ref('')
const previewBusy = ref(false)
const previewRevision = ref(0)
const hasPreviewAPI = computed(() => !!(nodeItem.value?.origin || nodeItem.value?.routes || nodeItem.value?.client_support))
const canSaveNode = computed(() => nodeDraftCheck.value.valid && (!hasPreviewAPI.value || !!nodePreview.value))
watch(
  () => [nodeConfigModal.visible && nodeConfigModal.inbound?.id, nodeDraftCheck.value.payload, hasPreviewAPI.value, previewRevision.value] as const,
  ([id, payload, supported], _, cleanup) => {
    nodePreview.value = null
    nodeConfigModal.errorMessage = ''
    previewError.value = ''
    previewBusy.value = false
    if (!id || !payload || !supported) return
    const controller = new AbortController()
    previewBusy.value = true
    const timer = setTimeout(async () => {
      try {
        const result = await apiPost<NodePreview>(`/api/admin/node-catalog/${id}/preview`, payload, { signal: controller.signal })
        if (controller.signal.aborted) return
        if (!result.preview_id || result.node?.inbound_id !== id || !Number.isSafeInteger(result.affected_users) || result.affected_users < 0) {
          throw new Error('缺少有效的节点映射或受影响成员数')
        }
        nodePreview.value = result
      } catch (err: any) {
        if (!controller.signal.aborted) previewError.value = '发布预览失败：' + (err?.message || '请重试')
      } finally {
        if (!controller.signal.aborted) previewBusy.value = false
      }
    }, 250)
    cleanup(() => { clearTimeout(timer); controller.abort() })
  },
  { flush: 'sync' },
)
const draftRoutes = computed<PublishRoute[]>(() => {
  const ib = nodeConfigModal.inbound
  if (!ib) return []
  if (nodePreview.value) {
    const node = nodePreview.value.node
    return node.routes?.length ? node.routes : [catalogRoute(node, ib)]
  }
  if (!isNodeConfigDirty.value && nodeItem.value?.ready) {
    return nodeItem.value.routes?.length ? nodeItem.value.routes : [catalogRoute(nodeItem.value, ib)]
  }
  const origin = nodeItem.value?.origin ?? originFromInbound(ib)
  return [{ inbound_id: ib.id, origin, network: ib.network,
    public: draftEndpoint(nodeDraft, origin, catalog.value.pool.default_cf_domain || '', catalog.value.pool.addresses, ib.network),
  }]
})

function openNodeConfig(ib: XUIInboundSummary) {
  const cat = catalogById.value.get(ib.id) || null
  const built = buildNodeConfigDraft(ib, cat)
  if (built.mode === 'unconfigured') applyNodeModeTransition(built, 'direct', ib)
  nodeConfigModal.inbound = ib
  nodeConfigModal.savedMessage = ''
  nodeConfigModal.errorMessage = ''
  Object.assign(nodeDraft, built)
  nodeOverridesOpen.value = false
  endpointDrafts = {}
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
  switchNodeDraftMode(nodeDraft, nextMode, nodeConfigModal.inbound, endpointDrafts)
}

async function onSaveNodeConfig() {
  if (nodeConfigModal.saving || !nodeConfigModal.inbound) return
  nodeConfigModal.errorMessage = ''
  nodeConfigModal.savedMessage = ''

  const check = nodeDraftCheck.value
  if (!canSaveNode.value || !check.payload) {
    nodeConfigModal.errorMessage = check.error
    showToast(check.error, 'error')
    return
  }

  const targetId = nodeConfigModal.inbound.id
  const submittedSnapshot = serializeNodeDraft()
  nodeConfigModal.saving = true
  try {
    const res = await apiPut<{ node?: NodeCatalogItem; pool?: CFPoolConfig }>(`/api/admin/node-catalog/${targetId}`, { ...check.payload, ...(nodePreview.value ? { preview_id: nodePreview.value.preview_id } : {}) })
    if (res?.pool) {
      catalog.value.pool = normalizeCFPoolConfig(res.pool)
    }
    nodeConfigCleanSnapshot.value = submittedSnapshot
    if (serializeNodeDraft() === submittedSnapshot) {
      nodeConfigModal.savedMessage = `入站 #${targetId} 节点配置已保存，可继续微调或点击右上角 × 关闭`
    }
    showToast(`入站 #${targetId} 节点配置已更新`)
    await loadCatalog(true)
  } catch (err: any) {
    const expired = err?.status === 409
    if (expired) {
      nodePreview.value = null
      previewError.value = '预览已过期。草稿已保留，请重新预览后确认。'
    }
    const msg = expired ? previewError.value : err?.message || '保存节点配置失败'
    nodeConfigModal.errorMessage = expired ? '' : msg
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
    await loadCatalog(true)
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
