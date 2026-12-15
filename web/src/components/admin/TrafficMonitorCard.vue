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
                :stroke-dasharray="`${seg.length} ${donutCircumference - seg.length}`"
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
            <div class="traffic-donut-total mono">
              {{ formatBytes(donutDisplayTotal) }}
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

        <div class="traffic-bar-stage" @mouseleave="hoveredBarIndex = null">
          <svg
            class="traffic-bar-svg"
            :viewBox="`0 0 ${barChartW} ${barChartH}`"
            preserveAspectRatio="none"
            role="img"
            aria-label="节点与非节点堆叠柱状图"
          >
            <!-- 水平网格线与 Y 轴刻度 -->
            <g v-for="tick in yTicks" :key="tick.label">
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
                text-anchor="middle"
                fill="var(--text-muted)"
                font-size="10.5"
                class="mono"
              >
                {{ xt.label }}
              </text>
            </g>
          </svg>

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
    <div v-if="modalOpen" class="modal-backdrop" @click.self="modalOpen = false">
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
              切回整段（{{ range === '7d' ? '近 7 天' : '近 24 小时' }}）
            </button>
          </div>
          <button type="button" class="btn btn-sm" @click="modalOpen = false">关闭</button>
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
            <table class="table">
              <thead>
                <tr>
                  <th style="width: 54px;">排名</th>
                  <th>来源 IP</th>
                  <th>端口 / 协议或目标路径</th>
                  <th>关联账号 / 入站</th>
                  <th>收 / 发 / 总流量</th>
                  <th>占比</th>
                  <th>连接 / 请求</th>
                  <th>最近活跃</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="item in topData.items" :key="`${item.category}-${item.item_key}`">
                  <td class="mono">#{{ item.rank }}</td>
                  <td class="mono">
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
                  <td class="mono" style="max-width: 240px; word-break: break-word;">
                    <span v-if="item.proto" class="badge badge-purple" style="margin-right: 4px;">
                      {{ item.proto.toUpperCase() }}<template v-if="item.dst_port > 0">:{{ item.dst_port }}</template>
                    </span>
                    <span>{{ item.target || '-' }}</span>
                  </td>
                  <td>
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
                          :style="{ width: `${Math.min(100, Math.round(item.share_ratio * 100))}%` }"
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
import { computed, onMounted, ref } from 'vue'
import { apiGet, apiPost } from '../../api/client'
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
const loading = ref(true)
const sampling = ref(false)
const summary = ref<TrafficSummaryResponse | null>(null)
const hoveredSlice = ref<string | null>(null)
const hoveredBarIndex = ref<number | null>(null)

const modalOpen = ref(false)
const modalTab = ref<string>('source_ip')
const modalHourTS = ref<number>(0)
const topLoading = ref(false)
const topData = ref<TrafficNonNodeTopResponse | null>(null)

// Donut SVG constants
const donutRadius = 78
const donutStroke = 26
const donutCircumference = 2 * Math.PI * donutRadius

// Stacked bar SVG constants
const barChartW = 640
const barChartH = 224
const barPad = { top: 14, right: 10, bottom: 26, left: 56 }
const plotW = barChartW - barPad.left - barPad.right
const plotH = barChartH - barPad.top - barPad.bottom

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
  if (p.nic_total_bytes > 0) return p.nic_total_bytes
  return p.node_managed_nic_bytes + p.node_unmanaged_nic_bytes + p.non_node_total_bytes
})

const legendItems = computed(() => {
  if (!summary.value) return []
  const p = summary.value.pie
  const total = p.node_managed_nic_bytes + p.node_unmanaged_nic_bytes + p.non_node_total_bytes
  const ratioOf = (v: number) => (total > 0 ? v / total : 0)
  const items: Array<{ key: string; label: string; bytes: number; ratio: number; color: string; clickable: boolean }> = [
    {
      key: 'managed',
      label: '门户节点流量',
      bytes: p.node_managed_nic_bytes,
      ratio: ratioOf(p.node_managed_nic_bytes),
      color: '#1677ff',
      clickable: false,
    },
  ]
  if (p.node_unmanaged_nic_bytes > 0) {
    items.push({
      key: 'unmanaged',
      label: '未纳管 3x-ui 流量',
      bytes: p.node_unmanaged_nic_bytes,
      ratio: ratioOf(p.node_unmanaged_nic_bytes),
      color: '#ff4d4f',
      clickable: true,
    })
  }
  items.push({
    key: 'non_node',
    label: '非节点流量',
    bytes: p.non_node_total_bytes,
    ratio: ratioOf(p.non_node_total_bytes),
    color: '#fa8c16',
    clickable: true,
  })
  return items
})

const donutSegments = computed(() => {
  const items = legendItems.value.filter((i) => i.bytes > 0)
  let offset = 0
  return items.map((item) => {
    const length = Math.max(2, item.ratio * donutCircumference)
    const seg = { ...item, length, offset }
    offset += length
    return seg
  })
})

const maxBucketTotal = computed(() => {
  const pts = summary.value?.series || []
  let m = 0
  for (const pt of pts) {
    const sum = pt.node_managed_nic_bytes + pt.node_unmanaged_nic_bytes + pt.non_node_total_bytes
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
  const slotW = plotW / count
  const barW = Math.max(1.5, Math.min(20, slotW * (count > 80 ? 0.72 : 0.62)))
  const baseY = barPad.top + plotH

  return pts.map((pt, idx) => {
    const slotX = barPad.left + idx * slotW
    const x = slotX + (slotW - barW) / 2
    const managedH = pt.node_managed_nic_bytes > 0 ? Math.max(1, (pt.node_managed_nic_bytes / maxVal) * plotH) : 0
    const unmanagedH = pt.node_unmanaged_nic_bytes > 0 ? Math.max(1, (pt.node_unmanaged_nic_bytes / maxVal) * plotH) : 0
    const nonNodeH = pt.non_node_total_bytes > 0 ? Math.max(1, (pt.non_node_total_bytes / maxVal) * plotH) : 0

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
  const desired = 6
  const step = Math.max(1, Math.floor((n - 1) / (desired - 1)))
  const out: Array<{ index: number; x: number; label: string }> = []
  for (let i = 0; i < n; i += step) {
    out.push({
      index: i,
      x: bars[i].slotX + bars[i].slotW / 2,
      label: formatXAxisLabel(bars[i].point),
    })
  }
  if (out.length > 0 && out[out.length - 1].index !== n - 1 && n - 1 - out[out.length - 1].index >= Math.floor(step / 2)) {
    out.push({
      index: n - 1,
      x: bars[n - 1].slotX + bars[n - 1].slotW / 2,
      label: formatXAxisLabel(bars[n - 1].point),
    })
  }
  return out
})

const hoveredBar = computed(() => {
  if (hoveredBarIndex.value === null) return null
  return chartBars.value[hoveredBarIndex.value] || null
})

const tooltipStyle = computed(() => {
  if (hoveredBarIndex.value === null || chartBars.value.length === 0) return {}
  const ratio = hoveredBarIndex.value / Math.max(1, chartBars.value.length - 1)
  if (ratio > 0.55) {
    return { right: `${Math.max(4, Math.round((1 - ratio) * 78))}%` }
  }
  return { left: `${Math.max(8, Math.round(ratio * 78))}%` }
})

const modalScopeLabel = computed(() => {
  if (modalHourTS.value > 0) {
    return `单小时 ${formatHourWindow(modalHourTS.value)}`
  }
  if (range.value === '24h') return '近 24 小时'
  return '近 7 天'
})

function formatPct(ratio: number | undefined): string {
  const val = (ratio || 0) * 100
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

async function loadSummary() {
  loading.value = true
  try {
    summary.value = await apiGet<TrafficSummaryResponse>(`/api/admin/traffic/summary?range=${range.value}`)
  } catch (err: any) {
    showToast(err?.message || '加载网卡流量监控失败', 'error')
  } finally {
    loading.value = false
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
    await loadSummary()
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

async function openTopModal(tab: string, hourTS: number) {
  modalTab.value = tab
  modalHourTS.value = hourTS
  modalOpen.value = true
  await loadTopData()
}

async function selectModalTab(tab: string) {
  modalTab.value = tab
  await loadTopData()
}

async function switchToFullRange() {
  modalHourTS.value = 0
  await loadTopData()
}

async function loadTopData() {
  topLoading.value = true
  try {
    const params = new URLSearchParams()
    params.set('range', range.value === '24h' ? '24h' : '7d')
    params.set('category', modalTab.value)
    params.set('limit', '30')
    if (modalHourTS.value > 0) {
      params.set('hour_ts', String(modalHourTS.value))
    }
    topData.value = await apiGet<TrafficNonNodeTopResponse>(`/api/admin/traffic/non-node/top?${params.toString()}`)
  } catch (err: any) {
    showToast(err?.message || '加载非节点溯源明细失败', 'error')
  } finally {
    topLoading.value = false
  }
}

onMounted(loadSummary)
</script>
