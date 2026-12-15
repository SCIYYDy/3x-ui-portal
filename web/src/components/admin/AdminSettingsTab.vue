<template>
  <div>
    <!-- 顶部状态操作条 -->
    <div class="status-bar-card">
      <div class="status-bar-left">
        <strong style="font-size: 14px;">3x-ui 后端连接与站点设置</strong>
        <span class="status-bar-meta">兼容 3x-ui v3.x（Bearer Token / Session）与 v2.x，支持带子路径面板地址</span>
      </div>
      <div class="status-bar-actions">
        <button class="btn btn-sm" :disabled="testing" @click="onTest">
          {{ testing ? '测试中...' : '测试连通并拉取入站' }}
        </button>
        <button class="btn btn-primary btn-sm" :disabled="saving" @click="onSave">
          {{ saving ? '保存中...' : '保存设置' }}
        </button>
      </div>
    </div>

    <div v-if="loading" class="card" style="color: var(--text-muted);">加载设置中...</div>
    <template v-else>
      <div class="grid-2">
        <div class="card">
          <div class="card-header">
            <h3 class="card-title">3x-ui 连接与安全策略</h3>
          </div>
          <div class="form-group">
            <label class="form-label">3x-ui Base URL（支持子路径）</label>
            <input v-model="form.xui.base_url" class="input mono" placeholder="http://127.0.0.1:2053/panel-path" />
          </div>
          <div class="grid-2" style="gap: 10px;">
            <div class="form-group">
              <label class="form-label">认证方式</label>
              <select v-model="form.xui.auth_mode" class="select">
                <option value="session">Session Cookie（用户名+密码）</option>
                <option value="bearer">Bearer Token（3x-ui v3.x）</option>
              </select>
            </div>
            <div class="form-group">
              <label class="form-label">API 版本适配</label>
              <select v-model="form.xui.api_version" class="select">
                <option value="auto">自动识别（推荐）</option>
                <option value="v3">强制 v3.x</option>
                <option value="v2">强制 v2.x</option>
              </select>
            </div>
          </div>

          <template v-if="form.xui.auth_mode === 'bearer'">
            <div class="form-group">
              <label class="form-label">API Token {{ apiTokenSet ? '（已配置，留空保持不变）' : '' }}</label>
              <input v-model="form.xui.api_token" type="password" class="input mono" placeholder="输入新的 Bearer Token" />
            </div>
          </template>
          <template v-else>
            <div class="grid-2" style="gap: 10px;">
              <div class="form-group">
                <label class="form-label">面板用户名</label>
                <input v-model="form.xui.username" class="input" placeholder="admin" />
              </div>
              <div class="form-group">
                <label class="form-label">面板密码 {{ xuiPasswordSet ? '（已配置，留空不变）' : '' }}</label>
                <input v-model="form.xui.password" type="password" class="input" placeholder="输入面板密码" />
              </div>
            </div>
          </template>

          <label style="display: flex; align-items: center; gap: 8px; cursor: pointer; font-size: 13px;">
            <input v-model="form.xui.insecure_skip_verify" type="checkbox" />
            跳过 3x-ui 自签 HTTPS 证书校验（insecure_skip_verify）
          </label>

          <div style="margin-top: 16px; padding-top: 14px; border-top: 1px solid var(--border-subtle);">
            <h4 style="margin: 0 0 10px; font-size: 14px;">HWID 设备管控与节点探活</h4>
            <div class="form-group">
              <label class="form-label">HWID 设备校验模式</label>
              <select v-model="form.hwid_enforce_mode" class="select">
                <option value="off">关闭（不拦截，不强制校验）</option>
                <option value="track">兼容记录（带 X-HWID 时按上限校验，老客户端放行）</option>
                <option value="strict">严格强制（必须携带 X-HWID，未携带返回 403）</option>
              </select>
              <div class="form-hint">解决套 Cloudflare 或同公司 Wi-Fi 出口 IP 相同导致的设备计数不准问题。</div>
            </div>
            <div class="grid-2" style="gap: 10px;">
              <div class="form-group" style="margin-bottom: 0;">
                <label class="form-label">成员每 7 天自助解绑上限</label>
                <input
                  v-model.number="form.self_unbind_weekly_limit"
                  type="number"
                  min="0"
                  class="input"
                  :class="{ 'is-invalid': Boolean(fieldErrors.self_unbind_weekly_limit) }"
                />
                <div v-if="fieldErrors.self_unbind_weekly_limit" class="form-error">{{ fieldErrors.self_unbind_weekly_limit }}</div>
                <div v-else class="form-hint">默认 2 次；设为 0 仅管理员可操作。</div>
              </div>
              <div class="form-group" style="margin-bottom: 0;">
                <label class="form-label">单机节点探活间隔（秒）</label>
                <input
                  v-model.number="form.probe_interval_seconds"
                  type="number"
                  min="10"
                  class="input"
                  :class="{ 'is-invalid': Boolean(fieldErrors.probe_interval_seconds) }"
                />
                <div v-if="fieldErrors.probe_interval_seconds" class="form-error">{{ fieldErrors.probe_interval_seconds }}</div>
                <div v-else class="form-hint">默认 120 秒（最低 10 秒）。</div>
              </div>
            </div>
          </div>

          <div style="margin-top: 16px; padding-top: 14px; border-top: 1px solid var(--border-subtle);">
            <h4 style="margin: 0 0 10px; font-size: 14px;">网卡流量监控设置</h4>
            <div class="grid-2" style="gap: 10px;">
              <div class="form-group">
                <label class="form-label">采样周期（秒）</label>
                <input
                  v-model.number="form.traffic_sample_interval_seconds"
                  type="number"
                  min="30"
                  class="input"
                  :class="{ 'is-invalid': Boolean(fieldErrors.traffic_sample_interval_seconds) }"
                />
                <div v-if="fieldErrors.traffic_sample_interval_seconds" class="form-error">{{ fieldErrors.traffic_sample_interval_seconds }}</div>
                <div v-else class="form-hint">默认 300 秒（5 分钟，最低 30 秒）。</div>
              </div>
              <div class="form-group">
                <label class="form-label">网卡双向折算系数（1.0–4.0）</label>
                <input
                  v-model.number="form.traffic_nic_factor"
                  type="number"
                  min="1"
                  max="4"
                  step="0.1"
                  class="input"
                  :class="{ 'is-invalid': Boolean(fieldErrors.traffic_nic_factor) }"
                />
                <div v-if="fieldErrors.traffic_nic_factor" class="form-error">{{ fieldErrors.traffic_nic_factor }}</div>
                <div v-else class="form-hint">代理转发需进出两次网卡，默认 2.0；绝不影响套餐倍率。</div>
              </div>
            </div>
            <div class="grid-2" style="gap: 10px;">
              <div class="form-group" style="margin-bottom: 0;">
                <label class="form-label">非节点异常告警占比（%）</label>
                <input
                  v-model.number="form.traffic_alert_ratio_percent"
                  type="number"
                  min="1"
                  max="100"
                  class="input"
                  :class="{ 'is-invalid': Boolean(fieldErrors.traffic_alert_ratio_percent) }"
                />
                <div v-if="fieldErrors.traffic_alert_ratio_percent" class="form-error">{{ fieldErrors.traffic_alert_ratio_percent }}</div>
                <div v-else class="form-hint">默认 30%，超过占比且达阈值时触发警告徽章。</div>
              </div>
              <div class="form-group" style="margin-bottom: 0;">
                <label class="form-label">非节点告警最低流量阈值（MB）</label>
                <input
                  v-model.number="form.traffic_alert_min_mb"
                  type="number"
                  min="0"
                  class="input"
                  :class="{ 'is-invalid': Boolean(fieldErrors.traffic_alert_min_mb) }"
                />
                <div v-if="fieldErrors.traffic_alert_min_mb" class="form-error">{{ fieldErrors.traffic_alert_min_mb }}</div>
                <div v-else class="form-hint">默认 1024 MB，防止低流量时段误报。</div>
              </div>
            </div>
          </div>
        </div>

        <div class="card">
          <div class="card-header">
            <h3 class="card-title">门户与订阅外观</h3>
          </div>
          <div class="grid-2" style="gap: 10px;">
            <div class="form-group">
              <label class="form-label">站点名称</label>
              <input v-model="form.site_name" class="input" placeholder="3X-UI Portal" />
            </div>
            <div class="form-group">
              <label class="form-label">订阅 Profile 标题</label>
              <input v-model="form.sub_title" class="input" placeholder="团队节点订阅" />
            </div>
          </div>
          <div class="grid-2" style="gap: 10px;">
            <div class="form-group">
              <label class="form-label">门户对外访问域名（生成订阅链接用）</label>
              <input v-model="form.public_base_url" class="input mono" placeholder="https://portal.example.com" />
            </div>
            <div class="form-group">
              <label class="form-label">默认对外节点域名（可选兜底）</label>
              <input v-model="form.default_public_host" class="input mono" placeholder="node.example.com" />
            </div>
          </div>
          <div class="form-group">
            <label class="form-label">站点公告</label>
            <textarea v-model="form.announcement" class="textarea" style="min-height: 70px;" />
          </div>
          <div class="form-group" style="margin-bottom: 0;">
            <label class="form-label">自定义 Clash 分流规则（每行一条，留空使用内置国内直连规则）</label>
            <textarea v-model="form.clash_rules_template" class="textarea mono" style="min-height: 120px;" placeholder="DOMAIN-SUFFIX,example.com,DIRECT&#10;GEOIP,CN,DIRECT&#10;MATCH,🐟 漏网之鱼" />
          </div>
        </div>
      </div>

      <div v-if="testInbounds.length > 0" class="card" style="margin-top: 12px;">
        <div class="card-header">
          <h3 class="card-title">已拉取到的 3x-ui 入站列表（共 {{ testInbounds.length }} 个）</h3>
        </div>
        <div class="table-wrap">
          <table class="table">
            <thead>
              <tr>
                <th>ID</th>
                <th>备注</th>
                <th>协议</th>
                <th>监听地址:端口</th>
                <th>传输 / 安全</th>
                <th>状态</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="inb in testInbounds" :key="inb.id">
                <td class="mono">{{ inb.id }}</td>
                <td><strong>{{ inb.remark }}</strong></td>
                <td><span class="badge badge-purple">{{ inb.protocol }}</span></td>
                <td class="mono">{{ inb.listen || '0.0.0.0' }}:{{ inb.port }}</td>
                <td>
                  <div style="display: flex; align-items: center; gap: 4px;">
                    <span class="badge badge-success">{{ inb.network.toUpperCase() }}</span>
                    <span v-if="inb.security && inb.security !== 'none'" class="badge badge-info">{{ inb.security.toUpperCase() }}</span>
                  </div>
                </td>
                <td>
                  <span class="badge" :class="inb.enable ? 'badge-success' : 'badge-muted'">
                    {{ inb.enable ? '启用' : '停用' }}
                  </span>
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
import { computed, onMounted, reactive, ref } from 'vue'
import { apiGet, apiPost, apiPut } from '../../api/client'
import { authState, showToast } from '../../stores/auth'
import type { SiteSettings, XUIInboundSummary } from '../../types'

const loading = ref(true)
const saving = ref(false)
const testing = ref(false)
const apiTokenSet = ref(false)
const xuiPasswordSet = ref(false)
const testInbounds = ref<XUIInboundSummary[]>([])

const form = reactive<SiteSettings>({
  site_name: '',
  announcement: '',
  public_base_url: '',
  sub_title: '',
  sub_update_interval: 24,
  default_public_host: '',
  clash_rules_template: '',
  hwid_enforce_mode: 'track',
  self_unbind_weekly_limit: 2,
  probe_interval_seconds: 120,
  traffic_sample_interval_seconds: 300,
  traffic_nic_factor: 2.0,
  traffic_alert_ratio_percent: 30,
  traffic_alert_min_mb: 1024,
  xui: {
    base_url: '',
    auth_mode: 'session',
    api_token: '',
    username: '',
    password: '',
    insecure_skip_verify: false,
    api_version: 'auto',
  },
})

async function load() {
  loading.value = true
  try {
    const res = await apiGet<{ settings: SiteSettings; api_token_set: boolean; xui_password_set: boolean }>('/api/admin/settings')
    Object.assign(form, res.settings)
    Object.assign(form.xui, res.settings.xui)
    apiTokenSet.value = res.api_token_set
    xuiPasswordSet.value = res.xui_password_set
  } catch (err: any) {
    showToast(err?.message || '读取设置失败', 'error')
  } finally {
    loading.value = false
  }
}

const fieldErrors = computed(() => {
  const errs: Record<string, string> = {}

  const unbindLimit = Number(form.self_unbind_weekly_limit)
  if (
    String(form.self_unbind_weekly_limit).trim() === '' ||
    !Number.isFinite(unbindLimit) ||
    !Number.isInteger(unbindLimit) ||
    unbindLimit < 0
  ) {
    errs.self_unbind_weekly_limit = '自助解绑上限必须为不小于 0 的整数'
  }

  const probeSec = Number(form.probe_interval_seconds)
  if (
    String(form.probe_interval_seconds).trim() === '' ||
    !Number.isFinite(probeSec) ||
    !Number.isInteger(probeSec) ||
    probeSec < 10
  ) {
    errs.probe_interval_seconds = '节点探活间隔必须为不少于 10 秒的整数'
  }

  const sampleSec = Number(form.traffic_sample_interval_seconds)
  if (
    String(form.traffic_sample_interval_seconds).trim() === '' ||
    !Number.isFinite(sampleSec) ||
    !Number.isInteger(sampleSec) ||
    sampleSec < 30 ||
    sampleSec > 86400
  ) {
    errs.traffic_sample_interval_seconds = '采样周期必须在 30 至 86400 秒之间（整数）'
  }

  const nicFactor = Number(form.traffic_nic_factor)
  if (
    String(form.traffic_nic_factor).trim() === '' ||
    !Number.isFinite(nicFactor) ||
    nicFactor < 1 ||
    nicFactor > 4
  ) {
    errs.traffic_nic_factor = '网卡双向折算系数必须在 1.0 至 4.0 之间'
  }

  const alertRatio = Number(form.traffic_alert_ratio_percent)
  if (
    String(form.traffic_alert_ratio_percent).trim() === '' ||
    !Number.isFinite(alertRatio) ||
    !Number.isInteger(alertRatio) ||
    alertRatio < 1 ||
    alertRatio > 100
  ) {
    errs.traffic_alert_ratio_percent = '非节点异常告警占比必须在 1% 至 100% 之间（整数）'
  }

  const alertMinMB = Number(form.traffic_alert_min_mb)
  if (
    String(form.traffic_alert_min_mb).trim() === '' ||
    !Number.isFinite(alertMinMB) ||
    !Number.isInteger(alertMinMB) ||
    alertMinMB < 0
  ) {
    errs.traffic_alert_min_mb = '非节点告警最低流量阈值必须为不小于 0 的整数'
  }

  return errs
})

async function onSave() {
  const firstError = Object.values(fieldErrors.value)[0]
  if (firstError) {
    showToast(firstError, 'error')
    return
  }
  saving.value = true
  try {
    const res = await apiPut<{ settings: SiteSettings; api_token_set: boolean; xui_password_set: boolean }>('/api/admin/settings', form)
    Object.assign(form, res.settings)
    Object.assign(form.xui, res.settings.xui)
    apiTokenSet.value = res.api_token_set
    xuiPasswordSet.value = res.xui_password_set
    authState.siteName = form.site_name
    document.title = form.site_name
    showToast('配置已保存')
  } catch (err: any) {
    showToast(err?.message || '保存失败', 'error')
  } finally {
    saving.value = false
  }
}

async function onTest() {
  testing.value = true
  try {
    const res = await apiPost<{
      connected: boolean
      api_version?: string
      inbound_count?: number
      inbounds?: XUIInboundSummary[]
      error?: string
    }>('/api/admin/xui/test', form.xui)
    if (res.connected) {
      testInbounds.value = res.inbounds || []
      showToast(`连接成功 (${res.api_version})，拉取到 ${res.inbound_count} 个入站`)
    } else {
      showToast(res.error || '连接失败', 'error')
    }
  } catch (err: any) {
    showToast(err?.message || '测试失败', 'error')
  } finally {
    testing.value = false
  }
}

onMounted(load)
</script>
