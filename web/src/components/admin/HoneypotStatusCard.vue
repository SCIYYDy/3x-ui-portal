<template>
  <div class="card honeypot-card">
    <!-- 顶栏：标题、运行状态徽章、CF 白名单与刷新操作 -->
    <div class="card-header">
      <div>
        <div class="honeypot-title-row">
          <h3 class="card-title">宿主机端口扫描蜜罐（nftables）</h3>
          <span class="badge" :class="stateBadgeClass">
            <span class="honeypot-status-dot" :class="stateDotClass" />
            {{ stateLabel }}
          </span>
          <span v-if="isReadableState" class="badge" :class="status?.cf_whitelist_enabled ? 'badge-info' : 'badge-muted'">
            CF 白名单：{{ status?.cf_whitelist_enabled ? '已启用' : '未启用' }}
          </span>
          <span v-if="isReadableState && status" class="badge badge-muted">
            白名单 {{ status.whitelist_count }} 条
          </span>
        </div>
        <div class="form-hint">
          <template v-if="isReadableState && status">
            <span>隔离表 <code class="mono">{{ status.nft_table }}</code></span>
            <span v-if="status.host_hostname"> · 宿主机 <code class="mono">{{ status.host_hostname }}</code></span>
            <span v-if="status.generated_at"> · 最近快照：{{ formatTimeShort(status.generated_at) }}</span>
            <span> · 仅只读展示（不操作宿主机防火墙）</span>
          </template>
          <template v-else>
            端口扫描拦截与封禁由宿主机 Linux 内核 <code class="mono">nftables</code> 执行，本门户以非 root（UID 10001）运行、不对防火墙执行任何写操作，蜜罐卡片无需额外权限，仅读取只读快照 JSON
          </template>
        </div>
      </div>

      <div class="btn-group">
        <button type="button" class="btn btn-sm" :class="status?.state === 'not_configured' ? 'btn-primary' : ''" :disabled="loading" @click="refreshNow">
          {{ loading ? '检测中...' : (status?.state === 'not_configured' ? '我已运行脚本，立即刷新检测' : '刷新状态') }}
        </button>
      </div>
    </div>

    <!-- 首次加载中 -->
    <div v-if="loading && !status" style="color: var(--text-muted); font-size: 13px; padding: 8px 0;">
      正在检测宿主机蜜罐快照状态...
    </div>

    <!-- 未开启态（not_configured）：清晰引导管理员去哪里执行哪条脚本 -->
    <template v-else-if="status && status.state === 'not_configured'">
      <div class="honeypot-guide-box">
        <div class="honeypot-guide-head">
          <div class="honeypot-guide-title">宿主机端口扫描蜜罐尚未启用</div>
          <p class="honeypot-guide-desc">
            为遵守最小权限原则，蜜罐功能不向 <code>3x-ui-portal</code> 申请任何额外权限（门户以非 root UID 10001 运行，也不执行任何宿主机防火墙写入操作）。
            请在宿主机终端运行仓库内置交互式脚本
            <a :href="status.setup_guide.script_url" target="_blank" rel="noopener noreferrer" class="mono">
              {{ status.setup_guide.script_repo_path }}
            </a>
            完成安全检测与配置；启用后门户会自动从只读快照路径
            <code class="mono">{{ status.status_path }}</code>
            加载防护统计与扫描源 IP 榜单。
          </p>
        </div>

        <div class="honeypot-cmd-grid">
          <div class="honeypot-cmd-block">
            <div class="honeypot-cmd-label">
              <span>方式一：宿主机一键下载并交互式配置（推荐）</span>
              <button
                type="button"
                class="btn btn-sm btn-outline-primary"
                @click="onCopyCommand(status.setup_guide.quick_start_command, '一键部署命令')"
              >
                复制命令
              </button>
            </div>
            <pre class="honeypot-cmd-pre mono">{{ status.setup_guide.quick_start_command }}</pre>
          </div>

          <div class="honeypot-cmd-block">
            <div class="honeypot-cmd-label">
              <span>方式二：在已克隆的仓库目录中直接运行（支持 <code>--dry-run</code> 预演）</span>
              <button
                type="button"
                class="btn btn-sm"
                @click="onCopyCommand(status.setup_guide.local_run_command, '本地运行命令')"
              >
                复制命令
              </button>
            </div>
            <pre class="honeypot-cmd-pre mono">{{ status.setup_guide.local_run_command }}</pre>
          </div>
        </div>

        <div class="honeypot-guide-notes">
          <div><strong>防自锁前置安全检测：</strong>{{ status.setup_guide.safety_note }}</div>
          <div><strong>只读快照自动对接：</strong>{{ status.setup_guide.docker_mount_hint }}</div>
        </div>
      </div>
    </template>

    <!-- 异常态（invalid）：友好中文错误提示，绝不崩溃 -->
    <template v-else-if="status && status.state === 'invalid'">
      <div class="honeypot-alert is-danger">
        <div class="honeypot-alert-title">蜜罐快照文件校验失败</div>
        <div class="honeypot-alert-body">
          {{ status.message || '只读快照文件损坏或不符合安全校验规则。' }}
          <div class="form-hint" style="margin-top: 6px;">
            监测路径：<code class="mono">{{ status.status_path }}</code> ·
            请在宿主机执行 <code class="mono">sudo bash scripts/honeypot-nft.sh export</code> 重新原子导出快照，然后点击右上角「刷新状态」。
          </div>
        </div>
      </div>
    </template>

    <!-- 已开启态（active / stale） -->
    <template v-else-if="status && isReadableState">
      <!-- 陈旧警告条 -->
      <div v-if="status.state === 'stale'" class="honeypot-alert is-warning">
        <div class="honeypot-alert-title">快照已陈旧（距今约 {{ formatDurationHuman(status.age_seconds || 0) }}）</div>
        <div class="honeypot-alert-body">
          {{ status.warning || '请检查宿主机 xui-honeypot-export.timer 或 cron 定时导出任务是否正常运行。' }}
        </div>
      </div>

      <!-- 生效诱饵端口标签行 -->
      <div class="honeypot-ports-strip">
        <span class="honeypot-ports-label">生效诱饵端口：</span>
        <div class="honeypot-ports-tags">
          <span
            v-for="bp in status.bait_ports"
            :key="bp.port"
            class="badge"
            :class="bp.hits > 0 ? 'badge-warning' : 'badge-muted'"
            :title="`TCP/${bp.port} (${bp.service}) · 命中 ${bp.hits} 次 · 丢弃 ${formatBytes(bp.bytes)}`"
          >
            {{ bp.port }} ({{ bp.service }})
          </span>
          <span v-if="status.bait_ports.length === 0" class="badge badge-muted">暂无诱饵端口</span>
        </div>
      </div>

      <!-- 4 列紧凑指标条 -->
      <div class="grid-4 honeypot-kpi-grid">
        <div class="honeypot-kpi-cell">
          <div class="honeypot-kpi-label">当前封禁黑名单 IP</div>
          <div class="honeypot-kpi-value mono">{{ formatNumber(status.active_ban_count) }}</div>
          <div class="honeypot-kpi-sub">
            容量上限 {{ formatNumber(status.max_entries || 65536) }}
          </div>
        </div>

        <div class="honeypot-kpi-cell">
          <div class="honeypot-kpi-label">诱饵端口总数</div>
          <div class="honeypot-kpi-value mono">{{ status.bait_ports.length }}</div>
          <div class="honeypot-kpi-sub">
            单次封禁 {{ formatDurationHuman(status.ban_timeout_seconds || 86400) }}
          </div>
        </div>

        <div class="honeypot-kpi-cell">
          <div class="honeypot-kpi-label">累计静默拦截扫描包</div>
          <div class="honeypot-kpi-value mono">{{ formatNumber(status.dropped_packets_total) }}</div>
          <div class="honeypot-kpi-sub">含首次触碰与后续静默丢弃</div>
        </div>

        <div class="honeypot-kpi-cell">
          <div class="honeypot-kpi-label">累计丢弃扫描流量</div>
          <div class="honeypot-kpi-value mono">{{ formatBytes(status.dropped_bytes_total) }}</div>
          <div class="honeypot-kpi-sub">内核 nftables 直接 Drop</div>
        </div>
      </div>

      <!-- 诱饵端口命中分布图（纯原生 SVG 横向柱状图） -->
      <div class="honeypot-chart-panel">
        <div class="honeypot-section-header">
          <span class="honeypot-section-title">诱饵端口命中分布</span>
          <span class="form-hint" style="margin-top: 0;">
            总触发命中 {{ formatNumber(totalBaitHits) }} 次
          </span>
        </div>

        <div v-if="status.bait_ports.length === 0 || totalBaitHits === 0" class="honeypot-empty-chart">
          各诱饵端口均已开启监听拦截，当前累计命中 0 次（暂无扫描器触碰诱饵端口）。
        </div>

        <div v-else class="honeypot-svg-wrap">
          <svg
            class="honeypot-hbar-svg"
            :viewBox="`0 0 ${chartW} ${chartH}`"
            :style="{ height: `${chartH}px` }"
            role="img"
            aria-label="诱饵端口命中分布横向柱状图"
          >
            <g v-for="(row, idx) in chartRows" :key="row.port">
              <!-- 左侧端口标签 -->
              <text
                x="0"
                :y="row.y + 15"
                fill="var(--text)"
                font-size="12"
                font-weight="500"
                class="mono"
              >
                {{ row.label }}
              </text>

              <!-- 轨道背景 -->
              <rect
                :x="barStartX"
                :y="row.y + 4"
                :width="barTrackW"
                height="14"
                rx="7"
                fill="var(--surface-muted)"
              />

              <!-- 命中比例填充条 -->
              <rect
                v-if="row.fillW > 0"
                :x="barStartX"
                :y="row.y + 4"
                :width="row.fillW"
                height="14"
                rx="7"
                :fill="idx === 0 ? '#fa8c16' : '#1677ff'"
              >
                <title>TCP/{{ row.port }} ({{ row.service }}): {{ row.hits }} 次 ({{ row.pctText }})</title>
              </rect>

              <!-- 右侧数值与占比 -->
              <text
                :x="chartW"
                :y="row.y + 15"
                text-anchor="end"
                fill="var(--text-secondary)"
                font-size="11.5"
                class="mono"
              >
                {{ row.valueText }}
              </text>
            </g>
          </svg>
        </div>
      </div>

      <!-- Top 扫描来源 IP 表格 -->
      <div class="honeypot-table-section">
        <div class="table-toolbar" style="margin-bottom: 10px;">
          <div class="table-toolbar-left">
            <span class="honeypot-section-title">Top 封禁扫描源 IP</span>
            <span class="badge badge-muted mono">
              显示 {{ status.banned_ips.length }} / 匹配 {{ status.total_matched_ips }}
            </span>
          </div>

          <div class="table-toolbar-right">
            <div class="search-input-wrap">
              <span class="search-input-icon" aria-hidden="true">
                <svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                  <circle cx="11" cy="11" r="8" />
                  <line x1="21" y1="21" x2="16.65" y2="16.65" />
                </svg>
              </span>
              <input
                v-model="searchQuery"
                type="text"
                class="input search-input"
                placeholder="按 IP / IPv6 关键词筛选..."
                @input="onSearchInput"
                @keyup.enter="refreshNow"
              />
            </div>

            <div class="traffic-range-group" role="tablist" aria-label="展示条数">
              <button
                type="button"
                class="traffic-range-btn"
                :class="{ active: limit === 20 }"
                @click="setLimit(20)"
              >
                Top 20
              </button>
              <button
                type="button"
                class="traffic-range-btn"
                :class="{ active: limit === 50 }"
                @click="setLimit(50)"
              >
                Top 50
              </button>
            </div>
          </div>
        </div>

        <div v-if="status.banned_ips.length === 0" class="honeypot-empty-table">
          <template v-if="searchQuery.trim()">
            未找到匹配「{{ searchQuery.trim() }}」的封禁来源 IP。
          </template>
          <template v-else>
            当前黑名单为空，尚无被封禁的扫描来源 IP。
          </template>
        </div>

        <div v-else class="table-wrap">
          <table class="table honeypot-ip-table">
            <thead>
              <tr>
                <th style="width: 60px;">排名</th>
                <th>来源 IP</th>
                <th style="width: 82px;">协议族</th>
                <th style="width: 96px;">命中次数</th>
                <th style="width: 108px;">丢弃字节</th>
                <th style="width: 124px;">剩余封禁</th>
                <th style="width: 132px; text-align: right;">宿主机解封</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(item, idx) in status.banned_ips" :key="`${item.family}-${item.ip}`">
                <td class="mono" style="color: var(--text-muted);">#{{ idx + 1 }}</td>
                <td class="mono honeypot-ip-cell">{{ item.ip }}</td>
                <td>
                  <span class="badge" :class="item.family === 'ipv6' ? 'badge-purple' : 'badge-info'">
                    {{ item.family === 'ipv6' ? 'IPv6' : 'IPv4' }}
                  </span>
                </td>
                <td class="mono">{{ formatNumber(item.hits) }}</td>
                <td class="mono">{{ formatBytes(item.bytes) }}</td>
                <td class="mono">{{ formatCountdown(item.expires_in_seconds) }}</td>
                <td style="text-align: right;">
                  <button
                    type="button"
                    class="btn btn-sm"
                    :title="`复制宿主机解封命令：${buildUnbanCommand(item.ip)}`"
                    @click="onCopyUnban(item.ip)"
                  >
                    复制解封命令
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </div>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { apiGet } from '../../api/client'
import { showToast } from '../../stores/auth'
import type { HoneypotStatusResponse } from '../../types'
import { copyText, formatBytes, formatTimeShort } from '../../utils/format'

const loading = ref(true)
const status = ref<HoneypotStatusResponse | null>(null)
const searchQuery = ref('')
const limit = ref<20 | 50>(20)

let reqSeq = 0
let searchTimer: ReturnType<typeof setTimeout> | null = null

const isReadableState = computed(() => status.value?.state === 'active' || status.value?.state === 'stale')

const stateLabel = computed(() => {
  switch (status.value?.state) {
    case 'active':
      return '运行中'
    case 'stale':
      return '快照陈旧'
    case 'invalid':
      return '快照异常'
    default:
      return '未启用'
  }
})

const stateBadgeClass = computed(() => {
  switch (status.value?.state) {
    case 'active':
      return 'badge-success'
    case 'stale':
      return 'badge-warning'
    case 'invalid':
      return 'badge-danger'
    default:
      return 'badge-muted'
  }
})

const stateDotClass = computed(() => {
  switch (status.value?.state) {
    case 'active':
      return 'is-active'
    case 'stale':
      return 'is-stale'
    case 'invalid':
      return 'is-invalid'
    default:
      return 'is-idle'
  }
})

const totalBaitHits = computed(() => {
  const ports = status.value?.bait_ports || []
  let sum = 0
  for (const bp of ports) {
    if (Number.isFinite(bp.hits) && bp.hits > 0) sum += bp.hits
  }
  return sum
})

// Pure native SVG horizontal bar geometry
const chartW = 680
const barStartX = 132
const valueColW = 128
const barTrackW = chartW - barStartX - valueColW
const rowHeight = 28

const chartRows = computed(() => {
  const ports = status.value?.bait_ports || []
  const total = totalBaitHits.value
  let maxHits = 0
  for (const bp of ports) {
    if (Number.isFinite(bp.hits) && bp.hits > maxHits) {
      maxHits = bp.hits
    }
  }
  return ports.map((bp, idx) => {
    const hits = Number.isFinite(bp.hits) && bp.hits > 0 ? bp.hits : 0
    const ratio = total > 0 ? hits / total : 0
    const fillW = maxHits > 0 && hits > 0 ? Math.max(4, Math.round((hits / maxHits) * barTrackW)) : 0
    const pctText = total > 0 ? `${(ratio * 100).toFixed(1)}%` : '0.0%'
    const svc = bp.service || `TCP/${bp.port}`
    const rawLabel = `${bp.port} · ${svc}`
    const label = rawLabel.length > 15 ? `${rawLabel.slice(0, 14)}…` : rawLabel
    return {
      port: bp.port,
      service: svc,
      hits,
      label,
      y: idx * rowHeight + 4,
      fillW,
      pctText,
      valueText: `${formatNumber(hits)} (${pctText})`,
    }
  })
})

const chartH = computed(() => Math.max(rowHeight + 8, chartRows.value.length * rowHeight + 8))

function formatNumber(n: number | undefined | null): string {
  if (n === undefined || n === null || !Number.isFinite(n) || n < 0) return '0'
  return Math.round(n).toLocaleString('zh-CN')
}

function formatDurationHuman(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return '0s'
  const s = Math.floor(seconds)
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.floor((s % 3600) / 60)
  if (d > 0) return h > 0 ? `${d}d ${h}h` : `${d}d`
  if (h > 0) return m > 0 ? `${h}h ${m}m` : `${h}h`
  if (m > 0) return `${m}m`
  return `${s}s`
}

function formatCountdown(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return '< 1m'
  const s = Math.floor(seconds)
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.floor((s % 3600) / 60)
  const rem = s % 60
  if (d > 0) return `${d}d ${h}h`
  if (h > 0) return `${h}h ${m}m`
  if (m > 0) return `${m}m ${rem}s`
  return `${rem}s`
}

function buildUnbanCommand(ip: string): string {
  const prefix = status.value?.setup_guide?.unban_command_prefix || 'sudo bash scripts/honeypot-nft.sh unban '
  return `${prefix}${ip}`
}

async function fetchStatus(silentError = false) {
  const seq = ++reqSeq
  loading.value = true
  try {
    const params = new URLSearchParams()
    params.set('limit', String(limit.value))
    const q = searchQuery.value.trim()
    if (q) {
      params.set('q', q)
    }
    const res = await apiGet<HoneypotStatusResponse>(`/api/admin/honeypot/status?${params.toString()}`)
    if (seq !== reqSeq) return
    status.value = res
  } catch (err: any) {
    if (seq !== reqSeq) return
    if (!silentError) {
      showToast(err?.message || '加载蜜罐状态失败', 'error')
    }
  } finally {
    if (seq === reqSeq) {
      loading.value = false
    }
  }
}

function refreshNow() {
  if (searchTimer) {
    clearTimeout(searchTimer)
    searchTimer = null
  }
  void fetchStatus(false)
}

function onSearchInput() {
  if (searchTimer) clearTimeout(searchTimer)
  searchTimer = setTimeout(() => {
    searchTimer = null
    void fetchStatus(true)
  }, 220)
}

function setLimit(next: 20 | 50) {
  if (limit.value === next) return
  limit.value = next
  void fetchStatus(true)
}

async function onCopyCommand(cmd: string, label: string) {
  const ok = await copyText(cmd)
  if (ok) {
    showToast(`已复制${label}`)
  } else {
    showToast('复制失败，请手动选中命令复制', 'error')
  }
}

async function onCopyUnban(ip: string) {
  const cmd = buildUnbanCommand(ip)
  const ok = await copyText(cmd)
  if (ok) {
    showToast(`已复制解封命令（${ip}），请在宿主机终端执行`)
  } else {
    showToast('复制失败，请手动复制解封命令', 'error')
  }
}

onMounted(() => {
  void fetchStatus(true)
})

onBeforeUnmount(() => {
  if (searchTimer) {
    clearTimeout(searchTimer)
    searchTimer = null
  }
})
</script>
