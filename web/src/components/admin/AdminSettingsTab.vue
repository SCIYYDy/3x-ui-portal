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
              <div class="form-hint" style="line-height: 1.6;">
                解决套 Cloudflare 或同公司 Wi-Fi 出口 IP 相同导致的设备计数不准问题。注意：标准版 Clash Verge Rev 默认不上报 <code>X-HWID</code>，设备列表不会自动刷新（<code>track</code> 兼容放行，<code>strict</code> 将拦截）；请推荐成员使用支持 <code>X-HWID</code> 的客户端（推荐
                <a href="https://github.com/KaringX/clashmi" target="_blank" rel="noopener noreferrer" class="inline-link">Clash Mi</a>，并在订阅配置中开启 <code>X-HWID</code> 开关后刷新一次订阅）。
              </div>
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
              <label class="form-label">Clash 订阅文件名（不含 .yaml）</label>
              <input v-model="form.clash_profile_name" class="input mono" placeholder="portal-clash" />
              <div class="form-hint">留空按站点名清洗生成，响应头无多余引号，兼容 Clash Verge。</div>
            </div>
            <div class="form-group">
              <label class="form-label">订阅客户端更新周期（小时）</label>
              <input v-model.number="form.sub_update_interval" type="number" min="1" class="input mono" />
            </div>
          </div>
          <div class="grid-2" style="gap: 10px;">
            <div class="form-group">
              <label class="form-label">门户对外访问域名（生成订阅与规则集链接用）</label>
              <input v-model="form.public_base_url" class="input mono" placeholder="https://portal.example.com" />
            </div>
            <div class="form-group">
              <label class="form-label">默认对外节点域名（可选兜底）</label>
              <input v-model="form.default_public_host" class="input mono" placeholder="node.example.com" />
            </div>
          </div>
          <div class="form-group">
            <label class="form-label">站点公告</label>
            <textarea v-model="form.announcement" class="textarea" style="min-height: 68px;" />
          </div>
          <div class="form-group" style="margin-bottom: 0;">
            <label class="form-label">
              {{
                form.clash_ruleset_mode === 'managed'
                  ? '前置自定义 Clash 规则（高优先级，排在内置规则集之前生效）'
                  : '自定义 Clash 分流规则（每行一条，留空使用内置国内直连规则）'
              }}
            </label>
            <textarea
              v-model="form.clash_rules_template"
              class="textarea mono"
              style="min-height: 112px;"
              :placeholder="
                form.clash_ruleset_mode === 'managed'
                  ? 'DOMAIN-SUFFIX,corp.example.com,DIRECT\nDOMAIN-SUFFIX,custom.example.org,🚀 节点选择'
                  : 'DOMAIN-SUFFIX,example.com,DIRECT\nGEOIP,CN,DIRECT\nMATCH,🐟 漏网之鱼'
              "
            />
          </div>
        </div>
      </div>

      <!-- Clash 自动测速与传输优化 -->
      <div class="card" style="margin-top: 12px;">
        <div class="card-header">
          <h3 class="card-title">Clash 订阅参数与自动测速（auto）策略组</h3>
          <span class="status-bar-meta">DNS 默认采用国内 DoH + UDP Bootstrap，已移除不可达海外 fallback</span>
        </div>
        <div class="grid-4" style="gap: 10px;">
          <div class="form-group">
            <label class="form-label">auto 策略组名称</label>
            <input v-model="form.clash_auto_group_name" class="input mono" placeholder="auto" />
          </div>
          <div class="form-group">
            <label class="form-label">测速间隔（秒，60–3600）</label>
            <input
              v-model.number="form.clash_auto_interval"
              type="number"
              min="60"
              max="3600"
              class="input mono"
              :class="{ 'is-invalid': Boolean(fieldErrors.clash_auto_interval) }"
            />
            <div v-if="fieldErrors.clash_auto_interval" class="form-error">{{ fieldErrors.clash_auto_interval }}</div>
          </div>
          <div class="form-group">
            <label class="form-label">容差阈值（ms，0–500）</label>
            <input
              v-model.number="form.clash_auto_tolerance"
              type="number"
              min="0"
              max="500"
              class="input mono"
              :class="{ 'is-invalid': Boolean(fieldErrors.clash_auto_tolerance) }"
            />
            <div v-if="fieldErrors.clash_auto_tolerance" class="form-error">{{ fieldErrors.clash_auto_tolerance }}</div>
          </div>
          <div class="form-group">
            <label class="form-label">单次超时（ms，500–10000）</label>
            <input
              v-model.number="form.clash_auto_timeout"
              type="number"
              min="500"
              max="10000"
              class="input mono"
              :class="{ 'is-invalid': Boolean(fieldErrors.clash_auto_timeout) }"
            />
            <div v-if="fieldErrors.clash_auto_timeout" class="form-error">{{ fieldErrors.clash_auto_timeout }}</div>
          </div>
        </div>
        <div class="grid-2" style="gap: 10px;">
          <div class="form-group">
            <label class="form-label">auto 测速 URL</label>
            <input v-model="form.clash_auto_url" class="input mono" placeholder="https://www.gstatic.com/generate_204" />
          </div>
          <div class="form-group">
            <label class="form-label">默认 gRPC User-Agent（过 Cloudflare 边缘防 403）</label>
            <input v-model="form.clash_grpc_user_agent" class="input mono" placeholder="留空自动使用 Chrome 桌面端 UA" />
          </div>
        </div>
        <div style="display: flex; flex-wrap: wrap; gap: 20px; align-items: center;">
          <label style="display: flex; align-items: center; gap: 8px; cursor: pointer; font-size: 13px;">
            <input v-model="form.clash_auto_lazy" type="checkbox" />
            启用惰性测速（lazy: true，有流量时才触发测速）
          </label>
          <label style="display: flex; align-items: center; gap: 8px; cursor: pointer; font-size: 13px;">
            <input v-model="form.clash_ws_early_data" type="checkbox" />
            启用 WS 0-RTT Early Data（max-early-data: 2048）
          </label>
        </div>
      </div>

      <!-- 自托管完整规则集 -->
      <div class="card" style="margin-top: 12px;">
        <div class="card-header" style="flex-wrap: wrap; gap: 8px;">
          <div>
            <h3 class="card-title">Clash 自托管完整规则集（Loyalsoldier/clash-rules）</h3>
            <div class="form-hint" style="margin: 2px 0 0;">
              由本门户拉取缓存并通过 <span class="mono">/clash-rules/*.txt</span> 免登录只读托管，客户端无需直连 GitHub。
            </div>
          </div>
          <div class="btn-group">
            <button class="btn btn-sm" :disabled="rulesetsLoading" @click="loadRulesets">刷新状态</button>
            <button class="btn btn-primary btn-sm" :disabled="syncingAll" @click="onSyncAllRulesets">
              {{ syncingAll ? '同步中...' : '立即全量同步' }}
            </button>
          </div>
        </div>

        <div class="grid-3" style="gap: 10px; margin-bottom: 12px;">
          <div class="form-group" style="margin-bottom: 0;">
            <label class="form-label">规则集模式</label>
            <select v-model="form.clash_ruleset_mode" class="select">
              <option value="managed">内置自托管完整规则集（推荐）</option>
              <option value="manual">纯手动规则模式（仅使用上方自定义规则）</option>
            </select>
          </div>
          <div class="form-group" style="margin-bottom: 0;">
            <label class="form-label">自动同步周期（小时，0 表示仅手动）</label>
            <input
              v-model.number="form.clash_ruleset_sync_hours"
              type="number"
              min="0"
              max="720"
              class="input mono"
              :class="{ 'is-invalid': Boolean(fieldErrors.clash_ruleset_sync_hours) }"
            />
            <div v-if="fieldErrors.clash_ruleset_sync_hours" class="form-error">{{ fieldErrors.clash_ruleset_sync_hours }}</div>
          </div>
          <div class="form-group" style="margin-bottom: 0;">
            <label class="form-label">统一镜像前缀快捷应用（可选）</label>
            <div style="display: flex; gap: 6px;">
              <input v-model="mirrorPrefix" class="input mono" placeholder="https://mirror.example.com/" />
              <button type="button" class="btn btn-sm" style="white-space: nowrap;" @click="applyMirrorPrefix">应用</button>
              <button type="button" class="btn btn-sm" style="white-space: nowrap;" @click="resetDefaultRulesetURLs">重置</button>
            </div>
          </div>
        </div>

        <input
          ref="uploadInputRef"
          type="file"
          accept=".txt,.yaml,.yml"
          style="display: none;"
          @change="onUploadFileSelected"
        />

        <div class="table-wrap">
          <table class="table">
            <thead>
              <tr>
                <th>规则集</th>
                <th>来源与状态</th>
                <th>上游拉取地址</th>
                <th>规则数 / 大小</th>
                <th>上次同步</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="(rs, idx) in form.clash_rulesets" :key="rs.name">
                <td>
                  <strong class="mono">{{ rs.name }}</strong>
                  <div style="margin-top: 2px;">
                    <span class="badge badge-info">{{ rs.behavior }}</span>
                  </div>
                </td>
                <td>
                  <div style="display: flex; gap: 4px; flex-wrap: wrap;">
                    <span class="badge" :class="rs.source === 'uploaded' ? 'badge-purple' : 'badge-muted'">
                      {{ rs.source === 'uploaded' ? '本地上传' : '地址同步' }}
                    </span>
                    <span class="badge" :class="rulesetStatusOf(rs.name)?.ready ? 'badge-success' : 'badge-warning'">
                      {{ rulesetStatusOf(rs.name)?.ready ? '已就绪' : '未缓存' }}
                    </span>
                  </div>
                  <div v-if="rulesetStatusOf(rs.name)?.last_error" class="form-error" style="margin-top: 4px; max-width: 240px;">
                    {{ rulesetStatusOf(rs.name)?.last_error }}
                  </div>
                </td>
                <td style="min-width: 260px;">
                  <input
                    v-model="form.clash_rulesets[idx].upstream_url"
                    class="input mono"
                    style="font-size: 12px;"
                    :placeholder="`https://github.com/Loyalsoldier/clash-rules/releases/latest/download/${rs.name}.txt`"
                  />
                </td>
                <td class="mono" style="white-space: nowrap;">
                  <template v-if="rulesetStatusOf(rs.name)?.ready">
                    {{ rulesetStatusOf(rs.name)?.rule_count || 0 }} 条
                    <div class="form-hint" style="margin: 0;">{{ formatBytes(rulesetStatusOf(rs.name)?.size_bytes || 0) }}</div>
                  </template>
                  <span v-else style="color: var(--text-muted);">-</span>
                </td>
                <td class="mono" style="white-space: nowrap; font-size: 12px;">
                  {{ rulesetStatusOf(rs.name)?.last_sync_at ? formatTimeShort(rulesetStatusOf(rs.name)?.last_sync_at) : '尚未同步' }}
                </td>
                <td style="white-space: nowrap;">
                  <div class="btn-group">
                    <button
                      type="button"
                      class="btn btn-sm"
                      :disabled="syncingName === rs.name || rs.source === 'uploaded'"
                      @click="onSyncOneRuleset(rs.name)"
                    >
                      {{ syncingName === rs.name ? '同步中...' : '同步' }}
                    </button>
                    <button
                      type="button"
                      class="btn btn-sm"
                      :disabled="uploadingName === rs.name"
                      @click="triggerUpload(rs.name)"
                    >
                      {{ uploadingName === rs.name ? '上传中...' : '上传覆盖' }}
                    </button>
                    <button
                      v-if="rs.source === 'uploaded'"
                      type="button"
                      class="btn btn-sm"
                      :disabled="restoringName === rs.name"
                      @click="onRestoreRuleset(rs.name)"
                    >
                      {{ restoringName === rs.name ? '恢复中...' : '恢复地址同步' }}
                    </button>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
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
import { apiGet, apiPost, apiPut, apiUpload } from '../../api/client'
import { authState, showToast } from '../../stores/auth'
import type {
  AdminRulesetsResponse,
  ClashRulesetConfig,
  ClashRulesetStatus,
  SiteSettings,
  XUIInboundSummary,
} from '../../types'
import { formatBytes, formatTimeShort } from '../../utils/format'

const DEFAULT_RULESET_PREFIX = 'https://github.com/Loyalsoldier/clash-rules/releases/latest/download/'

function defaultRulesets(): ClashRulesetConfig[] {
  return [
    { name: 'private', behavior: 'domain', upstream_url: `${DEFAULT_RULESET_PREFIX}private.txt`, source: 'url' },
    { name: 'direct', behavior: 'domain', upstream_url: `${DEFAULT_RULESET_PREFIX}direct.txt`, source: 'url' },
    { name: 'proxy', behavior: 'domain', upstream_url: `${DEFAULT_RULESET_PREFIX}proxy.txt`, source: 'url' },
    { name: 'cncidr', behavior: 'ipcidr', upstream_url: `${DEFAULT_RULESET_PREFIX}cncidr.txt`, source: 'url' },
    { name: 'lancidr', behavior: 'ipcidr', upstream_url: `${DEFAULT_RULESET_PREFIX}lancidr.txt`, source: 'url' },
  ]
}

const loading = ref(true)
const saving = ref(false)
const testing = ref(false)
const apiTokenSet = ref(false)
const xuiPasswordSet = ref(false)
const testInbounds = ref<XUIInboundSummary[]>([])

const rulesetsLoading = ref(false)
const rulesetStatuses = ref<ClashRulesetStatus[]>([])
const syncingAll = ref(false)
const syncingName = ref('')
const uploadingName = ref('')
const restoringName = ref('')
const pendingUploadTarget = ref('')
const mirrorPrefix = ref('')
const uploadInputRef = ref<HTMLInputElement | null>(null)

const form = reactive<SiteSettings>({
  site_name: '',
  announcement: '',
  public_base_url: '',
  sub_title: '',
  sub_update_interval: 24,
  default_public_host: '',
  clash_rules_template: '',
  clash_profile_name: '',
  clash_auto_group_name: 'auto',
  clash_auto_url: 'https://www.gstatic.com/generate_204',
  clash_auto_interval: 300,
  clash_auto_tolerance: 80,
  clash_auto_timeout: 2000,
  clash_auto_lazy: true,
  clash_ws_early_data: true,
  clash_grpc_user_agent: '',
  clash_ruleset_mode: 'managed',
  clash_ruleset_sync_hours: 24,
  clash_rulesets: defaultRulesets(),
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

function rulesetStatusOf(name: string): ClashRulesetStatus | undefined {
  return rulesetStatuses.value.find((item) => item.name === name)
}

function applySettingsResponse(res: { settings: SiteSettings; api_token_set: boolean; xui_password_set: boolean }) {
  Object.assign(form, res.settings)
  Object.assign(form.xui, res.settings.xui)
  form.clash_rulesets =
    res.settings.clash_rulesets && res.settings.clash_rulesets.length > 0
      ? res.settings.clash_rulesets.map((item) => ({ ...item }))
      : defaultRulesets()
  apiTokenSet.value = res.api_token_set
  xuiPasswordSet.value = res.xui_password_set
}

async function loadRulesets() {
  rulesetsLoading.value = true
  try {
    const res = await apiGet<AdminRulesetsResponse>('/api/admin/rulesets')
    rulesetStatuses.value = res.rulesets || []
    for (const st of rulesetStatuses.value) {
      const cfgItem = form.clash_rulesets.find((c) => c.name === st.name)
      if (cfgItem) {
        cfgItem.source = st.source
      }
    }
  } catch (err: any) {
    showToast(err?.message || '读取规则集状态失败', 'error')
  } finally {
    rulesetsLoading.value = false
  }
}

async function load() {
  loading.value = true
  try {
    const res = await apiGet<{ settings: SiteSettings; api_token_set: boolean; xui_password_set: boolean }>('/api/admin/settings')
    applySettingsResponse(res)
    await loadRulesets()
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

  const autoInterval = Number(form.clash_auto_interval)
  if (
    String(form.clash_auto_interval).trim() === '' ||
    !Number.isFinite(autoInterval) ||
    !Number.isInteger(autoInterval) ||
    autoInterval < 60 ||
    autoInterval > 3600
  ) {
    errs.clash_auto_interval = '测速间隔必须在 60 至 3600 秒之间'
  }

  const autoTolerance = Number(form.clash_auto_tolerance)
  if (
    String(form.clash_auto_tolerance).trim() === '' ||
    !Number.isFinite(autoTolerance) ||
    !Number.isInteger(autoTolerance) ||
    autoTolerance < 0 ||
    autoTolerance > 500
  ) {
    errs.clash_auto_tolerance = '容差阈值必须在 0 至 500 ms 之间'
  }

  const autoTimeout = Number(form.clash_auto_timeout)
  if (
    String(form.clash_auto_timeout).trim() === '' ||
    !Number.isFinite(autoTimeout) ||
    !Number.isInteger(autoTimeout) ||
    autoTimeout < 500 ||
    autoTimeout > 10000
  ) {
    errs.clash_auto_timeout = '单次超时必须在 500 至 10000 ms 之间'
  }

  const syncHours = Number(form.clash_ruleset_sync_hours)
  if (
    String(form.clash_ruleset_sync_hours).trim() === '' ||
    !Number.isFinite(syncHours) ||
    !Number.isInteger(syncHours) ||
    syncHours < 0 ||
    syncHours > 720
  ) {
    errs.clash_ruleset_sync_hours = '自动同步周期必须在 0 至 720 小时之间'
  }

  return errs
})

async function persistSettingsSilently(): Promise<boolean> {
  const firstError = Object.values(fieldErrors.value)[0]
  if (firstError) {
    showToast(firstError, 'error')
    return false
  }
  const res = await apiPut<{ settings: SiteSettings; api_token_set: boolean; xui_password_set: boolean }>('/api/admin/settings', form)
  applySettingsResponse(res)
  authState.siteName = form.site_name
  document.title = form.site_name
  return true
}

async function onSave() {
  const firstError = Object.values(fieldErrors.value)[0]
  if (firstError) {
    showToast(firstError, 'error')
    return
  }
  saving.value = true
  try {
    await persistSettingsSilently()
    showToast('配置已保存')
  } catch (err: any) {
    showToast(err?.message || '保存失败', 'error')
  } finally {
    saving.value = false
  }
}

function applyMirrorPrefix() {
  const raw = mirrorPrefix.value.trim()
  if (!raw) {
    showToast('请输入镜像前缀，例如 https://mirror.example.com/', 'info')
    return
  }
  const prefix = raw.endsWith('/') ? raw : `${raw}/`
  for (const rs of form.clash_rulesets) {
    rs.upstream_url = `${prefix}${DEFAULT_RULESET_PREFIX}${rs.name}.txt`
  }
  showToast('已更新 5 条规则集上游地址，请点击「保存设置」或「立即全量同步」生效')
}

function resetDefaultRulesetURLs() {
  for (const rs of form.clash_rulesets) {
    rs.upstream_url = `${DEFAULT_RULESET_PREFIX}${rs.name}.txt`
  }
  mirrorPrefix.value = ''
  showToast('已恢复默认 Loyalsoldier 上游地址')
}

async function onSyncAllRulesets() {
  syncingAll.value = true
  try {
    const ok = await persistSettingsSilently()
    if (!ok) return
    const res = await apiPost<{
      summary?: { synced?: string[]; skipped?: string[]; failed?: Record<string, string> }
      rulesets?: ClashRulesetStatus[]
    }>('/api/admin/rulesets/sync', {})
    if (res.rulesets) {
      rulesetStatuses.value = res.rulesets
    }
    const syncedCount = res.summary?.synced?.length || 0
    const failedCount = res.summary?.failed ? Object.keys(res.summary.failed).length : 0
    if (failedCount > 0) {
      showToast(`同步完成：成功 ${syncedCount} 个，失败 ${failedCount} 个（旧缓存已保留）`, 'error')
    } else {
      showToast(`规则集同步成功（共 ${syncedCount} 个）`)
    }
  } catch (err: any) {
    showToast(err?.message || '规则集同步失败', 'error')
    await loadRulesets()
  } finally {
    syncingAll.value = false
  }
}

async function onSyncOneRuleset(name: string) {
  syncingName.value = name
  try {
    const ok = await persistSettingsSilently()
    if (!ok) return
    const res = await apiPost<{ rulesets?: ClashRulesetStatus[] }>('/api/admin/rulesets/sync', { name })
    if (res.rulesets) {
      rulesetStatuses.value = res.rulesets
    }
    showToast(`规则集 ${name} 同步成功`)
  } catch (err: any) {
    if (err?.data?.rulesets) {
      rulesetStatuses.value = err.data.rulesets
    }
    showToast(err?.message || `规则集 ${name} 同步失败`, 'error')
  } finally {
    syncingName.value = ''
  }
}

function triggerUpload(name: string) {
  pendingUploadTarget.value = name
  if (uploadInputRef.value) {
    uploadInputRef.value.value = ''
    uploadInputRef.value.click()
  }
}

async function onUploadFileSelected(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  const name = pendingUploadTarget.value
  if (!file || !name) return

  uploadingName.value = name
  try {
    const fd = new FormData()
    fd.append('file', file)
    const res = await apiUpload<{ rulesets?: ClashRulesetStatus[] }>(`/api/admin/rulesets/${name}/upload`, fd)
    if (res.rulesets) {
      rulesetStatuses.value = res.rulesets
    }
    const cfgItem = form.clash_rulesets.find((c) => c.name === name)
    if (cfgItem) cfgItem.source = 'uploaded'
    showToast(`规则集 ${name} 已上传覆盖（不再被定时同步覆盖）`)
  } catch (err: any) {
    showToast(err?.message || `上传规则集 ${name} 失败`, 'error')
  } finally {
    uploadingName.value = ''
    pendingUploadTarget.value = ''
  }
}

async function onRestoreRuleset(name: string) {
  restoringName.value = name
  try {
    const res = await apiPost<{ rulesets?: ClashRulesetStatus[]; sync_error?: string }>(
      `/api/admin/rulesets/${name}/restore`,
      { sync: true },
    )
    if (res.rulesets) {
      rulesetStatuses.value = res.rulesets
    }
    const cfgItem = form.clash_rulesets.find((c) => c.name === name)
    if (cfgItem) cfgItem.source = 'url'
    if (res.sync_error) {
      showToast(`已切回地址同步，但立即拉取失败：${res.sync_error}`, 'error')
    } else {
      showToast(`规则集 ${name} 已恢复地址同步并拉取最新内容`)
    }
  } catch (err: any) {
    showToast(err?.message || `恢复 ${name} 地址同步失败`, 'error')
  } finally {
    restoringName.value = ''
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
