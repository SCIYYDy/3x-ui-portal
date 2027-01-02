<template>
  <PanelModal
    visible
    :title="source ? '编辑 3x-ui 入站 #' + source.id : '添加入站'"
    :dirty="dirty"
    :busy="saving"
    :saved-message="savedMessage"
    box-class="wide"
    test-id="admin-inbound-form-modal"
    @close="emit('close')"
  >
    <form @submit.prevent="submit">
      <fieldset :disabled="saving" class="panel-form-fieldset">
        <div class="form-grid">
          <label class="form-group"
            ><span class="form-label">备注</span>
            <input v-model="draft.remark" class="input" placeholder="用于识别此入站" />
          </label>
          <label class="form-group"
            ><span class="form-label">协议</span>
            <select
              :value="draft.protocol"
              class="select"
              :disabled="!!source"
              @change="changeProtocol(valueOf($event))"
            >
              <option v-for="p in protocolList" :key="p" :value="p">{{ protocolLabel[p] || p }}</option>
            </select>
          </label>
          <label class="form-group"
            ><span class="form-label">监听地址</span
            ><input v-model="draft.listen" class="input mono" placeholder="留空监听所有地址" />
            <span class="form-hint">{{ isLoopback(draft.listen) ? '回环地址只接受源站本机连接。对外提供服务需已有前置转发到此监听。' : '3x-ui 在此地址接收连接。留空监听所有接口，对外入口在节点配置中填写。' }}</span>
          </label>
          <label class="form-group"
            ><span class="form-label">监听端口</span
            ><input
              v-model.number="draft.port"
              required
              type="number"
              :min="portMinimum"
              max="65535"
              class="input mono" />
            <span class="form-hint">源站接收连接的端口。使用反代时，请核对其回源目标端口。</span>
          </label>
          <label v-if="draft.network" class="form-group"
            ><span class="form-label">传输方式</span>
            <select
              :value="draft.network"
              :disabled="networkList.length === 1 || !settingsObj || !streamObj"
              class="select"
              @change="changeNetwork(valueOf($event))"
            >
              <option v-for="n in networkList" :key="n" :value="n">{{ networkLabel[n] || n }}</option>
            </select>
          </label>
          <label v-if="draft.network" class="form-group"
            ><span class="form-label">传输安全</span>
            <select
              :value="draft.security"
              :disabled="securityList.length === 1 || !streamObj || !settingsObj"
              class="select"
              @change="changeSecurity(valueOf($event))"
            >
              <option v-for="s in securityList" :key="s" :value="s">
                {{ s === 'none' ? '无' : s.toUpperCase() }}
              </option>
            </select>
          </label>
        </div>
        <div v-if="settingsObj && settingsControls.length" class="form-section">
          <h4>{{ protocolLabel[draft.protocol] || draft.protocol }} 设置</h4>
          <InboundFields
            :object="settingsObj"
            :fields="settingsControls"
            @change="updateSetting"
            @pending="fieldPending"
          />
        </div>
        <div v-if="streamObj && streamControls.length" class="form-section">
          <h4>传输参数</h4>
          <InboundFields
            :object="streamObj"
            :fields="streamControls"
            :errors="{ 'xhttpSettings.mode': downloadError }"
            @change="updateStream"
            @pending="fieldPending"
          />
        </div>
        <details class="form-section">
          <summary>高级设置</summary>
          <div class="form-grid">
            <label class="form-group"
              ><span class="form-label">总流量上限（GiB，0 为不限）</span
              ><input v-model.number="draft.totalGB" type="number" min="0" step="any" class="input"
            /></label>
            <label class="form-group"
              ><span class="form-label">到期时间（Unix 毫秒，0 为永久）</span
              ><input v-model.number="draft.expiry" type="number" step="1" class="input"
            /></label>
          </div>
          <label v-for="section in rawSections" :key="section.key" class="form-group">
            <span class="form-label">{{ section.label }}</span>
            <textarea
              v-model="draft[section.key]"
              :class="{ 'is-invalid': section.key === 'stream' && downloadError }"
              :aria-invalid="section.key === 'stream' && downloadError ? true : undefined"
              class="input mono"
              rows="5"
              spellcheck="false"
            />
            <span v-if="section.key === 'stream' && downloadError" class="form-error">{{
              downloadError
            }}</span>
          </label>
        </details>
        <div v-if="error" class="banner banner-danger" role="alert">{{ error }}</div>
        <div class="form-footer">
          <label><input v-model="draft.enable" type="checkbox" /> 启用入站</label>
          <button type="submit" class="btn btn-primary" :disabled="saving">
            {{ saving ? '提交中…' : source ? '保存修改' : '创建入站' }}
          </button>
        </div>
      </fieldset>
    </form>
  </PanelModal>
</template>

<script setup lang="ts">
import { isLoopback } from '../../utils/publishRoute'
import { computed, reactive, ref, toRaw } from 'vue'
import PanelModal from '../PanelModal.vue'
import InboundFields from './InboundFields.vue'
import { ApiError, apiPost, apiPut } from '../../api/client'
import type { XUIInboundSummary } from '../../types'
import {
  buildPayload,
  clearInactiveFallbacks,
  setXhttpMode,
  hasSniffing,
  makeDraft,
  minimumInboundPort,
  xhttpDownloadError,
  networks,
  objectFrom,
  pretty,
  protocolDraft,
  protocols,
  securities,
  ssPassword,
  switchNetwork,
  switchSecurity,
} from '../../utils/inboundForm'
import { putField, settingsFields, streamFields } from '../../utils/inboundFields'

const props = defineProps<{ source: XUIInboundSummary | null }>()
const emit = defineEmits<{ close: []; saved: [created: boolean, inbound?: XUIInboundSummary] }>()
const protocolLabel: Record<string, string> = {
  vless: 'VLESS',
  vmess: 'VMess',
  trojan: 'Trojan',
  shadowsocks: 'Shadowsocks',
  hysteria: 'Hysteria 2',
  masque: 'MASQUE',
  wireguard: 'WireGuard',
  tunnel: 'Tunnel',
  http: 'HTTP',
  mixed: 'Mixed（SOCKS / HTTP）',
  tun: 'TUN',
  mtproto: 'MTProto',
  amneziawg: 'AmneziaWG',
  tuic: 'TUIC',
}
const networkLabel: Record<string, string> = {
  tcp: 'TCP（RAW）',
  ws: 'WebSocket',
  grpc: 'gRPC',
  xhttp: 'XHTTP',
  httpupgrade: 'HTTPUpgrade',
  kcp: 'mKCP',
  xdrive: 'XDRIVE',
  hysteria: 'Hysteria',
  masque: 'MASQUE',
}
const draft = reactive(makeDraft(props.source))
const baseline = ref({ ...draft })
const pendingInputs = reactive(new Set<string>())
const dirty = computed(
  () => pendingInputs.size > 0 || JSON.stringify(draft) !== JSON.stringify(baseline.value),
)
function fieldPending(path: string, dirty: boolean) {
  if (dirty) pendingInputs.add(path)
  else pendingInputs.delete(path)
}
const revision = ref(props.source?.edit_revision)
const saving = ref(false)
const error = ref('')
const savedMessage = ref('')
const valueOf = (event: Event) => (event.target as HTMLSelectElement).value
function parsed(raw: string) {
  try {
    return objectFrom(raw)
  } catch {
    return null
  }
}
const settingsObj = computed(() => parsed(draft.settings))
const streamObj = computed(() => parsed(draft.stream))
const portMinimum = computed(() =>
  minimumInboundPort(draft, props.source ? baseline.value : undefined),
)
const downloadError = computed(() => xhttpDownloadError(streamObj.value))
const protocolList = computed(() => [...new Set([...protocols, draft.protocol])])
const networkList = computed(() => [...new Set([...networks(draft.protocol), draft.network])])
const securityList = computed(() => [
  ...new Set([...securities(draft.protocol, draft.network, settingsObj.value?.network), draft.security]),
])
const settingsControls = computed(() => {
  const fields = settingsFields(draft.protocol, settingsObj.value ?? {})
  if (
    draft.network === 'tcp' &&
    draft.security !== 'none' &&
    (draft.protocol === 'trojan' || (draft.protocol === 'vless' && settingsObj.value?.decryption === 'none'))
  ) {
    fields.push({ path: 'fallbacks', label: 'Xray 回落规则（JSON 数组）', kind: 'json' })
  }
  return fields
})
const streamControls = computed(() => streamFields(draft, streamObj.value ?? {}))
const rawSections = computed(
  () =>
    [
      { key: 'settings', label: '协议参数 JSON' },
      { key: 'stream', label: '传输与安全参数 JSON' },
      ...(hasSniffing(draft.protocol) ? [{ key: 'sniffing' as const, label: '流量嗅探 JSON' }] : []),
      { key: 'panel', label: '3x-ui 面板参数 JSON' },
    ] as const,
)
function changeProtocol(protocol: string) {
  pendingInputs.clear()
  Object.assign(draft, protocolDraft(protocol))
  draft.panel = '{}'
  error.value = ''
}
function changeNetwork(network: string) {
  switchNetwork(draft, network)
  error.value = ''
}
function changeSecurity(security: string) {
  switchSecurity(draft, security)
  error.value = ''
}
function updateSetting(path: string, value: any) {
  const obj = objectFrom(draft.settings)
  putField(obj, path, value)
  if (draft.protocol === 'shadowsocks' && path === 'method') obj.password = ssPassword(value)
  if (path === 'auth') obj.accounts = value === 'noauth' ? [] : [{ user: 'proxy', pass: ssPassword('') }]
  if (path === 'udp' && !value) delete obj.ip
  if (path === 'server.ipv6Enabled' && !value) {
    delete obj.server.ipv6Subnet
    delete obj.server.ipv6ExternalInterface
  }
  draft.settings = pretty(obj)
  if (path === 'decryption') clearInactiveFallbacks(draft)
  if (streamObj.value && !securities(draft.protocol, draft.network, obj.network).includes(draft.security))
    changeSecurity('none')
}
function updateStream(path: string, value: any) {
  const obj = objectFrom(draft.stream)
  if (path === 'hysteriaSettings.masquerade.type') obj.hysteriaSettings.masquerade = {}
  if (path === 'xdriveSettings.service') obj.xdriveSettings = { remoteFolder: '' }
  if (path === 'xhttpSettings.mode') setXhttpMode(obj.xhttpSettings, value)
  else putField(obj, path, value)
  draft.stream = pretty(obj)
}
async function submit() {
  if (saving.value) return
  saving.value = true
  error.value = ''
  savedMessage.value = ''
  try {
    const payload = {
      ...buildPayload(draft, props.source ? baseline.value : undefined),
      edit_revision: revision.value,
    }
    const url = '/api/admin/xui/inbounds'
    const res = props.source
      ? await apiPut<{ inbound?: XUIInboundSummary }>(url + '/' + props.source.id, payload)
      : await apiPost<{ inbound?: XUIInboundSummary }>(url, payload)
    if (props.source) {
      if (res?.inbound) Object.assign(draft, makeDraft(res.inbound))
      revision.value = res?.inbound?.edit_revision
      pendingInputs.clear()
      baseline.value = { ...toRaw(draft) }
      savedMessage.value = '入站已保存'
    }
    emit('saved', !props.source, res?.inbound)
  } catch (e) {
    error.value = e instanceof Error ? e.message : '提交失败'
    if (e instanceof TypeError || (e instanceof ApiError && e.status >= 500))
      error.value += '。请先核对列表中的入站，再决定是否重新提交。'
  } finally {
    saving.value = false
  }
}
</script>

<style scoped>
.form-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 0 16px;
}
.form-group,
.form-label {
  display: block;
  min-width: 0;
}
.form-section {
  border-top: 1px solid var(--border);
  padding-top: 14px;
  margin-top: 6px;
}
h4,
summary {
  margin: 0 0 12px;
  font-size: 14px;
}
summary {
  cursor: pointer;
  font-weight: 600;
}
.form-footer {
  border-top: 1px solid var(--border);
  margin-top: 12px;
  padding-top: 14px;
  display: flex;
  justify-content: space-between;
  align-items: center;
}
@media (max-width: 600px) {
  .form-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
