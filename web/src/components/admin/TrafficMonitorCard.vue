<template>
  <div class="card traffic-monitor-card">
    <!-- 顶栏：标题、时间范围切换、异常预警与立即采样 -->
    <div class="card-header">
      <div>
        <div style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap;">
          <h3 class="card-title">网卡流量监控与来源溯源</h3>
          <span class="badge badge-info">
            {{ summary?.granularity === 'day' ? '按天汇总（7天外归档）' : '按小时统计（近7天明细）' }}
          </span>
          <span
            v-if="summary?.pie.alert"
            class="badge badge-danger"
            :title="`非节点流量占比超过 ${summary.pie.alert_ratio_percent}% 且达到 ${summary.pie.alert_min_mb} MB 阈值`"
          >
            非节点流量偏高 {{ formatPct(summary.pie.non_node_ratio) }}
          </span>
        </div>
        <div class="form-hint">
          每 {{ summary?.collector.interval_seconds || 300 }} 秒低频采样 · 网卡双向折算系数 ×{{ summary?.nic_factor ?? 2 }}
          <span v-if="summary?.collector.last_sample_at"> · 上次采样：{{ formatTimeShort(summary.collector.last_sample_at) }}</span>
        </div>
      </div>

      <div class="btn-group">
        <div class="traffic-range-group" role="tablist" aria-label="统计时段">
          <button
            v-for="opt in rangeOptions"
            :key="opt.key"
            type="button"
            class="traffic-range-btn"
            :class="{ active: range === opt.key }"
            @click="selectRange(opt.key)"
          >
            {{ opt.label }}
          </button>
        </div>

        <button type="button" class="btn btn-primary btn-sm" :disabled="sampling" @click="onSampleNow">
          {{ sampling ? '采样中...' : '立即采样' }}
        </button>
      </div>
    </div>

    <!-- 采集层级状态条 -->
    <div v-if="summary" class="traffic-layer-strip">
      <div class="traffic-layer-badges">
        <span class="badge" :class="nicSourceBadgeClass">
          L1 网卡对账：{{ nicSourceLabel }}
        </span>
        <span class="badge badge-success">
          L2 门户埋点{{ summary.collector.access_log_active ? ' + 反代日志' : '' }}
        </span>
        <span
          class="badge"
          :class="summary.collector.conntrack_active ? 'badge-success' : 'badge-muted'"
          :title="summary.collector.conntrack_status"
        >
          L3 Conntrack：{{ summary.collector.conntrack_active ? '已启用' : '已降级' }}
        </span>
      </div>
      <div style="color: var(--text-muted);">
        <span v-if="summary.granularity === 'hour'">点击非节点扇区或任意小时柱子，可下钻溯源来源 IP</span>
        <span v-else>30 天 / 90 天为按日归档视图；点击「查看非节点明细 Top」可查看近 7 天来源溯源</span>
      </div>
    </div>

    <!-- NIC 不可用诚实提示 -->
    <div
      v-if="summary && summary.collector.nic_source === 'unavailable'"
      class="banner"
      style="padding: 8px 12px; margin-bottom: 12px; font-size: 12.5px;"
    >
      <span class="banner-icon" aria-hidden="true">i</span>
      <div style="color: var(--text-secondary);">
        当前未能读取宿主机网卡总流量（3x-ui <code>/panel/api/server/status</code> 不可用或处于 Docker Bridge 隔离网络）；
        门户节点流量、未纳管 3x-ui 入站、门户下载与订阅流量仍保持精确记录。
      </div>
    </div>

    <div v-if="loading && !summary" style="color: var(--text-muted); font-size: 13px; padding: 12px 0;">
      加载网卡流量数据中...
    </div>

    <div v-else-if="summary" class="traffic-charts-grid">
      <!-- 左侧：交互式原生 SVG 环形饼图 -->
      <div class="traffic-pie-panel">
        <div class="traffic-donut-wrap">
          <svg class="traffic-donut-svg" viewBox="0 0 220 220" role="img" aria-label="节点与非节点流量占比图">
            <circle
              cx="110"
              cy="110"
              :r="donutRadius"
              fill="none"
              stroke="var(--surface-muted)"
              :stroke-width="donutStroke"
            />
            <g transform="rotate(-90 110 110)">
              <circle
                v-for="seg in donutSegments"
                :key="seg.key"
                cx="110"
                cy="110"
                :r="donutRadius"
                fill="none"
                :stroke="seg.color"
                :stroke-width="hoveredSlice === seg.key ? donutStroke + 4 : donutStroke"
                :stroke-dasharray="`${seg.length} ${seg.gap}`"
                :stroke-dashoffset="-seg.offset"
                class="traffic-donut-slice"
                :class="{ 'is-clickable': seg.clickable, 'is-hovered': hoveredSlice === seg.key }"
                @mouseenter="hoveredSlice = seg.key"
                @mouseleave="hoveredSlice = null"
                @click="onSliceClick(seg.key)"
              >
                <title>{{ seg.label }}: {{ formatBytes(seg.bytes) }} ({{ formatPct(seg.ratio) }})</title>
              </circle>
            </g>
          </svg>

          <div class="traffic-donut-center">
            <div class="traffic-donut-label">
              {{ summary.pie.nic_total_bytes > 0 ? '网卡总流量' : '已观测流量' }}
            </div>
            <div
              class="traffic-donut-total mono"
              :class="{ 'is-compact': donutTotalText.length >= 8 }"
            >
              {{ donutTotalText }}
            </div>
            <div
              class="traffic-donut-sub"
              :style="{ color: summary.pie.alert ? 'var(--danger)' : 'var(--text-secondary)' }"
            >
              非节点 {{ formatPct(summary.pie.non_node_ratio) }}
            </div>
          </div>
        </div>

        <div class="traffic-legend-list">
          <div
            v-for="item in legendItems"
            :key="item.key"
            class="traffic-legend-row"
            :class="{ 'is-clickable': item.clickable }"
            @mouseenter="hoveredSlice = item.key"
            @mouseleave="hoveredSlice = null"
            @click="item.clickable && onSliceClick(item.key)"
          >
            <div class="traffic-legend-left">
              <span class="traffic-color-dot" :style="{ background: item.color }" />
              <span>{{ item.label }}</span>
              <span v-if="item.clickable" style="font-size: 11px; color: var(--accent);">明细 ›</span>
            </div>
            <div class="traffic-legend-right mono">
              <strong>{{ formatBytes(item.bytes) }}</strong>
              <span style="color: var(--text-muted); min-width: 44px; text-align: right;">{{ formatPct(item.ratio) }}</span>
            </div>
          </div>
        </div>

        <div class="traffic-sub-chips mono">
          <span class="traffic-sub-chip">节点原始 {{ formatBytes(summary.pie.node_managed_raw_bytes) }}</span>
          <span class="traffic-sub-chip">门户下载 {{ formatBytes(summary.pie.portal_download_bytes) }}</span>
          <span class="traffic-sub-chip">门户 Web {{ formatBytes(summary.pie.portal_web_bytes) }}</span>
          <span class="traffic-sub-chip">其他残差 {{ formatBytes(summary.pie.non_node_other_bytes) }}</span>
        </div>

        <button
          type="button"
          class="btn btn-outline-primary btn-sm"
          style="width: 100%;"
          @click="openTopModal('source_ip', 0)"
        >
          查看非节点明细 Top（含来源 IP 溯源）
        </button>
      </div>

      <!-- 右侧：交互式原生 SVG 堆叠柱状图 -->
      <div class="traffic-bar-panel">
        <div class="traffic-bar-header">
          <div style="font-size: 13px; font-weight: 500; color: var(--text);">
            {{ summary.granularity === 'hour' ? '逐小时流量趋势（点击柱子下钻）' : '逐日流量趋势（7天外已降采样归档）' }}
          </div>
          <div style="display: flex; align-items: center; gap: 10px; font-size: 12px; color: var(--text-secondary);">
            <span style="display: inline-flex; align-items: center; gap: 4px;">
              <span class="traffic-color-dot" style="background: #1677ff;" /> 门户节点
            </span>
            <span v-if="summary.pie.node_unmanaged_nic_bytes > 0" style="display: inline-flex; align-items: center; gap: 4px;">
              <span class="traffic-color-dot" style="background: #ff4d4f;" /> 未纳管 3x-ui
            </span>
            <span style="display: inline-flex; align-items: center; gap: 4px;">
              <span class="traffic-color-dot" style="background: #fa8c16;" /> 非节点流量
            </span>
          </div>
        </div>

        <div ref="barStageRef" class="traffic-bar-stage" @mouseleave="hoveredBarIndex = null">
          <svg
            class="traffic-bar-svg"
            :viewBox="`0 0 ${barChartW} ${barChartH}`"
            role="img"
            aria-label="节点与非节点堆叠柱状图"
          >
            <!-- 水平网格线与 Y 轴刻度 -->
            <g v-for="(tick, tidx) in yTicks" :key="tidx">
              <line
                :x1="barPad.left"
                :x2="barChartW - barPad.right"
                :y1="tick.y"
                :y2="tick.y"
                stroke="var(--border)"
                stroke-dasharray="3 3"
                stroke-width="1"
              />
              <text
                :x="barPad.left - 6"
                :y="tick.y + 4"
                text-anchor="end"
                fill="var(--text-muted)"
                font-size="10.5"
                class="mono"
              >
                {{ tick.label }}
              </text>
            </g>

            <!-- 堆叠柱子 -->
            <g v-for="(bar, idx) in chartBars" :key="bar.point.ts || idx">
              <rect
                v-if="hoveredBarIndex === idx"
                :x="bar.slotX"
                :y="barPad.top"
                :width="bar.slotW"
                :height="plotH"
                fill="var(--primary-soft)"
                opacity="0.55"
                rx="2"
              />
              <!-- 底层：门户节点（蓝） -->
              <rect
                v-if="bar.managedH > 0"
                :x="bar.x"
                :y="bar.managedY"
                :width="bar.w"
                :height="bar.managedH"
                fill="#1677ff"
                rx="1"
              />
              <!-- 中层：未纳管 3x-ui（红） -->
              <rect
                v-if="bar.unmanagedH > 0"
                :x="bar.x"
                :y="bar.unmanagedY"
                :width="bar.w"
                :height="bar.unmanagedH"
                fill="#ff4d4f"
                rx="1"
              />
              <!-- 顶层：非节点流量（橙） -->
              <rect
                v-if="bar.nonNodeH > 0"
                :x="bar.x"
                :y="bar.nonNodeY"
                :width="bar.w"
                :height="bar.nonNodeH"
                fill="#fa8c16"
                rx="1"
              />
              <!-- 透明交互热区 -->
              <rect
                :x="bar.slotX"
                :y="barPad.top"
                :width="bar.slotW"
                :height="plotH"
                fill="transparent"
                :style="{ cursor: summary.granularity === 'hour' ? 'pointer' : 'default' }"
                @mouseenter="hoveredBarIndex = idx"
                @click="onBarClick(bar.point)"
              />
            </g>

            <!-- X 轴标签 -->
            <g v-for="xt in xTicks" :key="xt.index">
              <text
                :x="xt.x"
                :y="barChartH - 6"
                :text-anchor="xt.anchor"
                fill="var(--text-muted)"
                font-size="10.5"
                class="mono"
              >
                {{ xt.label }}
              </text>
            </g>
          </svg>

          <!-- 空数据友好提示 -->
          <div v-if="chartBars.length === 0" class="traffic-bar-empty">
            当前时段暂无流量采样数据，可点击右上角「立即采样」获取最新记录
          </div>

          <!-- 悬停 Tooltip -->
          <div
            v-if="hoveredBar"
            class="traffic-bar-tooltip"
            :style="tooltipStyle"
          >
            <div class="traffic-tooltip-title mono">{{ formatBucketTitle(hoveredBar.point) }}</div>
            <div class="traffic-tooltip-row">
              <span><span class="traffic-color-dot" style="display: inline-block; background: #1677ff; margin-right: 5px;" />门户节点</span>
              <strong class="mono">{{ formatBytes(hoveredBar.point.node_managed_nic_bytes) }}</strong>
            </div>
            <div v-if="hoveredBar.point.node_unmanaged_nic_bytes > 0" class="traffic-tooltip-row">
              <span><span class="traffic-color-dot" style="display: inline-block; background: #ff4d4f; margin-right: 5px;" />未纳管 3x-ui</span>
              <strong class="mono">{{ formatBytes(hoveredBar.point.node_unmanaged_nic_bytes) }}</strong>
            </div>
            <div class="traffic-tooltip-row">
              <span><span class="traffic-color-dot" style="display: inline-block; background: #fa8c16; margin-right: 5px;" />非节点流量</span>
              <strong class="mono">{{ formatBytes(hoveredBar.point.non_node_total_bytes) }}</strong>
            </div>
            <div class="traffic-tooltip-row" style="color: var(--text-secondary);">
              <span>非节点占比</span>
              <span class="mono">{{ formatPct(hoveredBar.point.non_node_ratio) }}</span>
            </div>
            <div
              v-if="summary.granularity === 'day' && hoveredBar.point.peak_non_node_hour_bytes"
              class="traffic-tooltip-row"
              style="color: var(--text-secondary);"
            >
              <span>最高小时非节点</span>
              <span class="mono">{{ formatBytes(hoveredBar.point.peak_non_node_hour_bytes) }}</span>
            </div>
            <div v-if="summary.granularity === 'hour'" class="traffic-tooltip-hint">
              点击柱子查看该小时 Top 溯源
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- 非节点流量溯源 Top 弹窗 -->
    <div v-if="modalOpen" class="modal-backdrop" @click.self="closeTopModal">
      <div class="modal-box wide traffic-modal-xl">
        <div class="modal-header">
          <div style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap;">
            <h3 class="modal-title">非节点流量溯源 Top</h3>
            <span class="badge badge-info">{{ modalScopeLabel }}</span>
            <button
              v-if="modalHourTS > 0"
              type="button"
              class="btn btn-sm"
              @click="switchToFullRange"
            >
              切回整段（{{ range === '24h' ? '近 24 小时' : '近 7 天' }}）
            </button>
          </div>
          <button type="button" class="btn btn-sm" @click="closeTopModal">关闭</button>
        </div>

        <div v-if="topLoading && !topData" style="color: var(--text-muted); padding: 16px 0;">
          加载溯源明细中...
        </div>

        <template v-else-if="topData">
          <!-- 顶部 4 格摘要 -->
          <div class="summary-strip cols-4" style="margin-bottom: 10px; box-shadow: none; border: 1px solid var(--border-subtle);">
            <div class="summary-item">
              <div class="summary-label">统计范围</div>
              <div class="summary-value" style="font-size: 14px;">{{ modalScopeLabel }}</div>
              <div v-if="topData.detail_clamped_7d" class="summary-sub">7 天外已归档，当前展示近 7 天明细</div>
            </div>
            <div class="summary-item">
              <div class="summary-label">非节点总流量</div>
              <div class="summary-value mono">{{ formatBytes(topData.non_node_total_bytes) }}</div>
              <div class="summary-sub">
                下载 {{ formatBytes(topData.portal_download_bytes) }} · Web {{ formatBytes(topData.portal_web_bytes) }}
              </div>
            </div>
            <div class="summary-item">
              <div class="summary-label">已归因流量 / 占比</div>
              <div class="summary-value mono">
                {{ formatBytes(topData.attributed_bytes) }}
                <span class="badge badge-success">{{ formatPct(topData.attributed_ratio) }}</span>
              </div>
              <div class="summary-sub">含门户埋点 / 反代日志 / Conntrack</div>
            </div>
            <div class="summary-item">
              <div class="summary-label">未归因残差</div>
              <div class="summary-value mono">{{ formatBytes(topData.unattributed_bytes) }}</div>
              <div v-if="topData.unmanaged_raw_bytes > 0" class="summary-sub" style="color: var(--danger);">
                另检出未纳管 3x-ui 原始 {{ formatBytes(topData.unmanaged_raw_bytes) }}
              </div>
            </div>
          </div>

          <!-- 采集层状态与 L3 一行启用提示 -->
          <div class="traffic-layer-strip" style="margin-bottom: 10px;">
            <div style="color: var(--text-secondary);">
              <template v-if="topData.collector.conntrack_active">
                <strong style="color: var(--success);">L3 内核连接追踪运行中</strong>：{{ topData.collector.conntrack_status }}
              </template>
              <template v-else>
                <strong>L3 宿主机连接追踪未开启</strong>（{{ topData.collector.conntrack_status }}）·
                Linux 宿主机执行 <code>sysctl -w net.netfilter.nf_conntrack_acct=1</code> 并赋予 <code>CAP_NET_ADMIN</code> 即可捕获短连接/UDP/SSH 来源 IP。
              </template>
            </div>
          </div>

          <!-- 分类 Tabs -->
          <div class="tabs">
            <button
              v-for="tab in modalTabs"
              :key="tab.key"
              type="button"
              class="tab-btn"
              :class="{ active: modalTab === tab.key }"
              @click="selectModalTab(tab.key)"
            >
              {{ tab.label }}
            </button>
          </div>

          <!-- 明细表格 -->
          <div v-if="topLoading" style="color: var(--text-muted); padding: 14px 0; font-size: 13px;">
            刷新数据中...
          </div>
          <div v-else-if="topData.items.length === 0" style="color: var(--text-muted); padding: 18px 0; text-align: center; font-size: 13px;">
            当前时段该分类下暂无流量明细记录。
          </div>
          <div v-else class="table-wrap">
            <table class="table traffic-top-table">
              <thead>
                <tr>
                  <th style="width: 52px;">排名</th>
                  <th style="width: 19%;">来源 IP</th>
                  <th style="width: 24%;">端口 / 协议或目标路径</th>
                  <th style="width: 14%;">关联账号 / 入站</th>
                  <th style="width: 13%;">收 / 发 / 总流量</th>
                  <th style="width: 12%;">占比</th>
                  <th style="width: 68px;">连接 / 请求</th>
                  <th style="width: 112px;">最近活跃</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="item in topData.items" :key="`${item.rank}-${item.category}-${item.item_key}`">
                  <td class="mono">#{{ item.rank }}</td>
                  <td class="mono traffic-wrap-cell">
                    <template v-if="item.item_key === '__overflow__'">
                      <span class="badge badge-warning">溢出合并桶</span>
                    </template>
                    <template v-else-if="item.item_key === '__other__'">
                      <span class="badge badge-muted">其余低流量</span>
                    </template>
                    <template v-else-if="item.source_ip">
                      <strong>{{ item.source_ip }}</strong>
                    </template>
                    <template v-else>
                      <span style="color: var(--text-muted);">-</span>
                    </template>
                    <div v-if="item.categories && item.categories.length > 0" style="display: flex; gap: 3px; flex-wrap: wrap; margin-top: 3px;">
                      <span v-for="c in item.categories" :key="c" class="badge badge-muted" style="font-size: 10.5px; line-height: 16px;">
                        {{ categoryLabel(c) }}
                      </span>
                    </div>
                  </td>
                  <td class="mono traffic-wrap-cell">
                    <span v-if="item.proto" class="badge badge-purple" style="margin-right: 4px;">
                      {{ item.proto.toUpperCase() }}<template v-if="item.dst_port > 0">:{{ item.dst_port }}</template>
                    </span>
                    <span>{{ item.target || '-' }}</span>
                  </td>
                  <td class="traffic-wrap-cell">
                    <span v-if="item.actor">{{ item.actor }}</span>
                    <span v-else style="color: var(--text-muted);">-</span>
                  </td>
                  <td class="mono" style="white-space: nowrap;">
                    <strong>{{ formatBytes(item.total_bytes) }}</strong>
                    <div style="font-size: 11px; color: var(--text-muted);">
                      ↑{{ formatBytes(item.rx_bytes) }} / ↓{{ formatBytes(item.tx_bytes) }}
                    </div>
                  </td>
                  <td>
                    <div class="traffic-share-cell">
                      <div class="traffic-share-track">
                        <div
                          class="traffic-share-fill"
                          :class="{ 'is-unmanaged': item.category === 'unmanaged_inbound' }"
                          :style="{ width: `${clampSharePercent(item.share_ratio)}%` }"
                        />
                      </div>
                      <span class="mono" style="font-size: 11.5px; min-width: 40px; text-align: right;">
                        {{ formatPct(item.share_ratio) }}
                      </span>
                    </div>
                  </td>
                  <td class="mono">{{ item.conn_count }}</td>
                  <td style="white-space: nowrap; font-size: 12px;">{{ formatTimeShort(item.last_seen_at) }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </template>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { apiGet, apiGetCached, apiPost, peekApiCache } from '../../api/client'
import { showToast } from '../../stores/auth'
import type {
  TrafficManualSampleResponse,
  TrafficNonNodeTopResponse,
  TrafficRangeKey,
  TrafficSeriesPoint,
  TrafficSummaryResponse,
} from '../../types'
import { formatBytes, formatTimeShort } from '../../utils/format'

const rangeOptions: Array<{ key: TrafficRangeKey; label: string }> = [
  { key: '24h', label: '近 24 小时' },
  { key: '7d', label: '近 7 天' },
  { key: '30d', label: '近 30 天' },
  { key: '90d', label: '近 90 天' },
]

const modalTabs = [
  { key: 'source_ip', label: '来源 IP Top' },
  { key: 'unmanaged_inbound', label: '未纳管 3x-ui' },
  { key: 'portal_download,portal_web', label: '门户下载 / Web' },
  { key: 'host_conntrack,proxy_access', label: '宿主机连接 / 反代日志' },
]

const range = ref<TrafficRangeKey>('24h')
const initialCachedSummary = peekApiCache<TrafficSummaryResponse>('/api/admin/traffic/summary?range=24h')
const loading = ref(!initialCachedSummary)
const sampling = ref(false)
const summary = ref<TrafficSummaryResponse | null>(initialCachedSummary || null)
let unmounted = false
const hoveredSlice = ref<string | null>(null)
const hoveredBarIndex = ref<number | null>(null)

const modalOpen = ref(false)
const modalTab = ref<string>('source_ip')
const modalHourTS = ref<number>(0)
const topLoading = ref(false)
const topData = ref<TrafficNonNodeTopResponse | null>(null)

// Request sequencing & abort controllers to prevent out-of-order async overwrites
let summaryReqSeq = 0
let summaryAbortCtrl: AbortController | null = null
let topReqSeq = 0
let topAbortCtrl: AbortController | null = null

// Donut SVG constants
const donutRadius = 78
const donutStroke = 26
const donutCircumference = 2 * Math.PI * donutRadius

// Stacked bar SVG responsive dimensions (1:1 CSS pixel viewBox, zero text squash)
const barStageRef = ref<HTMLElement | null>(null)
const barStageW = ref(640)
const barChartH = 224
const barPad = { top: 14, right: 12, bottom: 26, left: 56 }
const barChartW = computed(() => Math.max(240, Math.round(barStageW.value)))
const plotW = computed(() => Math.max(120, barChartW.value - barPad.left - barPad.right))
const plotH = barChartH - barPad.top - barPad.bottom

let resizeObserver: ResizeObserver | null = null

function attachBarStageObserver() {
  if (resizeObserver) {
    resizeObserver.disconnect()
    resizeObserver = null
  }
  const el = barStageRef.value
  if (!el) return
  const update = () => {
    const w = el.clientWidth
    if (w > 0) barStageW.value = w
  }
  update()
  if (typeof ResizeObserver !== 'undefined') {
    resizeObserver = new ResizeObserver(update)
    resizeObserver.observe(el)
  }
}

watch(barStageRef, () => {
  attachBarStageObserver()
})

function safeNonNeg(val: number | undefined | null): number {
  return typeof val === 'number' && Number.isFinite(val) && val > 0 ? val : 0
}

function clampSharePercent(ratio: number | undefined | null): number {
  const r = safeNonNeg(ratio)
  return Math.max(0, Math.min(100, Math.round(r * 100)))
}

const nicSourceLabel = computed(() => {
  const src = summary.value?.collector.nic_source
  if (src === '3x-ui') return '3x-ui 整机网卡'
  if (src === 'proc_net_dev') return 'Linux /proc/net/dev'
  return '暂不可用'
})

const nicSourceBadgeClass = computed(() => {
  const src = summary.value?.collector.nic_source
  if (src === '3x-ui' || src === 'proc_net_dev') return 'badge-success'
  return 'badge-warning'
})

const donutDisplayTotal = computed(() => {
  if (!summary.value) return 0
  const p = summary.value.pie
  const nic = safeNonNeg(p.nic_total_bytes)
  if (nic > 0) return nic
  return safeNonNeg(p.node_managed_nic_bytes) + safeNonNeg(p.node_unmanaged_nic_bytes) + safeNonNeg(p.non_node_total_bytes)
})

const donutTotalText = computed(() => formatBytes(donutDisplayTotal.value))

const legendItems = computed(() => {
  if (!summary.value) return []
  const p = summary.value.pie
  const managed = safeNonNeg(p.node_managed_nic_bytes)
  const unmanaged = safeNonNeg(p.node_unmanaged_nic_bytes)
  const nonNode = safeNonNeg(p.non_node_total_bytes)
  const total = managed + unmanaged + nonNode
  const ratioOf = (v: number) => (total > 0 ? v / total : 0)
  const items: Array<{ key: string; label: string; bytes: number; ratio: number; color: string; clickable: boolean }> = [
    {
      key: 'managed',
      label: '门户节点流量',
      bytes: managed,
      ratio: ratioOf(managed),
      color: '#1677ff',
      clickable: false,
    },
  ]
  if (unmanaged > 0) {
    items.push({
      key: 'unmanaged',
      label: '未纳管 3x-ui 流量',
      bytes: unmanaged,
      ratio: ratioOf(unmanaged),
      color: '#ff4d4f',
      clickable: true,
    })
  }
  items.push({
    key: 'non_node',
    label: '非节点流量',
    bytes: nonNode,
    ratio: ratioOf(nonNode),
    color: '#fa8c16',
    clickable: true,
  })
  return items
})

const donutSegments = computed(() => {
  const items = legendItems.value.filter((i) => i.bytes > 0)
  if (items.length === 0) return []
  const C = donutCircumference
  if (items.length === 1) {
    return [{ ...items[0], length: C, gap: 0, offset: 0 }]
  }

  // Ensure every non-zero slice has at least minArc visibility while keeping sum(lengths) === C
  const minArc = Math.min(3, C / items.length)
  const lengths = items.map((item) => Math.max(0, item.ratio) * C)
  let deficit = 0
  let reducible = 0
  for (let i = 0; i < lengths.length; i++) {
    if (lengths[i] < minArc) {
      deficit += minArc - lengths[i]
      lengths[i] = minArc
    } else {
      reducible += lengths[i] - minArc
    }
  }
  if (deficit > 0 && reducible > 0) {
    const deductRatio = Math.min(1, deficit / reducible)
    for (let i = 0; i < lengths.length; i++) {
      if (lengths[i] > minArc) {
        lengths[i] -= (lengths[i] - minArc) * deductRatio
      }
    }
  }

  // Final normalization pass so cumulative offset never wraps past C
  const sum = lengths.reduce((acc, v) => acc + v, 0)
  const scale = sum > 0 ? C / sum : 0
  let offset = 0
  return items.map((item, idx) => {
    const rawLen = idx === items.length - 1 ? Math.max(0, C - offset) : lengths[idx] * scale
    const length = Math.max(0, Math.min(C, rawLen))
    const gap = Math.max(0, C - length)
    const seg = { ...item, length, gap, offset }
    offset += length
    return seg
  })
})

const maxBucketTotal = computed(() => {
  const pts = summary.value?.series || []
  let m = 0
  for (const pt of pts) {
    const sum = safeNonNeg(pt.node_managed_nic_bytes) + safeNonNeg(pt.node_unmanaged_nic_bytes) + safeNonNeg(pt.non_node_total_bytes)
    if (sum > m) m = sum
  }
  return m
})

const yTicks = computed(() => {
  const maxVal = maxBucketTotal.value
  if (maxVal <= 0) {
    return [
      { y: barPad.top + plotH, label: '0 B' },
      { y: barPad.top + plotH / 2, label: '-' },
      { y: barPad.top, label: '-' },
    ]
  }
  return [
    { y: barPad.top + plotH, label: '0 B' },
    { y: barPad.top + plotH / 2, label: formatBytes(maxVal / 2) },
    { y: barPad.top, label: formatBytes(maxVal) },
  ]
})

const chartBars = computed(() => {
  const pts = summary.value?.series || []
  const count = pts.length
  if (count === 0) return []
  const maxVal = maxBucketTotal.value || 1
  const slotW = plotW.value / count
  const barW = Math.max(1.2, Math.min(20, slotW * (count > 80 ? 0.72 : 0.62)))
  const baseY = barPad.top + plotH

  return pts.map((pt, idx) => {
    const slotX = barPad.left + idx * slotW
    const x = slotX + (slotW - barW) / 2
    const managedVal = safeNonNeg(pt.node_managed_nic_bytes)
    const unmanagedVal = safeNonNeg(pt.node_unmanaged_nic_bytes)
    const nonNodeVal = safeNonNeg(pt.non_node_total_bytes)

    let managedH = managedVal > 0 ? Math.max(1, (managedVal / maxVal) * plotH) : 0
    let unmanagedH = unmanagedVal > 0 ? Math.max(1, (unmanagedVal / maxVal) * plotH) : 0
    let nonNodeH = nonNodeVal > 0 ? Math.max(1, (nonNodeVal / maxVal) * plotH) : 0

    // Prevent min-1px clamping from pushing stacked total above plotH
    const totalH = managedH + unmanagedH + nonNodeH
    if (totalH > plotH && totalH > 0) {
      const k = plotH / totalH
      managedH *= k
      unmanagedH *= k
      nonNodeH *= k
    }

    const managedY = baseY - managedH
    const unmanagedY = managedY - unmanagedH
    const nonNodeY = Math.max(barPad.top, unmanagedY - nonNodeH)

    return {
      point: pt,
      slotX,
      slotW,
      x,
      w: barW,
      managedY,
      managedH,
      unmanagedY,
      unmanagedH,
      nonNodeY,
      nonNodeH,
    }
  })
})

const xTicks = computed(() => {
  const bars = chartBars.value
  const n = bars.length
  if (n === 0) return []
  const minGapPx = summary.value?.granularity === 'hour' && range.value === '7d' ? 92 : 62
  const maxTicks = Math.max(2, Math.min(6, Math.floor(plotW.value / minGapPx) + 1))
  const step = Math.max(1, Math.ceil((n - 1) / Math.max(1, maxTicks - 1)))

  const indices: number[] = []
  for (let i = 0; i < n; i += step) {
    indices.push(i)
  }
  const lastIdx = n - 1
  if (indices[indices.length - 1] !== lastIdx) {
    const prevX = bars[indices[indices.length - 1]].slotX + bars[indices[indices.length - 1]].slotW / 2
    const lastX = bars[lastIdx].slotX + bars[lastIdx].slotW / 2
    if (lastX - prevX < minGapPx * 0.85 && indices.length > 1) {
      indices[indices.length - 1] = lastIdx
    } else if (lastX - prevX >= minGapPx * 0.7) {
      indices.push(lastIdx)
    }
  }

  return indices.map((i, idx) => {
    const centerX = bars[i].slotX + bars[i].slotW / 2
    let anchor: 'start' | 'middle' | 'end' = 'middle'
    let x = centerX
    if (idx === 0 && centerX - barPad.left < minGapPx * 0.45) {
      anchor = 'start'
      x = barPad.left
    } else if (idx === indices.length - 1 && barChartW.value - barPad.right - centerX < minGapPx * 0.45) {
      anchor = 'end'
      x = barChartW.value - barPad.right
    }
    return {
      index: i,
      x,
      anchor,
      label: formatXAxisLabel(bars[i].point),
    }
  })
})

const hoveredBar = computed(() => {
  if (hoveredBarIndex.value === null) return null
  return chartBars.value[hoveredBarIndex.value] || null
})

const tooltipStyle = computed(() => {
  const bar = hoveredBar.value
  if (!bar) return {}
  const stageW = barChartW.value
  const tipW = Math.min(228, Math.max(170, stageW - 8))
  const barCenter = bar.slotX + bar.slotW / 2
  const preferRight = barCenter < stageW * 0.52
  const rawLeft = preferRight ? barCenter + 12 : barCenter - tipW - 12
  const clampedLeft = Math.max(4, Math.min(stageW - tipW - 4, Math.round(rawLeft)))
  return {
    left: `${clampedLeft}px`,
    width: `${tipW}px`,
  }
})

const modalScopeLabel = computed(() => {
  if (modalHourTS.value > 0) {
    return `单小时 ${formatHourWindow(modalHourTS.value)}`
  }
  if (range.value === '24h') return '近 24 小时'
  return '近 7 天'
})

function formatPct(ratio: number | undefined): string {
  const safe = typeof ratio === 'number' && Number.isFinite(ratio) && ratio > 0 ? ratio : 0
  const val = safe * 100
  return `${val >= 10 ? val.toFixed(1) : val.toFixed(2)}%`
}

function formatXAxisLabel(pt: TrafficSeriesPoint): string {
  if (summary.value?.granularity === 'day') {
    return pt.label
  }
  const d = new Date(pt.ts * 1000)
  if (Number.isNaN(d.getTime())) return pt.label
  if (range.value === '24h') {
    return d.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
  }
  return `${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')} ${String(d.getHours()).padStart(2, '0')}时`
}

function formatHourWindow(hourTS: number): string {
  const d = new Date(hourTS * 1000)
  if (Number.isNaN(d.getTime())) return '-'
  const m = String(d.getMonth() + 1).padStart(2, '0')
  const day = String(d.getDate()).padStart(2, '0')
  const hh = String(d.getHours()).padStart(2, '0')
  return `${m}-${day} ${hh}:00 ~ ${hh}:59`
}

function formatBucketTitle(pt: TrafficSeriesPoint): string {
  if (summary.value?.granularity === 'day') {
    return pt.day_date || pt.label
  }
  return formatHourWindow(pt.ts)
}

function categoryLabel(cat: string): string {
  switch (cat) {
    case 'unmanaged_inbound':
      return '未纳管 3x-ui'
    case 'portal_download':
      return '门户下载'
    case 'portal_web':
      return '门户 Web'
    case 'proxy_access':
      return '反代日志'
    case 'host_conntrack':
      return '宿主机连接'
    default:
      return cat
  }
}

async function loadSummary(force = false) {
  if (summaryAbortCtrl) {
    summaryAbortCtrl.abort()
  }
  const ctrl = new AbortController()
  summaryAbortCtrl = ctrl
  const seq = ++summaryReqSeq
  const reqRange = range.value
  const url = `/api/admin/traffic/summary?range=${reqRange}`

  if (!force) {
    const cached = peekApiCache<TrafficSummaryResponse>(url)
    if (cached) {
      summary.value = cached
      loading.value = false
    } else if (!summary.value) {
      loading.value = true
    }
  } else {
    loading.value = true
  }

  try {
    const res = await apiGetCached<TrafficSummaryResponse>(url, {
      force,
      signal: ctrl.signal,
      onRevalidate: (fresh) => {
        if (unmounted || seq !== summaryReqSeq) return
        summary.value = fresh
      },
    })
    if (unmounted || seq !== summaryReqSeq) return
    summary.value = res
    hoveredBarIndex.value = null
  } catch (err: any) {
    if (err?.name === 'AbortError' || seq !== summaryReqSeq) return
    showToast(err?.message || '加载网卡流量监控失败', 'error')
  } finally {
    if (seq === summaryReqSeq) {
      loading.value = false
    }
  }
}

async function selectRange(next: TrafficRangeKey) {
  if (range.value === next) return
  range.value = next
  hoveredBarIndex.value = null
  await loadSummary()
}

async function onSampleNow() {
  sampling.value = true
  try {
    const res = await apiPost<TrafficManualSampleResponse>('/api/admin/traffic/sample')
    if (res.throttled) {
      showToast(res.message || '采样冷却中，已返回最新状态', 'info')
    } else {
      showToast('流量采样完成')
    }
    await loadSummary(true)
    if (modalOpen.value) {
      await loadTopData()
    }
  } catch (err: any) {
    showToast(err?.message || '立即采样失败', 'error')
  } finally {
    sampling.value = false
  }
}

function onSliceClick(sliceKey: string) {
  if (sliceKey === 'non_node') {
    openTopModal('source_ip', 0)
  } else if (sliceKey === 'unmanaged') {
    openTopModal('unmanaged_inbound', 0)
  }
}

function onBarClick(pt: TrafficSeriesPoint) {
  if (summary.value?.granularity !== 'hour' || !pt.ts) return
  openTopModal('source_ip', pt.ts)
}

function closeTopModal() {
  modalOpen.value = false
  if (topAbortCtrl) {
    topAbortCtrl.abort()
    topAbortCtrl = null
  }
  topReqSeq++
  topLoading.value = false
}

async function openTopModal(tab: string, hourTS: number) {
  modalTab.value = tab
  modalHourTS.value = hourTS
  modalOpen.value = true
  await loadTopData()
}

async function selectModalTab(tab: string) {
  if (modalTab.value === tab && topData.value && !topLoading.value) return
  modalTab.value = tab
  await loadTopData()
}

async function switchToFullRange() {
  modalHourTS.value = 0
  await loadTopData()
}

async function loadTopData() {
  if (topAbortCtrl) {
    topAbortCtrl.abort()
  }
  const ctrl = new AbortController()
  topAbortCtrl = ctrl
  const seq = ++topReqSeq

  topLoading.value = true
  try {
    const params = new URLSearchParams()
    params.set('range', range.value === '24h' ? '24h' : '7d')
    params.set('category', modalTab.value)
    params.set('limit', '30')
    if (modalHourTS.value > 0) {
      params.set('hour_ts', String(modalHourTS.value))
    }
    const res = await apiGet<TrafficNonNodeTopResponse>(`/api/admin/traffic/non-node/top?${params.toString()}`, {
      signal: ctrl.signal,
    })
    if (seq !== topReqSeq || !modalOpen.value) return
    topData.value = res
  } catch (err: any) {
    if (err?.name === 'AbortError' || seq !== topReqSeq || !modalOpen.value) return
    showToast(err?.message || '加载非节点溯源明细失败', 'error')
  } finally {
    if (seq === topReqSeq) {
      topLoading.value = false
    }
  }
}

onMounted(() => {
  attachBarStageObserver()
  void loadSummary()
})

onBeforeUnmount(() => {
  unmounted = true
  if (resizeObserver) {
    resizeObserver.disconnect()
    resizeObserver = null
  }
  if (summaryAbortCtrl) {
    summaryAbortCtrl.abort()
    summaryAbortCtrl = null
  }
  if (topAbortCtrl) {
    topAbortCtrl.abort()
    topAbortCtrl = null
  }
})
</script>
