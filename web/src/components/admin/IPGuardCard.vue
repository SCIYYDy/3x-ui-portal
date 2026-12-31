<template>
  <div class="card ipg-card" data-testid="ip-guard-card">
    <!-- 顶栏：标题、状态徽章、自动封禁开关、手动封禁、刷新 -->
    <div class="card-header ipg-header">
      <div class="ipg-title-block">
        <div class="ipg-title-row">
          <h3 class="card-title">本机 IP 防护</h3>
          <span class="badge" :class="headline.badgeClass" data-testid="ip-guard-status-badge">
            {{ headline.label }}
          </span>
        </div>
        <div class="form-hint">
          被动读取被拒关闭 TCP 端口日志 · 连续 2×5 分钟各 ≥10 端口自动封禁 1 小时 · 仅作用于明确配置的直连业务端口
        </div>
      </div>

      <div class="ipg-controls">
        <label class="ipg-switch-wrap" :title="autoBanSwitchTitle">
          <span class="ipg-switch-label">自动封禁</span>
          <button
            type="button"
            role="switch"
            class="ant-switch"
            :class="{ 'is-checked': Boolean(overview?.config.auto_ban_enabled) }"
            :aria-checked="Boolean(overview?.config.auto_ban_enabled)"
            aria-label="自动封禁开关"
            data-testid="ip-guard-auto-switch"
            :disabled="togglingAuto || !overview"
            @click="onToggleAutoBan"
          >
            <span class="ant-switch-handle" />
          </button>
        </label>

        <button
          type="button"
          class="btn btn-outline-primary btn-sm"
          data-testid="ip-guard-open-ban-btn"
          :disabled="!overview || submittingBan"
          @click="openBlankBanModal"
        >
          手动封禁
        </button>

        <button
          type="button"
          class="btn btn-sm"
          data-testid="ip-guard-refresh-btn"
          :disabled="refreshing"
          @click="onRefresh"
        >
          {{ refreshing ? '刷新中...' : '刷新' }}
        </button>
      </div>
    </div>

    <div v-if="loading && !overview" class="ipg-empty">加载本机 IP 防护状态中...</div>

    <template v-else-if="overview">
      <!-- 紧凑三指标条 -->
      <div class="ipg-metrics">
        <div class="ipg-metric" data-testid="ip-guard-metric-suspicious">
          <span class="ipg-metric-label">今日可疑 IP</span>
          <strong class="ipg-metric-val mono">{{ overview.summary.today_suspicious_count }}</strong>
          <span class="ipg-metric-sub">单 5 分钟窗 ≥{{ overview.config.min_distinct_ports }} 关闭端口</span>
        </div>

        <div class="ipg-metric" data-testid="ip-guard-metric-active">
          <span class="ipg-metric-label">当前封禁</span>
          <strong class="ipg-metric-val mono">{{ overview.summary.active_ban_count }}</strong>
          <span class="ipg-metric-sub" data-testid="ip-guard-metric-active-sub">
            <template v-if="overview.status.enforcer.residual_table">
              检测到残留专表（{{ overview.status.enforcer.kernel_active_count }} IP），需手动清理
            </template>
            <template v-else-if="!overview.status.enforcer.available">
              内核执行不可用
            </template>
            <template v-else-if="hasLocallyExpiredBans">
              {{ expirySyncFailed ? '有封禁已到期（自动刷新失败 · 待核验）' : '有封禁已到期 · 正在核验状态' }}
            </template>
            <template v-else-if="overview.status.enforcer.kernel_verify_state === 'unverified'">
              内核回读失败 · 待核验
            </template>
            <template v-else-if="overview.status.enforcer.kernel_verify_state === 'mismatch'">
              内核 {{ overview.status.enforcer.kernel_active_count }} / 数据库 {{ overview.status.enforcer.db_active_count }} · 规则不匹配
            </template>
            <template v-else>
              内核专表 {{ overview.status.enforcer.kernel_active_count }} / {{ overview.status.enforcer.db_active_count }} · 已核验同步
            </template>
          </span>
        </div>

        <div class="ipg-metric" data-testid="ip-guard-metric-auto">
          <span class="ipg-metric-label">今日自动封禁</span>
          <strong class="ipg-metric-val mono">{{ overview.summary.today_auto_ban_count }}</strong>
          <span class="ipg-metric-sub">连续两窗达标 · 自动封禁 1 小时</span>
        </div>
      </div>

      <!-- 作用边界与采集/内核状态条 -->
      <div class="ipg-scope-strip">
        <div class="ipg-scope-badges">
          <span
            class="badge"
            :class="
              overview.status.enforcer.config_conflict
                ? 'badge-danger'
                : overview.status.enforcer.target_ports.length > 0
                  ? 'badge-info'
                  : 'badge-warning'
            "
          >
            <template v-if="overview.status.enforcer.config_conflict">
              <template v-if="(overview.status.enforcer.conflict_ports || []).length > 0">
                目标端口冲突：{{ (overview.status.enforcer.conflict_ports || []).join(', ') }}
              </template>
              <template v-else>端口配置无效（已禁止写入）</template>
            </template>
            <template v-else-if="overview.status.enforcer.target_ports.length > 0">
              作用范围：仅 TCP {{ overview.status.enforcer.target_ports.join(', ') }} 新连接
            </template>
            <template v-else>未配置直连业务目标端口</template>
          </span>

          <span
            class="badge"
            :class="overview.status.log_source.available ? 'badge-success' : 'badge-warning'"
            :title="overview.status.log_source.error || overview.status.log_source.path || ''"
          >
            被动日志：{{ overview.status.log_source.available ? '已连接' : '不可用' }}
          </span>

          <span
            class="badge"
            :class="enforcerBadge.badgeClass"
            data-testid="ip-guard-enforcer-badge"
            :title="
              overview.status.enforcer.last_read_error ||
              overview.status.enforcer.error ||
              overview.status.enforcer.last_sync_error ||
              overview.status.enforcer.table_name
            "
          >
            nftables 专表：{{ enforcerBadge.label }}
          </span>
        </div>
        <div class="ipg-scope-hint">
          受保护不拦截：SSH / 回源 443 / 回环 / 已建立连接
        </div>
      </div>

      <!-- 不可用 / 配置冲突 / 残留专表 / 回读待核验诚实提示 -->
      <div
        v-if="headline.issues.length > 0"
        class="banner ipg-diag-banner"
        :class="
          overview.status.enforcer.config_conflict ||
          overview.status.enforcer.residual_table ||
          !overview.status.enforcer.available ||
          overview.status.enforcer.kernel_verify_state === 'mismatch'
            ? 'banner-danger'
            : 'banner-warning'
        "
        data-testid="ip-guard-unavailable-banner"
      >
        <span
          class="banner-icon"
          :class="overview.status.enforcer.config_conflict || overview.status.enforcer.residual_table ? '' : 'banner-icon-warning'"
          aria-hidden="true"
        >!</span>
        <div class="ipg-diag-lines">
          <div v-for="(msg, idx) in headline.issues" :key="idx">{{ msg }}</div>
        </div>
      </div>

      <!-- 内部视图切换（分段胶囊样式，避免与运维概览顶部下划线标签重复堆叠） -->
      <div class="ipg-tabs-bar">
        <div class="ipg-view-segmented" role="tablist" aria-label="IP 防护视图切换">
          <button
            type="button"
            role="tab"
            class="ipg-seg-btn"
            :class="{ active: activeTab === 'anomalies' }"
            :aria-selected="activeTab === 'anomalies'"
            data-testid="ip-guard-tab-anomalies"
            @click="activeTab = 'anomalies'"
          >
            异常记录 ({{ overview.summary.anomaly_count }})
          </button>
          <button
            type="button"
            role="tab"
            class="ipg-seg-btn"
            :class="{ active: activeTab === 'bans' }"
            :aria-selected="activeTab === 'bans'"
            data-testid="ip-guard-tab-bans"
            @click="activeTab = 'bans'"
          >
            封禁列表 ({{ totalBanCount }})
          </button>
        </div>

        <div v-if="activeTab === 'bans'" class="ipg-bans-toolbar">
          <div class="ipg-search-wrap">
            <input
              v-model="banSearch"
              type="text"
              class="input ipg-search-input mono"
              placeholder="按 IP 全量搜索"
              aria-label="按 IP 全量搜索封禁列表"
              data-testid="ip-guard-ban-search"
              @keydown.enter.prevent="onImmediateBanSearch"
            />
            <button
              v-if="banSearch"
              type="button"
              class="ipg-search-clear"
              aria-label="清空 IP 搜索"
              title="清空搜索"
              data-testid="ip-guard-ban-search-clear"
              @click="clearBanSearch"
            >
              ✕
            </button>
          </div>
          <div class="ipg-filter-pills" role="group" aria-label="封禁状态筛选">
            <button
              type="button"
              class="ipg-pill-btn"
              :class="{ active: banFilter === 'all' }"
              data-testid="ip-guard-filter-all"
              @click="banFilter = 'all'"
            >
              全部 ({{ totalBanCount }})
            </button>
            <button
              type="button"
              class="ipg-pill-btn"
              :class="{ active: banFilter === 'active' }"
              data-testid="ip-guard-filter-active"
              @click="banFilter = 'active'"
            >
              生效中 ({{ overview.summary.active_ban_count }})
            </button>
            <button
              type="button"
              class="ipg-pill-btn"
              :class="{ active: banFilter === 'history' }"
              data-testid="ip-guard-filter-history"
              @click="banFilter = 'history'"
            >
              历史 ({{ overview.summary.history_ban_count }})
            </button>
          </div>
        </div>
      </div>

      <!-- Tab 1: 异常记录 -->
      <div v-if="activeTab === 'anomalies'" data-testid="ip-guard-anomalies-panel">
        <div v-if="allAnomalies.length === 0" class="ipg-empty">
          近 {{ overview.config.anomaly_retention_days }} 天暂无被拒关闭 TCP 端口异常记录。
        </div>
        <div v-else class="table-wrap">
          <table class="table ipg-table">
            <thead>
              <tr>
                <th>来源 IP（点击展开详情）</th>
                <th>状态</th>
                <th>命中 / 不同端口</th>
                <th>被拒目标端口</th>
                <th>首次 / 最近访问</th>
                <th style="width: 96px;">操作</th>
              </tr>
            </thead>
            <tbody>
              <template v-for="row in allAnomalies" :key="row.ip">
                <tr :data-testid="`anomaly-row-${row.ip}`">
                  <td>
                    <button
                      type="button"
                      class="ipg-ip-btn mono"
                      :aria-expanded="expandedKey === `anom:${row.ip}`"
                      :data-testid="`ip-expand-anom-${row.ip}`"
                      @click="toggleExpandIP(`anom:${row.ip}`, row.ip)"
                    >
                      <span class="ipg-chevron">{{ expandedKey === `anom:${row.ip}` ? '▾' : '▸' }}</span>
                      <span>{{ row.ip }}</span>
                    </button>
                    <span v-if="row.ban_count > 0" class="badge badge-muted ipg-inline-count">
                      历史封禁 {{ row.ban_count }} 次
                    </span>
                  </td>
                  <td>
                    <span
                      class="badge"
                      :class="
                        row.status === 'banned'
                          ? 'badge-danger'
                          : row.status === 'suspicious'
                            ? 'badge-warning'
                            : 'badge-muted'
                      "
                    >
                      {{ anomalyStatusLabel(row.status) }}
                    </span>
                  </td>
                  <td class="mono">
                    <strong>{{ row.hit_count }}</strong> 次 / <strong>{{ row.distinct_port_count }}</strong> 端口
                  </td>
                  <td>
                    <div class="ipg-port-preview mono">
                      <span
                        v-for="p in row.top_ports.slice(0, 6)"
                        :key="p.dst_port"
                        class="ipg-port-chip"
                        :title="`端口 ${p.dst_port}：命中 ${p.hit_count} 次`"
                      >
                        {{ p.dst_port }}<small>×{{ p.hit_count }}</small>
                      </span>
                      <span v-if="row.distinct_port_count > 6" class="ipg-port-more">
                        +{{ row.distinct_port_count - 6 }}
                      </span>
                    </div>
                  </td>
                  <td class="ipg-time-cell">
                    <div>首：{{ formatTimeShort(row.first_seen_at) }}</div>
                    <div>近：{{ formatTimeShort(row.last_seen_at) }}</div>
                  </td>
                  <td>
                    <button
                      type="button"
                      class="btn btn-soft-danger btn-sm"
                      :disabled="submittingBan"
                      :data-testid="`anomaly-ban-btn-${row.ip}`"
                      @click="openBanModalFromAnomaly(row)"
                    >
                      {{ row.status === 'banned' ? '调整封禁' : '封禁' }}
                    </button>
                  </td>
                </tr>

                <!-- 展开详情行 -->
                <tr v-if="expandedKey === `anom:${row.ip}`" class="ipg-detail-row" :data-testid="`ip-detail-row-${row.ip}`">
                  <td colspan="6">
                    <div class="ipg-detail-box">
                      <div v-if="detailLoading && !ipDetailCache[row.ip]" class="ipg-empty">加载该 IP 详细信息中...</div>
                      <template v-else-if="ipDetailCache[row.ip]">
                        <div class="ipg-detail-grid">
                          <div class="ipg-detail-kv">
                            <span class="ipg-detail-k">起止时间</span>
                            <span class="ipg-detail-v mono">
                              {{ formatDate(ipDetailCache[row.ip].anomaly?.first_seen_at) }} ～ {{ formatDate(ipDetailCache[row.ip].anomaly?.last_seen_at) }}
                            </span>
                          </div>
                          <div class="ipg-detail-kv">
                            <span class="ipg-detail-k">封禁时间与到期</span>
                            <span class="ipg-detail-v">
                              <template v-if="latestBanOf(row.ip)">
                                {{ formatDate(latestBanOf(row.ip)!.created_at) }}
                                → {{ latestBanOf(row.ip)!.expires_at ? formatDate(latestBanOf(row.ip)!.expires_at) : '永久' }}
                                <span v-if="latestBanOf(row.ip)!.ended_at">
                                  （结束：{{ formatDate(latestBanOf(row.ip)!.ended_at) }}）
                                </span>
                              </template>
                              <template v-else>暂无封禁记录</template>
                            </span>
                          </div>
                          <div class="ipg-detail-kv">
                            <span class="ipg-detail-k">操作来源与历史次数</span>
                            <span class="ipg-detail-v">
                              共 <strong>{{ ipDetailCache[row.ip].ban_stats.total_count }}</strong> 次
                              （自动 {{ ipDetailCache[row.ip].ban_stats.auto_count }} 次 · 手动 {{ ipDetailCache[row.ip].ban_stats.manual_count }} 次）
                              <template v-if="latestBanOf(row.ip)">
                                · 最近：{{ banSourceLabel(latestBanOf(row.ip)!.source) }}
                                （{{ latestBanOf(row.ip)!.source === 'auto' ? '系统自动' : latestBanOf(row.ip)!.created_by || 'admin' }}）
                              </template>
                            </span>
                          </div>
                        </div>

                        <div class="ipg-detail-section">
                          <div class="ipg-detail-section-title">被拒关闭端口与命中次数（共 {{ ipDetailCache[row.ip].ports.length }} 个端口）</div>
                          <div v-if="ipDetailCache[row.ip].ports.length === 0" class="ipg-muted">暂无关闭端口记录</div>
                          <div v-else class="ipg-detail-ports mono">
                            <span
                              v-for="p in ipDetailCache[row.ip].ports"
                              :key="p.dst_port"
                              class="ipg-port-chip"
                              :title="`首次 ${formatTimeShort(p.first_seen_at)} · 最近 ${formatTimeShort(p.last_seen_at)}`"
                            >
                              TCP/{{ p.dst_port }} <strong>{{ p.hit_count }}次</strong>
                            </span>
                          </div>
                        </div>

                        <div v-if="ipDetailCache[row.ip].ban_history.length > 0" class="ipg-detail-section">
                          <div class="ipg-detail-section-title">历史封禁记录</div>
                          <div class="ipg-history-list">
                            <div v-for="bh in ipDetailCache[row.ip].ban_history" :key="bh.id" class="ipg-history-item">
                              <span class="badge" :class="bh.source === 'auto' ? 'badge-warning' : 'badge-info'">
                                {{ banSourceLabel(bh.source) }}
                              </span>
                              <span class="badge" :class="banStatusBadgeClass(bh.status)">
                                {{ banStatusLabel(bh.status) }}
                              </span>
                              <span class="mono">{{ formatDate(bh.created_at) }}</span>
                              <span>操作人：{{ bh.source === 'auto' ? '系统自动' : bh.created_by || 'admin' }}</span>
                              <span v-if="bh.unbanned_by">解封人：{{ bh.unbanned_by }}</span>
                              <span class="ipg-history-reason">理由：{{ bh.reason }}</span>
                              <span
                                v-if="bh.source === 'auto' && bh.trigger_window1_start && bh.trigger_window2_start"
                                class="mono ipg-muted"
                              >
                                [{{ formatWindowRange(bh.trigger_window1_start, bh.trigger_window1_end) }} / {{ formatWindowRange(bh.trigger_window2_start, bh.trigger_window2_end) }}]
                              </span>
                            </div>
                          </div>
                        </div>
                      </template>
                    </div>
                  </td>
                </tr>
              </template>
            </tbody>
          </table>

          <div v-if="hasMoreAnomalies" class="ipg-load-more">
            <button
              type="button"
              class="btn btn-sm"
              :disabled="loadingMoreAnomalies"
              data-testid="ip-guard-load-more-anomalies"
              @click="onLoadMoreAnomalies"
            >
              {{ loadingMoreAnomalies ? '加载中...' : `加载更多异常（已显示 ${allAnomalies.length} / ${overview.summary.anomaly_count}）` }}
            </button>
          </div>
        </div>
      </div>

      <!-- Tab 2: 封禁列表（全部生效中 + 分页历史；支持按 IP 服务端全量筛选） -->
      <div v-else data-testid="ip-guard-bans-panel">
        <div
          v-if="isBanSearchActive"
          class="ipg-search-status"
          data-testid="ip-guard-ban-search-status"
        >
          <span>
            全量筛选 <code class="mono">{{ normalizedBanSearch }}</code>：
            <template v-if="banSearchLoading && banSearchLoadedQuery !== normalizedBanSearch">
              查询中...
            </template>
            <template v-else-if="banSearchError">
              查询失败
            </template>
            <template v-else>
              共匹配 <strong>{{ banSearchTotal }}</strong> 条
              <template v-if="banSearchLoading">（更新中...）</template>
            </template>
          </span>
          <button
            type="button"
            class="ipg-link-btn"
            data-testid="ip-guard-ban-search-reset"
            @click="clearBanSearch"
          >
            清空筛选
          </button>
        </div>

        <div
          v-if="isBanSearchActive && banSearchLoading && displayedBans.length === 0"
          class="ipg-empty"
          data-testid="ip-guard-ban-search-loading"
        >
          正在全量查询匹配「{{ normalizedBanSearch }}」的封禁记录...
        </div>
        <div
          v-else-if="isBanSearchActive && banSearchError"
          class="ipg-search-error"
          role="alert"
          data-testid="ip-guard-ban-search-error"
        >
          <span>{{ banSearchError }}</span>
          <button type="button" class="btn btn-sm" @click="onImmediateBanSearch">重试</button>
        </div>
        <div v-else-if="displayedBans.length === 0" class="ipg-empty" data-testid="ip-guard-bans-empty">
          <template v-if="isBanSearchActive">
            未找到匹配「{{ normalizedBanSearch }}」的封禁记录。
          </template>
          <template v-else>
            当前筛选条件下暂无封禁记录。
          </template>
        </div>
        <div v-else class="table-wrap">
          <table class="table ipg-table">
            <thead>
              <tr>
                <th>来源 IP（点击展开详情）</th>
                <th>方式 / 操作人</th>
                <th>具体封禁理由</th>
                <th>剩余时间 / 状态</th>
                <th style="width: 100px;">操作</th>
              </tr>
            </thead>
            <tbody>
              <template v-for="b in displayedBans" :key="b.id">
                <tr :data-testid="`ban-row-${b.id}`">
                  <td>
                    <button
                      type="button"
                      class="ipg-ip-btn mono"
                      :aria-expanded="expandedKey === `ban:${b.id}`"
                      :data-testid="`ip-expand-ban-${b.id}`"
                      @click="toggleExpandIP(`ban:${b.id}`, b.ip)"
                    >
                      <span class="ipg-chevron">{{ expandedKey === `ban:${b.id}` ? '▾' : '▸' }}</span>
                      <span>{{ b.ip }}</span>
                    </button>
                    <div class="ipg-sub-meta mono">
                      {{ formatTimeShort(b.created_at) }} · {{ durationLabel(b.duration_key) }}
                    </div>
                  </td>
                  <td>
                    <div class="ipg-source-cell">
                      <span class="badge" :class="b.source === 'auto' ? 'badge-warning' : 'badge-info'">
                        {{ banSourceLabel(b.source) }}
                      </span>
                      <span class="ipg-operator">
                        {{ b.source === 'auto' ? '系统自动' : b.created_by || 'admin' }}
                      </span>
                    </div>
                  </td>
                  <td class="ipg-reason-cell">
                    <div>{{ b.reason }}</div>
                    <div
                      v-if="b.source === 'auto' && b.trigger_window1_start && b.trigger_window2_start"
                      class="ipg-window-meta mono"
                    >
                      触发时间：窗口 1 {{ formatWindowRange(b.trigger_window1_start, b.trigger_window1_end) }}（{{ b.trigger_window1_ports }} 端口）
                      · 窗口 2 {{ formatWindowRange(b.trigger_window2_start, b.trigger_window2_end) }}（{{ b.trigger_window2_ports }} 端口）
                    </div>
                  </td>
                  <td>
                    <div class="ipg-status-cell">
                      <span
                        class="badge"
                        :class="banRowState(b).statusBadgeClass"
                        :data-testid="`ban-status-badge-${b.id}`"
                      >
                        {{ banRowState(b).statusLabel }}
                      </span>
                      <span
                        v-if="b.status === 'active'"
                        class="mono ipg-remaining"
                        :data-testid="`ban-remaining-${b.id}`"
                      >
                        {{ banRowState(b).remainingText }}
                      </span>
                      <span v-else-if="b.status === 'unbanned'" class="ipg-sub-meta">
                        {{ b.unbanned_by ? `由 ${b.unbanned_by} 解封` : '已解封' }}
                        <template v-if="b.unbanned_at"> · {{ formatTimeShort(b.unbanned_at) }}</template>
                      </span>
                      <span v-else-if="b.status === 'expired'" class="ipg-sub-meta">
                        到期：{{ formatTimeShort(b.ended_at || b.expires_at) }}
                      </span>
                      <span v-else-if="b.ended_at" class="ipg-sub-meta">
                        结束：{{ formatTimeShort(b.ended_at) }}
                      </span>
                    </div>
                    <div v-if="banRowState(b).showKernelBadge" class="ipg-kernel-flag">
                      <span
                        class="badge"
                        :class="banRowState(b).kernelBadgeClass"
                        :data-testid="`ban-kernel-badge-${b.id}`"
                      >
                        {{ banRowState(b).kernelBadgeLabel }}
                      </span>
                    </div>
                  </td>
                  <td>
                    <button
                      v-if="b.status === 'active' && !banRowState(b).locallyExpired"
                      type="button"
                      class="btn btn-sm"
                      :disabled="unbanningID !== null"
                      :data-testid="`unban-btn-${b.id}`"
                      @click="onUnban(b)"
                    >
                      {{ unbanningID === b.id ? '解封中...' : '解封' }}
                    </button>
                    <button
                      v-else-if="b.status === 'active' && banRowState(b).locallyExpired"
                      type="button"
                      class="btn btn-sm"
                      :disabled="refreshing"
                      :data-testid="`verify-expired-btn-${b.id}`"
                      @click="onRefresh"
                    >
                      {{ refreshing ? '核验中...' : '刷新核验' }}
                    </button>
                    <button
                      v-else
                      type="button"
                      class="btn btn-outline-primary btn-sm"
                      :disabled="submittingBan"
                      :data-testid="`reban-btn-${b.id}`"
                      @click="openBanModalFromIP(b.ip)"
                    >
                      再次封禁
                    </button>
                  </td>
                </tr>

                <!-- 展开详情行 -->
                <tr v-if="expandedKey === `ban:${b.id}`" class="ipg-detail-row" :data-testid="`ip-detail-row-ban-${b.id}`">
                  <td colspan="5">
                    <div class="ipg-detail-box">
                      <div v-if="detailLoading && !ipDetailCache[b.ip]" class="ipg-empty">加载该 IP 详细信息中...</div>
                      <template v-else-if="ipDetailCache[b.ip]">
                        <div class="ipg-detail-grid">
                          <div class="ipg-detail-kv">
                            <span class="ipg-detail-k">异常访问起止时间</span>
                            <span class="ipg-detail-v mono">
                              <template v-if="ipDetailCache[b.ip].anomaly">
                                {{ formatDate(ipDetailCache[b.ip].anomaly!.first_seen_at) }} ～ {{ formatDate(ipDetailCache[b.ip].anomaly!.last_seen_at) }}
                                （命中 {{ ipDetailCache[b.ip].anomaly!.hit_count }} 次 / {{ ipDetailCache[b.ip].anomaly!.distinct_port_count }} 端口）
                              </template>
                              <template v-else>近 7 天无异常端口扫描记录（直接手动封禁）</template>
                            </span>
                          </div>
                          <div class="ipg-detail-kv">
                            <span class="ipg-detail-k">本条封禁时间与到期</span>
                            <span class="ipg-detail-v mono">
                              封禁：{{ formatDate(b.created_at) }} · 到期：{{ b.expires_at ? formatDate(b.expires_at) : '永久' }}
                              <template v-if="b.unbanned_at"> · 解封：{{ formatDate(b.unbanned_at) }}</template>
                              <template v-else-if="b.ended_at"> · 结束：{{ formatDate(b.ended_at) }}</template>
                            </span>
                          </div>
                          <div class="ipg-detail-kv">
                            <span class="ipg-detail-k">操作来源与历史封禁次数</span>
                            <span class="ipg-detail-v">
                              {{ banSourceLabel(b.source) }}（{{ b.source === 'auto' ? '系统自动' : b.created_by || 'admin' }}）
                              · 该 IP 累计封禁 <strong>{{ ipDetailCache[b.ip].ban_stats.total_count }}</strong> 次
                              （自动 {{ ipDetailCache[b.ip].ban_stats.auto_count }} 次 · 手动 {{ ipDetailCache[b.ip].ban_stats.manual_count }} 次）
                            </span>
                          </div>
                        </div>

                        <div class="ipg-detail-section">
                          <div class="ipg-detail-section-title">被拒关闭端口与命中次数（共 {{ ipDetailCache[b.ip].ports.length }} 个端口）</div>
                          <div v-if="ipDetailCache[b.ip].ports.length === 0" class="ipg-muted">暂无关闭端口记录</div>
                          <div v-else class="ipg-detail-ports mono">
                            <span
                              v-for="p in ipDetailCache[b.ip].ports"
                              :key="p.dst_port"
                              class="ipg-port-chip"
                              :title="`首次 ${formatTimeShort(p.first_seen_at)} · 最近 ${formatTimeShort(p.last_seen_at)}`"
                            >
                              TCP/{{ p.dst_port }} <strong>{{ p.hit_count }}次</strong>
                            </span>
                          </div>
                        </div>

                        <div v-if="ipDetailCache[b.ip].ban_history.length > 0" class="ipg-detail-section">
                          <div class="ipg-detail-section-title">该 IP 全部历史封禁记录（{{ ipDetailCache[b.ip].ban_stats.total_count }} 次）</div>
                          <div class="ipg-history-list">
                            <div v-for="bh in ipDetailCache[b.ip].ban_history" :key="bh.id" class="ipg-history-item">
                              <span class="badge" :class="bh.source === 'auto' ? 'badge-warning' : 'badge-info'">
                                {{ banSourceLabel(bh.source) }}
                              </span>
                              <span class="badge" :class="banStatusBadgeClass(bh.status)">
                                {{ banStatusLabel(bh.status) }}
                              </span>
                              <span class="mono">{{ formatDate(bh.created_at) }}</span>
                              <span>操作人：{{ bh.source === 'auto' ? '系统自动' : bh.created_by || 'admin' }}</span>
                              <span v-if="bh.unbanned_by">解封人：{{ bh.unbanned_by }}</span>
                              <span class="ipg-history-reason">理由：{{ bh.reason }}</span>
                              <span
                                v-if="bh.source === 'auto' && bh.trigger_window1_start && bh.trigger_window2_start"
                                class="mono ipg-muted"
                              >
                                [{{ formatWindowRange(bh.trigger_window1_start, bh.trigger_window1_end) }} / {{ formatWindowRange(bh.trigger_window2_start, bh.trigger_window2_end) }}]
                              </span>
                            </div>
                          </div>
                        </div>
                      </template>
                    </div>
                  </td>
                </tr>
              </template>
            </tbody>
          </table>

          <div v-if="isBanSearchActive && banSearchHasMore" class="ipg-load-more">
            <button
              type="button"
              class="btn btn-sm"
              :disabled="banSearchLoadingMore"
              data-testid="ip-guard-load-more-search"
              @click="onLoadMoreSearchBans"
            >
              {{ banSearchLoadingMore ? '加载中...' : `加载更多匹配结果（已显示 ${banSearchItems.length} / ${banSearchTotal}）` }}
            </button>
          </div>
          <div v-else-if="!isBanSearchActive && banFilter !== 'active' && hasMoreHistory" class="ipg-load-more">
            <button
              type="button"
              class="btn btn-sm"
              :disabled="loadingMoreHistory"
              data-testid="ip-guard-load-more-history"
              @click="onLoadMoreHistory"
            >
              {{ loadingMoreHistory ? '加载中...' : `加载更多历史（已加载 ${loadedHistoryCount} / ${overview.summary.history_ban_count}）` }}
            </button>
          </div>
        </div>
      </div>
    </template>

    <!--
      手动封禁子面板：
      - 严格仅允许右上角 X 关闭（提交在途期间锁定防误关与防改草稿）
      - 外点、拖选和 Esc 均不关闭
      - 有未保存修改点击 X 先确认放弃
      - 保存后保留面板，无新改动禁止重复提交，按真实内核回读结果给出反馈
    -->
    <div
      v-if="banModalOpen"
      class="ipg-modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-labelledby="ipg-ban-modal-title"
      data-testid="ip-guard-ban-modal"
    >
      <div class="ipg-modal-box">
        <div class="ipg-modal-header">
          <div>
            <h4 id="ipg-ban-modal-title" class="ipg-modal-title">手动封禁单个 IP</h4>
            <div class="form-hint">
              仅通过专表 <code class="mono">{{ overview?.status.enforcer.table_name || 'inet portal_ip_guard' }}</code>
              拦截目标直连业务 TCP 端口新连接
              <template v-if="overview && overview.status.enforcer.target_ports.length > 0">
                （TCP {{ overview.status.enforcer.target_ports.join(', ') }}）
              </template>
            </div>
          </div>

          <button
            type="button"
            class="ipg-close-btn"
            aria-label="关闭子面板"
            :title="submittingBan ? '提交中，请稍候' : '关闭'"
            :disabled="submittingBan"
            data-testid="ip-guard-modal-close"
            @click="onClickModalCloseX"
          >
            ✕
          </button>
        </div>

        <!-- 有未保存修改时的确认放弃条 -->
        <div
          v-if="discardConfirmVisible"
          class="ipg-discard-bar"
          role="alert"
          data-testid="ip-guard-discard-confirm"
        >
          <span>当前表单有未保存的修改，确定放弃并关闭吗？</span>
          <div class="btn-group">
            <button
              type="button"
              class="btn btn-sm"
              :disabled="submittingBan"
              data-testid="ip-guard-discard-keep"
              @click="discardConfirmVisible = false"
            >
              继续编辑
            </button>
            <button
              type="button"
              class="btn btn-danger btn-sm"
              :disabled="submittingBan"
              data-testid="ip-guard-discard-confirm-btn"
              @click="confirmDiscardAndClose"
            >
              确认放弃并关闭
            </button>
          </div>
        </div>

        <!-- 不可用 / 冲突警告 -->
        <div
          v-if="overview && !overview.status.enforcer.available"
          class="banner banner-danger ipg-modal-banner"
        >
          <span class="banner-icon" aria-hidden="true">!</span>
          <div>{{ overview.status.enforcer.error || '当前无法写入 nftables 专表，提交封禁将被拒绝。' }}</div>
        </div>

        <!-- 保存保留面板反馈（仅内核真实核验通过显示成功，否则提示待核验告警） -->
        <div
          v-if="modalFeedbackMsg"
          class="ipg-modal-feedback"
          :class="modalFeedbackKind === 'warning' ? 'is-warning' : 'is-success'"
          role="status"
          :data-testid="modalFeedbackKind === 'warning' ? 'ip-guard-modal-warning' : 'ip-guard-modal-success'"
        >
          {{ modalFeedbackMsg }}
        </div>

        <!-- 校验或提交错误反馈 -->
        <div
          v-if="modalErrorMsg"
          class="ipg-modal-feedback is-error"
          role="alert"
          data-testid="ip-guard-modal-error"
        >
          {{ modalErrorMsg }}
        </div>

        <form @submit.prevent="onSubmitManualBan">
          <div class="form-group">
            <label class="form-label" for="ipg-input-ip">目标 IP（单个 IPv4 / IPv6，可修改）</label>
            <input
              id="ipg-input-ip"
              v-model="banForm.ip"
              type="text"
              class="input mono"
              placeholder="例如 198.51.100.25 或 2001:db8::25"
              autocomplete="off"
              :disabled="submittingBan"
              data-testid="ip-guard-input-ip"
              @input="onManualBanFieldEdited"
            />
          </div>

          <div class="form-group">
            <label class="form-label">封禁时长</label>
            <div class="ipg-duration-group" role="radiogroup" aria-label="封禁时长">
              <button
                v-for="opt in durationOptions"
                :key="opt.value"
                type="button"
                class="ipg-duration-btn"
                :class="{ active: banForm.duration === opt.value }"
                :disabled="submittingBan"
                :data-testid="`ip-guard-duration-${opt.value}`"
                @click="onSelectBanDuration(opt.value)"
              >
                {{ opt.label }}
              </button>
            </div>
          </div>

          <div class="form-group">
            <label class="form-label" for="ipg-input-reason">封禁理由（必填，解封及到期后仍保留查看）</label>
            <textarea
              id="ipg-input-reason"
              v-model="banForm.reason"
              class="textarea"
              rows="3"
              maxlength="500"
              placeholder="请输入具体的封禁理由，例如：持续探测多个关闭端口"
              :disabled="submittingBan"
              data-testid="ip-guard-input-reason"
              @input="onManualBanFieldEdited"
            />
          </div>

          <div class="ipg-modal-footer">
            <span class="form-hint">保存后保留当前面板；如需退出请点击右上角 ✕</span>
            <button
              type="submit"
              class="btn btn-danger"
              :disabled="!canSubmitBan"
              data-testid="ip-guard-ban-submit"
            >
              {{
                submittingBan
                  ? '提交中...'
                  : hasSavedCurrentForm && !isBanFormDirty
                    ? '已保存（修改后可再提交）'
                    : '保存封禁'
              }}
            </button>
          </div>
        </form>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { apiGet, apiGetCached, apiPost, apiPut, peekApiCache, setApiCacheData } from '../../api/client'
import { showToast } from '../../stores/auth'
import type {
  IPGuardAnomaly,
  IPGuardAnomalyListPageResponse,
  IPGuardBan,
  IPGuardBanListPageResponse,
  IPGuardBanMutationResponse,
  IPGuardDurationKey,
  IPGuardIPDetailResponse,
  IPGuardOverviewResponse,
} from '../../types'
import { formatDate, formatTimeShort } from '../../utils/format'
import {
  IP_GUARD_DURATION_OPTIONS,
  anomalyStatusLabel,
  banSourceLabel,
  banStatusLabel,
  buildBanListQueryURL,
  canSubmitManualBan,
  collectLocallyExpiredBanSignature,
  createEmptyManualBanForm,
  createExpirySyncController,
  createPrefilledBanFormFromAnomaly,
  createPrefilledBanFormFromIP,
  durationLabel,
  enforcerBadgeInfo,
  formatManualBanSaveFeedback,
  formatWindowRange,
  getBanRowDisplayState,
  getGuardHeadlineState,
  isManualBanFormDirty,
  validateManualBanForm,
  type BanRowDisplayState,
  type ManualBanFormState,
} from '../../utils/ipGuard'

const props = withDefaults(defineProps<{ active?: boolean }>(), {
  active: true,
})

const durationOptions = IP_GUARD_DURATION_OPTIONS
const cachedOverview = peekApiCache<IPGuardOverviewResponse>('/api/admin/ip-guard/overview')

const loading = ref(!cachedOverview)
const refreshing = ref(false)
const togglingAuto = ref(false)
const unbanningID = ref<number | null>(null)
const overview = ref<IPGuardOverviewResponse | null>(cachedOverview || null)

const extraHistoryBans = ref<IPGuardBan[]>([])
const loadingMoreHistory = ref(false)
const extraAnomalies = ref<IPGuardAnomaly[]>([])
const loadingMoreAnomalies = ref(false)

const activeTab = ref<'anomalies' | 'bans'>('anomalies')
const banFilter = ref<'all' | 'active' | 'history'>('all')
const banSearch = ref('')
const expandedKey = ref<string | null>(null)
const detailLoading = ref(false)
const ipDetailCache = reactive<Record<string, IPGuardIPDetailResponse>>({})

// Server-side full ban search state (GET /api/admin/ip-guard/bans?status=&q=&limit=&offset=)
const banSearchItems = ref<IPGuardBan[]>([])
const banSearchTotal = ref(0)
const banSearchHasMore = ref(false)
const banSearchLoading = ref(false)
const banSearchLoadingMore = ref(false)
const banSearchError = ref('')
const banSearchLoadedQuery = ref('')
let banSearchSeq = 0
let banSearchAbortCtrl: AbortController | null = null
let banSearchDebounceTimer: ReturnType<typeof setTimeout> | null = null

// Request ordering & mutation epoch guards: late GET/refresh responses NEVER overwrite newer mutation results.
let overviewSeq = 0
let mutationEpoch = 0
let overviewAbortCtrl: AbortController | null = null
let expiryAbortCtrl: AbortController | null = null
const detailReqSeq: Record<string, number> = {}

// Synced clock & coalesced expiry reconciliation controller
const serverClockOffsetMs = ref(0)
const nowTickMs = ref(Date.now())
const expirySyncFailed = ref(false)
const expirySyncCtrl = createExpirySyncController({ retryCooldownMs: 60_000, maxAutoRetries: 1 })
let tickTimer: ReturnType<typeof setInterval> | null = null
let unmounted = false

// Manual ban sub-panel state (in-flight mutex + draft protection + no duplicate submit after clean save)
const banModalOpen = ref(false)
const submittingBan = ref(false)
const hasSavedCurrentForm = ref(false)
const discardConfirmVisible = ref(false)
const modalErrorMsg = ref('')
const modalFeedbackMsg = ref('')
const modalFeedbackKind = ref<'success' | 'warning'>('success')
const banForm = reactive<ManualBanFormState>(createEmptyManualBanForm())
const initialBanForm = reactive<ManualBanFormState>(createEmptyManualBanForm())
let modalSessionSeq = 0

const isBanFormDirty = computed(() => isManualBanFormDirty(banForm, initialBanForm))
const canSubmitBan = computed(() => canSubmitManualBan(submittingBan.value, hasSavedCurrentForm.value, isBanFormDirty.value))
const headline = computed(() => getGuardHeadlineState(overview.value))
const enforcerBadge = computed(() =>
  overview.value
    ? enforcerBadgeInfo(overview.value.status.enforcer)
    : { label: '加载中', badgeClass: 'badge-muted' },
)

const totalBanCount = computed(() => {
  if (!overview.value) return 0
  return overview.value.summary.active_ban_count + overview.value.summary.history_ban_count
})

const mergedBans = computed(() => {
  const base = overview.value?.bans || []
  if (extraHistoryBans.value.length === 0) return base
  const seen = new Set(base.map((b) => b.id))
  const out = [...base]
  for (const h of extraHistoryBans.value) {
    if (!seen.has(h.id)) {
      seen.add(h.id)
      out.push(h)
    }
  }
  return out
})

const loadedHistoryCount = computed(() => mergedBans.value.filter((b) => b.status !== 'active').length)

const hasMoreHistory = computed(() => {
  if (!overview.value) return false
  return loadedHistoryCount.value < overview.value.summary.history_ban_count
})

const allAnomalies = computed(() => {
  const base = overview.value?.anomalies || []
  if (extraAnomalies.value.length === 0) return base
  const seen = new Set(base.map((a) => a.ip))
  const out = [...base]
  for (const a of extraAnomalies.value) {
    if (!seen.has(a.ip)) {
      seen.add(a.ip)
      out.push(a)
    }
  }
  return out
})

const hasMoreAnomalies = computed(() => {
  if (!overview.value) return false
  return allAnomalies.value.length < overview.value.summary.anomaly_count
})

const autoBanSwitchTitle = computed(() => {
  if (!overview.value) return ''
  if (overview.value.config.auto_ban_enabled) return '点击关闭自动封禁（不影响已有封禁记录，也不会清空内核专表）'
  if (!overview.value.status.log_source.available) {
    return `日志源不可用：${overview.value.status.log_source.error || '未配置'}`
  }
  if (!overview.value.status.listening_ports_available) {
    return `监听端口探测不可用：${overview.value.status.listening_ports_error || '无法读取'}`
  }
  if (!overview.value.status.enforcer.available) {
    return `nftables 执行不可用：${overview.value.status.enforcer.error || '未就绪'}`
  }
  return '开启连续 2×5 分钟窗口自动封禁（默认关闭）'
})

const normalizedBanSearch = computed(() => banSearch.value.trim())
const isBanSearchActive = computed(() => normalizedBanSearch.value.length > 0)

const displayedBans = computed(() => {
  if (isBanSearchActive.value) {
    return banSearchItems.value
  }
  return mergedBans.value.filter((b) => {
    if (banFilter.value === 'active' && b.status !== 'active') return false
    if (banFilter.value === 'history' && b.status === 'active') return false
    return true
  })
})

const hasLocallyExpiredBans = computed(() => {
  const candidates = allActiveBanCandidates()
  return collectLocallyExpiredBanSignature(candidates, nowTickMs.value).ids.length > 0
})

function allActiveBanCandidates(): IPGuardBan[] {
  const base = overview.value?.bans || []
  if (banSearchItems.value.length === 0) return base
  const knownIDs = new Set(base.map((b) => b.id))
  const out = [...base]
  for (const item of banSearchItems.value) {
    if (!knownIDs.has(item.id)) {
      out.push(item)
    }
  }
  return out
}

function syncServerClock(serverIso?: string) {
  if (!serverIso) return
  const serverMs = Date.parse(serverIso)
  if (Number.isFinite(serverMs)) {
    const localNow = Date.now()
    serverClockOffsetMs.value = serverMs - localNow
    nowTickMs.value = serverMs
  }
}

function abortBanSearchRequests() {
  if (banSearchDebounceTimer) {
    clearTimeout(banSearchDebounceTimer)
    banSearchDebounceTimer = null
  }
  if (banSearchAbortCtrl) {
    banSearchAbortCtrl.abort()
    banSearchAbortCtrl = null
  }
  banSearchSeq++
}

function resetBanSearchState() {
  abortBanSearchRequests()
  banSearchItems.value = []
  banSearchTotal.value = 0
  banSearchHasMore.value = false
  banSearchLoading.value = false
  banSearchLoadingMore.value = false
  banSearchError.value = ''
  banSearchLoadedQuery.value = ''
}

function clearBanSearch() {
  banSearch.value = ''
  resetBanSearchState()
}

function applyOverview(data: IPGuardOverviewResponse, resetPages = true) {
  overview.value = data
  if (resetPages) {
    extraHistoryBans.value = []
    extraAnomalies.value = []
  }
  syncServerClock(data.server_time)
  setApiCacheData('/api/admin/ip-guard/overview', data)
  if (isBanSearchActive.value) {
    void fetchBanSearch({ reset: true, silent: true })
  }
}

function beginMutationGuard() {
  mutationEpoch++
  overviewSeq++
  if (overviewAbortCtrl) {
    overviewAbortCtrl.abort()
    overviewAbortCtrl = null
  }
  if (expiryAbortCtrl) {
    expiryAbortCtrl.abort()
    expiryAbortCtrl = null
  }
  expirySyncCtrl.reset()
  expirySyncFailed.value = false
  abortBanSearchRequests()
}

function banRowState(b: IPGuardBan): BanRowDisplayState {
  return getBanRowDisplayState(
    b,
    nowTickMs.value,
    overview.value?.status.enforcer.kernel_verify_state,
    expirySyncFailed.value,
  )
}

function banStatusBadgeClass(status: string): string {
  switch (status) {
    case 'active':
      return 'badge-danger'
    case 'unbanned':
      return 'badge-success'
    case 'expired':
      return 'badge-muted'
    default:
      return 'badge-purple'
  }
}

function latestBanOf(ip: string): IPGuardBan | null {
  const d = ipDetailCache[ip]
  if (!d) return null
  if (d.active_ban) return d.active_ban
  return d.ban_history.length > 0 ? d.ban_history[0] : null
}

async function fetchBanSearch(opts?: { reset?: boolean; silent?: boolean }) {
  const q = normalizedBanSearch.value
  const filter = banFilter.value
  if (!q) {
    resetBanSearchState()
    return
  }

  const reset = opts?.reset !== false
  if (banSearchDebounceTimer) {
    clearTimeout(banSearchDebounceTimer)
    banSearchDebounceTimer = null
  }

  if (!reset && (banSearchLoading.value || banSearchLoadingMore.value || !banSearchHasMore.value)) {
    return
  }

  if (banSearchAbortCtrl) {
    banSearchAbortCtrl.abort()
    banSearchAbortCtrl = null
  }

  const ctrl = new AbortController()
  banSearchAbortCtrl = ctrl
  const reqSeq = ++banSearchSeq
  const reqMut = mutationEpoch
  const offset = reset ? 0 : banSearchItems.value.length

  if (reset) {
    if (!opts?.silent) {
      banSearchLoading.value = true
    }
    banSearchLoadingMore.value = false
  } else {
    banSearchLoadingMore.value = true
  }
  banSearchError.value = ''

  try {
    const url = buildBanListQueryURL({ status: filter, q, limit: 100, offset })
    const page = await apiGet<IPGuardBanListPageResponse>(url, { signal: ctrl.signal })
    if (
      unmounted ||
      reqSeq !== banSearchSeq ||
      reqMut !== mutationEpoch ||
      normalizedBanSearch.value !== q ||
      banFilter.value !== filter
    ) {
      return
    }
    syncServerClock(page.server_time)
    const incoming = page.items || []
    if (reset) {
      banSearchItems.value = incoming
    } else {
      const seen = new Set(banSearchItems.value.map((item) => item.id))
      const merged = [...banSearchItems.value]
      for (const item of incoming) {
        if (!seen.has(item.id)) {
          seen.add(item.id)
          merged.push(item)
        }
      }
      banSearchItems.value = merged
    }
    banSearchTotal.value = page.total
    banSearchHasMore.value = Boolean(page.has_more)
    banSearchLoadedQuery.value = q
    banSearchError.value = ''
  } catch (err: any) {
    if (
      err?.name === 'AbortError' ||
      unmounted ||
      reqSeq !== banSearchSeq ||
      reqMut !== mutationEpoch ||
      normalizedBanSearch.value !== q ||
      banFilter.value !== filter
    ) {
      return
    }
    banSearchError.value = err?.message || '全量查询封禁记录失败'
    if (reset && !opts?.silent) {
      banSearchItems.value = []
      banSearchTotal.value = 0
      banSearchHasMore.value = false
    }
  } finally {
    if (!unmounted && reqSeq === banSearchSeq) {
      banSearchLoading.value = false
      banSearchLoadingMore.value = false
      if (banSearchAbortCtrl === ctrl) {
        banSearchAbortCtrl = null
      }
    }
  }
}

function onImmediateBanSearch() {
  if (!normalizedBanSearch.value) {
    resetBanSearchState()
    return
  }
  void fetchBanSearch({ reset: true })
}

function onLoadMoreSearchBans() {
  void fetchBanSearch({ reset: false })
}

watch(normalizedBanSearch, (q) => {
  if (!q) {
    resetBanSearchState()
    return
  }
  abortBanSearchRequests()
  banSearchLoading.value = true
  banSearchLoadingMore.value = false
  banSearchError.value = ''
  banSearchDebounceTimer = setTimeout(() => {
    banSearchDebounceTimer = null
    void fetchBanSearch({ reset: true })
  }, 150)
})

watch(banFilter, () => {
  if (normalizedBanSearch.value) {
    void fetchBanSearch({ reset: true })
  }
})

function checkAndTriggerExpirySync() {
  if (unmounted || !props.active || !overview.value) return
  if (submittingBan.value || unbanningID.value !== null || togglingAuto.value || refreshing.value) return
  const decision = expirySyncCtrl.evaluate(allActiveBanCandidates(), nowTickMs.value)
  expirySyncFailed.value = expirySyncCtrl.isFailed()
  if (!decision.shouldFetch) return
  void runCoalescedExpirySync(decision.signature)
}

async function runCoalescedExpirySync(signature: string) {
  if (expiryAbortCtrl) {
    expiryAbortCtrl.abort()
    expiryAbortCtrl = null
  }
  const ctrl = new AbortController()
  expiryAbortCtrl = ctrl
  const reqSeq = ++overviewSeq
  const reqMut = mutationEpoch
  expirySyncCtrl.markStarted(signature, nowTickMs.value)
  expirySyncFailed.value = expirySyncCtrl.isFailed()

  try {
    const fresh = await apiGet<IPGuardOverviewResponse>('/api/admin/ip-guard/overview', {
      signal: ctrl.signal,
    })
    if (unmounted || reqMut !== mutationEpoch || reqSeq !== overviewSeq) {
      return
    }
    applyOverview(fresh)
    expirySyncCtrl.markSucceeded(fresh.bans || [], nowTickMs.value)
    expirySyncFailed.value = expirySyncCtrl.isFailed()
    if (expandedKey.value) {
      const expandedIP = resolveExpandedIP(expandedKey.value)
      if (expandedIP) {
        await fetchIPDetail(expandedIP, true)
      }
    }
  } catch (err: any) {
    if (err?.name === 'AbortError' || unmounted || reqMut !== mutationEpoch) {
      return
    }
    expirySyncCtrl.markFailed(nowTickMs.value)
    expirySyncFailed.value = true
  } finally {
    if (expiryAbortCtrl === ctrl) {
      expiryAbortCtrl = null
    }
  }
}

async function loadOverview(force = false) {
  if (overviewAbortCtrl) {
    overviewAbortCtrl.abort()
  }
  const ctrl = new AbortController()
  overviewAbortCtrl = ctrl
  const reqSeq = ++overviewSeq
  const reqMut = mutationEpoch

  if (!overview.value) {
    loading.value = true
  }
  try {
    const data = await apiGetCached<IPGuardOverviewResponse>('/api/admin/ip-guard/overview', {
      force,
      signal: ctrl.signal,
      onRevalidate: (fresh) => {
        if (unmounted || reqMut !== mutationEpoch || reqSeq !== overviewSeq) return
        applyOverview(fresh)
      },
    })
    if (unmounted || reqMut !== mutationEpoch || reqSeq !== overviewSeq) return
    applyOverview(data)
  } catch (err: any) {
    if (err?.name === 'AbortError' || unmounted || reqMut !== mutationEpoch || reqSeq !== overviewSeq) return
    showToast(err?.message || '加载本机 IP 防护失败', 'error')
  } finally {
    if (!unmounted && reqSeq === overviewSeq) {
      loading.value = false
    }
  }
}

async function onRefresh() {
  if (refreshing.value) return
  if (overviewAbortCtrl) {
    overviewAbortCtrl.abort()
    overviewAbortCtrl = null
  }
  if (expiryAbortCtrl) {
    expiryAbortCtrl.abort()
    expiryAbortCtrl = null
  }
  expirySyncCtrl.reset()
  expirySyncFailed.value = false
  const reqSeq = ++overviewSeq
  const reqMut = mutationEpoch
  refreshing.value = true
  try {
    const data = await apiPost<IPGuardOverviewResponse>('/api/admin/ip-guard/refresh')
    // A late refresh that raced with a newer mutation MUST NOT overwrite the mutation result.
    if (unmounted || reqMut !== mutationEpoch || reqSeq !== overviewSeq) return
    applyOverview(data)
    if (expandedKey.value) {
      const expandedIP = resolveExpandedIP(expandedKey.value)
      if (expandedIP) {
        await fetchIPDetail(expandedIP, true)
      }
    }
    showToast('已刷新本机 IP 防护状态')
  } catch (err: any) {
    if (unmounted || reqMut !== mutationEpoch || reqSeq !== overviewSeq) return
    showToast(err?.message || '刷新 IP 防护失败', 'error')
  } finally {
    if (!unmounted) refreshing.value = false
  }
}

async function onLoadMoreHistory() {
  if (!overview.value || loadingMoreHistory.value || !hasMoreHistory.value || isBanSearchActive.value) return
  const reqMut = mutationEpoch
  const offset = loadedHistoryCount.value
  loadingMoreHistory.value = true
  try {
    const page = await apiGet<IPGuardBanListPageResponse>(
      buildBanListQueryURL({ status: 'history', limit: 100, offset }),
    )
    if (unmounted || reqMut !== mutationEpoch) return
    extraHistoryBans.value = [...extraHistoryBans.value, ...(page.items || [])]
  } catch (err: any) {
    showToast(err?.message || '加载更多封禁历史失败', 'error')
  } finally {
    if (!unmounted) loadingMoreHistory.value = false
  }
}

async function onLoadMoreAnomalies() {
  if (!overview.value || loadingMoreAnomalies.value || !hasMoreAnomalies.value) return
  const reqMut = mutationEpoch
  const offset = allAnomalies.value.length
  loadingMoreAnomalies.value = true
  try {
    const page = await apiGet<IPGuardAnomalyListPageResponse>(
      `/api/admin/ip-guard/anomalies?limit=100&offset=${offset}`,
    )
    if (unmounted || reqMut !== mutationEpoch) return
    extraAnomalies.value = [...extraAnomalies.value, ...(page.items || [])]
  } catch (err: any) {
    showToast(err?.message || '加载更多异常记录失败', 'error')
  } finally {
    if (!unmounted) loadingMoreAnomalies.value = false
  }
}

async function onToggleAutoBan() {
  if (!overview.value || togglingAuto.value) return
  const next = !overview.value.config.auto_ban_enabled
  beginMutationGuard()
  togglingAuto.value = true
  try {
    const data = await apiPut<IPGuardOverviewResponse>('/api/admin/ip-guard/config', {
      auto_ban_enabled: next,
    })
    if (unmounted) return
    beginMutationGuard()
    applyOverview(data)
    showToast(
      next
        ? '已开启自动封禁（仅针对开启后的连续 2×5 分钟达标流量）'
        : '已关闭自动封禁（已有封禁与内核专表保持不变）',
    )
  } catch (err: any) {
    showToast(err?.message || '切换自动封禁状态失败', 'error')
  } finally {
    if (!unmounted) togglingAuto.value = false
  }
}

function resolveExpandedIP(key: string): string {
  if (key.startsWith('anom:')) return key.slice(5)
  if (key.startsWith('ban:')) {
    const id = Number(key.slice(4))
    const found = mergedBans.value.find((b) => b.id === id) || banSearchItems.value.find((b) => b.id === id)
    return found?.ip || ''
  }
  return ''
}

async function toggleExpandIP(key: string, ip: string) {
  if (expandedKey.value === key) {
    expandedKey.value = null
    return
  }
  expandedKey.value = key
  await fetchIPDetail(ip, true)
}

async function fetchIPDetail(ip: string, force = false) {
  if (!force && ipDetailCache[ip]) return
  const seq = (detailReqSeq[ip] || 0) + 1
  detailReqSeq[ip] = seq
  detailLoading.value = true
  try {
    const detail = await apiGet<IPGuardIPDetailResponse>(`/api/admin/ip-guard/ips/${encodeURIComponent(ip)}`)
    if (!unmounted && detailReqSeq[ip] === seq) {
      ipDetailCache[ip] = detail
    }
  } catch (err: any) {
    if (!unmounted && detailReqSeq[ip] === seq) {
      showToast(err?.message || '加载 IP 详情失败', 'error')
    }
  } finally {
    if (!unmounted && detailReqSeq[ip] === seq) {
      detailLoading.value = false
    }
  }
}

function onManualBanFieldEdited() {
  if (submittingBan.value) return
  modalFeedbackMsg.value = ''
  modalErrorMsg.value = ''
  discardConfirmVisible.value = false
}

function onSelectBanDuration(val: IPGuardDurationKey) {
  if (submittingBan.value) return
  if (banForm.duration !== val) {
    banForm.duration = val
    onManualBanFieldEdited()
  }
}

watch(
  () => [banForm.ip, banForm.duration, banForm.reason],
  () => {
    if (submittingBan.value) return
    if (isBanFormDirty.value) {
      modalFeedbackMsg.value = ''
      modalErrorMsg.value = ''
      discardConfirmVisible.value = false
    }
  },
)

function openBanModalWith(state: ManualBanFormState) {
  if (submittingBan.value) return
  modalSessionSeq++
  Object.assign(banForm, state)
  Object.assign(initialBanForm, state)
  hasSavedCurrentForm.value = false
  modalErrorMsg.value = ''
  modalFeedbackMsg.value = ''
  modalFeedbackKind.value = 'success'
  discardConfirmVisible.value = false
  banModalOpen.value = true
}

function openBlankBanModal() {
  openBanModalWith(createEmptyManualBanForm())
}

function openBanModalFromAnomaly(row: IPGuardAnomaly) {
  openBanModalWith(createPrefilledBanFormFromAnomaly(row))
}

function openBanModalFromIP(ip: string) {
  openBanModalWith(createPrefilledBanFormFromIP(ip))
}

function onClickModalCloseX() {
  if (submittingBan.value) return
  if (isBanFormDirty.value) {
    discardConfirmVisible.value = true
    return
  }
  modalSessionSeq++
  banModalOpen.value = false
  discardConfirmVisible.value = false
  hasSavedCurrentForm.value = false
  modalErrorMsg.value = ''
  modalFeedbackMsg.value = ''
}

function confirmDiscardAndClose() {
  if (submittingBan.value) return
  modalSessionSeq++
  banModalOpen.value = false
  discardConfirmVisible.value = false
  hasSavedCurrentForm.value = false
  modalErrorMsg.value = ''
  modalFeedbackMsg.value = ''
}

async function onSubmitManualBan() {
  if (!canSubmitBan.value) return

  modalErrorMsg.value = ''
  modalFeedbackMsg.value = ''
  discardConfirmVisible.value = false

  const validationErr = validateManualBanForm(banForm)
  if (validationErr) {
    modalErrorMsg.value = validationErr
    return
  }

  const submittedPayload: ManualBanFormState = {
    ip: banForm.ip.trim(),
    duration: banForm.duration,
    reason: banForm.reason.trim(),
  }
  const reqSession = modalSessionSeq
  beginMutationGuard()
  submittingBan.value = true

  try {
    const res = await apiPost<IPGuardBanMutationResponse>('/api/admin/ip-guard/bans', submittedPayload)
    if (unmounted) return
    beginMutationGuard()
    applyOverview(res.overview)

    // Guard against stale response touching a closed or newly-opened modal draft.
    if (banModalOpen.value && reqSession === modalSessionSeq) {
      const savedSnapshot: ManualBanFormState = {
        ip: res.ban.ip,
        duration: res.ban.duration_key,
        reason: res.ban.reason,
      }
      Object.assign(banForm, savedSnapshot)
      Object.assign(initialBanForm, savedSnapshot)
      hasSavedCurrentForm.value = true

      const feedback = formatManualBanSaveFeedback(res)
      modalFeedbackKind.value = feedback.kind
      modalFeedbackMsg.value = feedback.message
      showToast(
        feedback.kind === 'success' ? `已封禁 ${res.ban.ip}（内核已核验生效）` : `已保存封禁 ${res.ban.ip}（内核待核验）`,
        feedback.kind === 'success' ? 'success' : 'info',
      )
    }

    if (ipDetailCache[res.ban.ip]) {
      await fetchIPDetail(res.ban.ip, true)
    }
  } catch (err: any) {
    if (unmounted) return
    const errMsg = err?.message || '提交手动封禁失败'
    if (banModalOpen.value && reqSession === modalSessionSeq) {
      modalErrorMsg.value = errMsg
    }
    showToast(errMsg, 'error')
  } finally {
    if (!unmounted) submittingBan.value = false
  }
}

async function onUnban(ban: IPGuardBan) {
  if (unbanningID.value !== null) return
  beginMutationGuard()
  unbanningID.value = ban.id
  try {
    const res = await apiPost<IPGuardBanMutationResponse>(`/api/admin/ip-guard/bans/${ban.id}/unban`)
    if (unmounted) return
    beginMutationGuard()
    applyOverview(res.overview)
    if (ipDetailCache[ban.ip]) {
      await fetchIPDetail(ban.ip, true)
    }
    const enf = res.overview.status.enforcer
    if (enf.in_sync && !enf.last_read_error) {
      showToast(`已解封 ${ban.ip}（内核已核验同步，旧证据不会立即复封）`)
    } else {
      showToast(`已解封 ${ban.ip}，但内核状态待核验（请点击刷新或用 nft 命令核对）`, 'info')
    }
  } catch (err: any) {
    showToast(err?.message || '解封失败', 'error')
  } finally {
    if (!unmounted) unbanningID.value = null
  }
}

function stopTickTimer() {
  if (tickTimer) {
    clearInterval(tickTimer)
    tickTimer = null
  }
}

function startTickTimer() {
  stopTickTimer()
  if (unmounted || !props.active) return
  tickTimer = setInterval(() => {
    nowTickMs.value = Date.now() + serverClockOffsetMs.value
    checkAndTriggerExpirySync()
  }, 1000)
}

watch(
  () => props.active,
  (isActive) => {
    if (isActive) {
      nowTickMs.value = Date.now() + serverClockOffsetMs.value
      startTickTimer()
      checkAndTriggerExpirySync()
    } else {
      stopTickTimer()
    }
  },
)

onMounted(() => {
  void loadOverview()
  startTickTimer()
})

onBeforeUnmount(() => {
  unmounted = true
  if (overviewAbortCtrl) {
    overviewAbortCtrl.abort()
    overviewAbortCtrl = null
  }
  if (expiryAbortCtrl) {
    expiryAbortCtrl.abort()
    expiryAbortCtrl = null
  }
  abortBanSearchRequests()
  stopTickTimer()
})
</script>

<style scoped>
.ipg-card {
  margin-bottom: 12px;
}

.ipg-header {
  align-items: flex-start;
}

.ipg-title-block {
  min-width: 0;
}

.ipg-title-row {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.ipg-controls {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.ipg-switch-wrap {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  padding: 3px 10px;
  border-radius: 6px;
  background: var(--surface-subtle);
  border: 1px solid var(--border-subtle);
  font-size: 12.5px;
  color: var(--text-secondary);
  cursor: pointer;
}

.ipg-switch-label {
  user-select: none;
}

.ipg-metrics {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
  margin-bottom: 10px;
}

.ipg-metric {
  padding: 10px 12px;
  border-radius: 8px;
  background: var(--surface-subtle);
  border: 1px solid var(--border-subtle);
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.ipg-metric-label {
  font-size: 12px;
  color: var(--text-muted);
}

.ipg-metric-val {
  font-size: 20px;
  line-height: 1.25;
  color: var(--text);
}

.ipg-metric-sub {
  font-size: 11.5px;
  color: var(--text-secondary);
}

.ipg-scope-strip {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  padding: 7px 12px;
  margin-bottom: 10px;
  border-radius: 8px;
  background: var(--surface-subtle);
  border: 1px solid var(--border-subtle);
  font-size: 12px;
}

.ipg-scope-badges {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.ipg-scope-hint {
  color: var(--text-muted);
}

.ipg-diag-banner {
  padding: 8px 12px;
  margin-bottom: 10px;
  font-size: 12.5px;
}

.ipg-diag-lines {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.ipg-tabs-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  margin-bottom: 10px;
}

.ipg-view-segmented {
  display: inline-flex;
  align-items: center;
  background: var(--surface-muted);
  border-radius: var(--radius-sm);
  padding: 3px;
  gap: 3px;
  max-width: 100%;
  overflow-x: auto;
}

.ipg-seg-btn {
  border: none;
  background: transparent;
  color: var(--text-secondary);
  font-size: 13px;
  font-weight: 400;
  font-family: inherit;
  padding: 5px 12px;
  border-radius: 5px;
  cursor: pointer;
  white-space: nowrap;
  transition: background-color 0.15s, color 0.15s, box-shadow 0.15s;
}

.ipg-seg-btn:hover {
  color: var(--text);
}

.ipg-seg-btn.active {
  background: var(--bg-card);
  color: var(--accent);
  font-weight: 500;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.08);
}

.ipg-bans-toolbar {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.ipg-search-wrap {
  position: relative;
  display: inline-flex;
  align-items: center;
}

.ipg-search-input {
  width: 176px;
  height: 28px;
  padding: 2px 24px 2px 8px;
  font-size: 12px;
}

.ipg-search-clear {
  position: absolute;
  right: 4px;
  top: 50%;
  transform: translateY(-50%);
  width: 18px;
  height: 18px;
  border: none;
  border-radius: 4px;
  background: transparent;
  color: var(--text-muted);
  font-size: 11px;
  line-height: 1;
  cursor: pointer;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.ipg-search-clear:hover {
  background: var(--surface-muted);
  color: var(--text);
}

.ipg-search-status {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
  margin-bottom: 8px;
  border-radius: 6px;
  background: var(--surface-subtle);
  border: 1px solid var(--border-subtle);
  font-size: 12px;
  color: var(--text-secondary);
}

.ipg-link-btn {
  border: none;
  background: transparent;
  color: var(--accent);
  font-size: 12px;
  cursor: pointer;
  padding: 0 2px;
}

.ipg-link-btn:hover {
  text-decoration: underline;
}

.ipg-search-error {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 12px;
  margin-bottom: 8px;
  border-radius: 6px;
  background: var(--danger-soft);
  border: 1px solid var(--danger-border);
  color: var(--danger);
  font-size: 12.5px;
}

.ipg-filter-pills {
  display: inline-flex;
  align-items: center;
  background: var(--surface-muted);
  border-radius: 6px;
  padding: 2px;
  gap: 2px;
}

.ipg-pill-btn {
  border: none;
  background: transparent;
  color: var(--text-secondary);
  font-size: 12px;
  font-family: inherit;
  padding: 3px 9px;
  border-radius: 5px;
  cursor: pointer;
}

.ipg-pill-btn.active {
  background: var(--bg-card);
  color: var(--accent);
  font-weight: 500;
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.08);
}

.ipg-empty {
  color: var(--text-muted);
  font-size: 13px;
  padding: 10px 2px;
}

.ipg-table th,
.ipg-table td {
  padding: 8px 10px;
  font-size: 13px;
}

.ipg-load-more {
  margin-top: 10px;
  display: flex;
  justify-content: center;
}

.ipg-ip-btn {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  border: none;
  background: transparent;
  padding: 2px 4px;
  margin-left: -4px;
  border-radius: 4px;
  color: var(--accent);
  font-weight: 600;
  cursor: pointer;
}

.ipg-ip-btn:hover {
  background: var(--primary-soft);
}

.ipg-chevron {
  font-size: 11px;
  width: 10px;
  display: inline-block;
  text-align: center;
}

.ipg-inline-count {
  margin-left: 6px;
  font-size: 11px;
}

.ipg-port-preview {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  align-items: center;
}

.ipg-port-chip {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--surface-muted);
  color: var(--text);
  font-size: 11.5px;
}

.ipg-port-chip small {
  color: var(--text-muted);
}

.ipg-port-more {
  font-size: 11.5px;
  color: var(--text-muted);
}

.ipg-time-cell {
  font-size: 12px;
  color: var(--text-secondary);
  white-space: nowrap;
}

.ipg-sub-meta {
  font-size: 11.5px;
  color: var(--text-muted);
  margin-top: 2px;
}

.ipg-source-cell {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.ipg-operator {
  font-size: 12.5px;
  color: var(--text-secondary);
}

.ipg-reason-cell {
  max-width: 360px;
  word-break: break-word;
  line-height: 1.45;
}

.ipg-window-meta {
  margin-top: 3px;
  font-size: 11.5px;
  color: var(--text-muted);
}

.ipg-status-cell {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.ipg-remaining {
  font-size: 12px;
  color: var(--text);
}

.ipg-kernel-flag {
  margin-top: 4px;
}

.ipg-detail-row td {
  background: var(--surface-subtle) !important;
  padding: 10px 14px;
}

.ipg-detail-box {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.ipg-detail-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
}

.ipg-detail-kv {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 8px 10px;
  border-radius: 6px;
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
}

.ipg-detail-k {
  font-size: 11.5px;
  color: var(--text-muted);
}

.ipg-detail-v {
  font-size: 12.5px;
  color: var(--text);
  word-break: break-word;
}

.ipg-detail-section {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.ipg-detail-section-title {
  font-size: 12px;
  font-weight: 600;
  color: var(--text-secondary);
}

.ipg-detail-ports {
  display: flex;
  flex-wrap: wrap;
  gap: 5px;
}

.ipg-muted {
  font-size: 12px;
  color: var(--text-muted);
}

.ipg-history-list {
  display: flex;
  flex-direction: column;
  gap: 5px;
}

.ipg-history-item {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  padding: 6px 10px;
  border-radius: 6px;
  background: var(--bg-card);
  border: 1px solid var(--border-subtle);
  font-size: 12px;
}

.ipg-history-reason {
  color: var(--text);
  word-break: break-word;
}

/* Scoped Manual Ban Sub-Panel (decoupled from shared global modals) */
.ipg-modal-backdrop {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.48);
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 16px;
  z-index: 70;
}

.ipg-modal-box {
  background: var(--bg-elevated);
  border: var(--card-border);
  border-radius: var(--radius);
  width: 100%;
  max-width: 520px;
  max-height: 90vh;
  overflow-y: auto;
  padding: 18px 20px;
  box-shadow: var(--shadow-lg);
}

.ipg-modal-header {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 12px;
  margin-bottom: 12px;
}

.ipg-modal-title {
  margin: 0;
  font-size: 16px;
  font-weight: 600;
  color: var(--text);
}

.ipg-close-btn {
  width: 30px;
  height: 30px;
  border: 1px solid var(--border);
  border-radius: 6px;
  background: var(--surface-subtle);
  color: var(--text-secondary);
  font-size: 14px;
  line-height: 1;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  cursor: pointer;
  flex-shrink: 0;
}

.ipg-close-btn:hover:not(:disabled) {
  background: var(--surface-muted);
  color: var(--text);
}

.ipg-close-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.ipg-discard-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  padding: 9px 12px;
  margin-bottom: 12px;
  border-radius: 8px;
  background: var(--warning-soft);
  border: 1px solid var(--warning-border);
  color: var(--text);
  font-size: 12.5px;
}

.ipg-modal-banner {
  padding: 8px 12px;
  margin-bottom: 12px;
  font-size: 12.5px;
}

.ipg-modal-feedback {
  padding: 8px 12px;
  margin-bottom: 12px;
  border-radius: 8px;
  font-size: 12.5px;
  line-height: 1.5;
}

.ipg-modal-feedback.is-success {
  background: var(--success-soft);
  border: 1px solid var(--success-border);
  color: var(--success);
}

.ipg-modal-feedback.is-warning {
  background: var(--warning-soft);
  border: 1px solid var(--warning-border);
  color: var(--warning);
}

.ipg-modal-feedback.is-error {
  background: var(--danger-soft);
  border: 1px solid var(--danger-border);
  color: var(--danger);
}

.ipg-duration-group {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 6px;
}

.ipg-duration-btn {
  height: 32px;
  border: 1px solid var(--input-border);
  border-radius: 6px;
  background: var(--input-bg);
  color: var(--text);
  font-size: 13px;
  font-family: inherit;
  cursor: pointer;
  transition: border-color 0.15s, background-color 0.15s, color 0.15s;
}

.ipg-duration-btn:hover:not(:disabled) {
  border-color: var(--accent);
}

.ipg-duration-btn:disabled {
  opacity: 0.55;
  cursor: not-allowed;
}

.ipg-duration-btn.active {
  background: var(--primary-soft);
  border-color: var(--accent);
  color: var(--accent);
  font-weight: 600;
}

.ipg-modal-footer {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
  margin-top: 14px;
  padding-top: 12px;
  border-top: 1px solid var(--border-subtle);
}

@media (max-width: 780px) {
  .ipg-metrics,
  .ipg-detail-grid {
    grid-template-columns: 1fr;
  }

  .ipg-duration-group {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .ipg-bans-toolbar {
    width: 100%;
  }

  .ipg-search-wrap {
    flex: 1 1 180px;
    min-width: 0;
  }

  .ipg-search-input {
    width: 100%;
  }

  .ipg-filter-pills {
    max-width: 100%;
    overflow-x: auto;
  }
}
</style>
