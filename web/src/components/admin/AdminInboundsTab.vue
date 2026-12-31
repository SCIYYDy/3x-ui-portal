<template>
  <div>
    <!-- 顶部全宽 3 列白色摘要卡（1:1 对齐 3X-UI 入站页顶栏） -->
    <div class="summary-strip cols-3">
      <div class="summary-item">
        <div class="summary-label">总上传 / 下载</div>
        <div class="summary-value">
          <span class="mono" style="font-size: 16px;">
            ↑ {{ formatBytes(summary.totalUp) }} / ↓ {{ formatBytes(summary.totalDown) }}
          </span>
        </div>
      </div>

      <div class="summary-item">
        <div class="summary-label">总流量</div>
        <div class="summary-value">
          <svg
            viewBox="0 0 24 24"
            width="17"
            height="17"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            stroke-linejoin="round"
            style="color: var(--text-secondary);"
            aria-hidden="true"
          >
            <path d="M21.21 15.89A10 10 0 1 1 8 2.83" />
            <path d="M22 12A10 10 0 0 0 12 2v10z" />
          </svg>
          <span>{{ formatBytes(summary.totalUp + summary.totalDown) }}</span>
        </div>
      </div>

      <div class="summary-item">
        <div class="summary-label">入站数量</div>
        <div class="summary-value">
          <svg
            viewBox="0 0 24 24"
            width="17"
            height="17"
            fill="none"
            stroke="currentColor"
            stroke-width="1.8"
            stroke-linecap="round"
            stroke-linejoin="round"
            style="color: var(--text-secondary);"
            aria-hidden="true"
          >
            <line x1="8" y1="6" x2="21" y2="6" />
            <line x1="8" y1="12" x2="21" y2="12" />
            <line x1="8" y1="18" x2="21" y2="18" />
            <line x1="3" y1="6" x2="3.01" y2="6" />
            <line x1="3" y1="12" x2="3.01" y2="12" />
            <line x1="3" y1="18" x2="3.01" y2="18" />
          </svg>
          <span>{{ inbounds.length }}</span>
          <span class="summary-value-unit">（已启用 {{ summary.enabled }} / 共 {{ inbounds.length }}）</span>
        </div>
      </div>
    </div>

    <!-- 主白色内容卡 -->
    <div class="card">
      <div class="table-toolbar">
        <div class="table-toolbar-left">
          <button type="button" class="btn btn-primary" @click="openCreate">
            <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
              <line x1="12" y1="5" x2="12" y2="19" />
              <line x1="5" y1="12" x2="19" y2="12" />
            </svg>
            添加入站
          </button>

          <button type="button" class="btn" :disabled="loading" @click="load(true)">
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
            <input v-model="keyword" class="input search-input" placeholder="搜索备注 / 端口 / 协议..." />
          </div>
        </div>
      </div>

      <div v-if="loadError" class="banner banner-danger" style="margin-bottom: 12px;">
        {{ loadError }}
      </div>

      <div class="table-wrap">
        <table class="table">
          <thead>
            <tr>
              <th>ID</th>
              <th>操作</th>
              <th>启用</th>
              <th>备注</th>
              <th>端口</th>
              <th>协议</th>
              <th>客户端</th>
              <th>流量</th>
              <th>到期时间</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="ib in filteredInbounds" :key="ib.id">
              <td class="mono">{{ ib.id }}</td>
              <td>
                <div style="display: inline-flex; align-items: center; gap: 2px;">
                  <button
                    type="button"
                    class="icon-action-btn"
                    title="编辑入站"
                    aria-label="编辑入站"
                    @click="openEdit(ib)"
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
                    :disabled="busyMap[`reset-${ib.id}`]"
                    @click="onResetTraffic(ib)"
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
                    @click="openDeleteModal(ib)"
                  >
                    <svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">
                      <polyline points="3 6 5 6 21 6" />
                      <path d="M19 6l-1 14a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2L5 6" />
                      <path d="M10 11v6" />
                      <path d="M14 11v6" />
                      <path d="M9 6V4a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2" />
                    </svg>
                  </button>
                </div>
              </td>
              <td>
                <button
                  type="button"
                  role="switch"
                  class="ant-switch"
                  :class="{ 'is-checked': ib.enable }"
                  :aria-checked="ib.enable"
                  :title="ib.enable ? '点击停用入站' : '点击启用入站'"
                  :disabled="busyMap[`enable-${ib.id}`]"
                  @click="onToggleEnable(ib)"
                >
                  <span class="ant-switch-handle" />
                </button>
              </td>
              <td>
                <strong>{{ ib.remark || ib.tag || `入站 #${ib.id}` }}</strong>
              </td>
              <td class="mono">
                <div>{{ ib.port }}</div>
                <div v-if="ib.listen" style="font-size: 11px; color: var(--text-muted);">{{ ib.listen }}</div>
              </td>
              <td>
                <div style="display: inline-flex; align-items: center; gap: 4px; flex-wrap: wrap;">
                  <span class="badge badge-purple">{{ ib.protocol }}</span>
                  <span class="badge badge-success">{{ (ib.network || 'tcp').toUpperCase() }}</span>
                  <span v-if="ib.security && ib.security !== 'none'" class="badge badge-info">{{ ib.security.toUpperCase() }}</span>
                </div>
              </td>
              <td>
                <span style="display: inline-flex; align-items: center; gap: 4px; color: var(--text-secondary);">
                  <svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <path d="M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2" />
                    <circle cx="9" cy="7" r="4" />
                    <path d="M23 21v-2a4 4 0 0 0-3-3.87" />
                    <path d="M16 3.13a4 4 0 0 1 0 7.75" />
                  </svg>
                  <span class="mono">{{ ib.client_count }}</span>
                </span>
              </td>
              <td>
                <span class="badge badge-purple mono">
                  {{ formatBytes((ib.up || 0) + (ib.down || 0)) }} /
                  {{ ib.total && ib.total > 0 ? formatBytes(ib.total) : '∞' }}
                </span>
              </td>
              <td>
                <span class="badge badge-purple mono">
                  {{ formatExpiryMs(ib.expiry_time) }}
                </span>
              </td>
            </tr>
            <tr v-if="!loading && filteredInbounds.length === 0">
              <td colspan="9" style="text-align: center; color: var(--text-muted);">
                {{ inbounds.length === 0 ? '暂无入站，请点击左上角「+ 添加入站」。' : '没有匹配的入站记录。' }}
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>

    <!-- 新建 / 编辑入站弹窗 -->
    <PanelModal
      :visible="formModal.visible"
      :title="formModal.editingId ? `编辑入站 #${formModal.editingId}` : '添加入站'"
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

      <form @submit.prevent="onSubmitForm">
        <fieldset :disabled="saving || formModal.createdWithoutId" class="panel-form-fieldset">
          <!-- 基本配置 -->
          <div class="grid-3">
            <div class="form-group">
              <label class="form-label">备注</label>
              <input v-model="draft.remark" class="input" placeholder="例如：HK-VLESS-WS" />
            </div>

            <div class="form-group">
              <label class="form-label">端口</label>
              <div style="display: flex; gap: 6px;">
                <input v-model.number="draft.port" type="number" min="1" max="65535" required class="input mono" />
                <button type="button" class="btn btn-sm" style="height: 32px;" @click="randomizePort">随机</button>
              </div>
            </div>

            <div class="form-group">
              <label class="form-label">监听地址</label>
              <input v-model="draft.listen" class="input mono" placeholder="留空监听全部，或 127.0.0.1" />
            </div>
          </div>

          <!-- 协议 / 传输 / 安全 -->
          <div class="grid-3">
            <div class="form-group">
              <label class="form-label">协议</label>
              <select v-model="draft.protocol" class="select">
                <option value="vless">vless</option>
                <option value="vmess">vmess</option>
                <option value="trojan">trojan</option>
                <option value="shadowsocks">shadowsocks</option>
              </select>
            </div>

            <div class="form-group">
              <label class="form-label">传输方式</label>
              <select v-model="draft.network" class="select">
                <option value="ws">WS (WebSocket)</option>
                <option value="grpc">gRPC</option>
                <option value="xhttp">XHTTP (SplitHTTP)</option>
                <option value="tcp">TCP (RAW)</option>
              </select>
            </div>

            <div class="form-group">
              <label class="form-label">传输安全</label>
              <select v-model="draft.security" class="select">
                <option value="none">无（前置反代 TLS 时推荐）</option>
                <option value="tls">TLS</option>
                <option value="reality">REALITY</option>
              </select>
            </div>
          </div>

          <!-- 启停与流量配额 -->
          <div class="grid-2">
            <div class="form-group">
              <label class="form-label">总流量上限 GB（0 表示不限）</label>
              <input v-model.number="draft.total_gb" type="number" min="0" step="0.5" class="input" />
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

          <!-- 动态传输参数 -->
          <div
            v-if="draft.network !== 'tcp'"
            style="border-top: 1px solid var(--border-subtle); padding-top: 12px; margin-top: 4px;"
          >
            <div v-if="draft.network === 'ws'" class="grid-2">
              <div class="form-group">
                <label class="form-label">WebSocket Path</label>
                <input v-model="draft.ws_path" class="input mono" placeholder="/ws" />
              </div>
              <div class="form-group">
                <label class="form-label">WebSocket Host（可选）</label>
                <input v-model="draft.ws_host" class="input mono" placeholder="ws.example.com" />
              </div>
            </div>

            <div v-else-if="draft.network === 'grpc'" class="form-group">
              <label class="form-label">gRPC ServiceName</label>
              <input v-model="draft.grpc_service_name" class="input mono" placeholder="例如：grpc-service" />
            </div>

            <div v-else-if="draft.network === 'xhttp'" class="grid-3">
              <div class="form-group">
                <label class="form-label">XHTTP Path</label>
                <input v-model="draft.xhttp_path" class="input mono" placeholder="/xhttp" />
              </div>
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
          </div>

          <!-- 动态安全参数 -->
          <div
            v-if="draft.security !== 'none'"
            style="border-top: 1px solid var(--border-subtle); padding-top: 12px; margin-top: 4px;"
          >
            <div v-if="draft.security === 'tls'" class="grid-3">
              <div class="form-group">
                <label class="form-label">TLS SNI 域名</label>
                <input v-model="draft.sni" class="input mono" placeholder="node.example.com" />
              </div>
              <div class="form-group">
                <label class="form-label">公钥证书路径（Cert File）</label>
                <input v-model="draft.cert_file" class="input mono" placeholder="/root/cert/fullchain.pem" />
              </div>
              <div class="form-group">
                <label class="form-label">私钥文件路径（Key File）</label>
                <input v-model="draft.key_file" class="input mono" placeholder="/root/cert/privkey.pem" />
              </div>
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
              <div class="form-group">
                <label class="form-label">最小客户端版本（minClientVer，留空在 Xray 26.7+ 会拒绝 Mihomo）</label>
                <input v-model="draft.reality_min_client_ver" class="input mono" placeholder="0.0.0" />
              </div>
            </div>
          </div>

          <!-- 高级 JSON 覆盖（可选折叠区） -->
          <details class="sub-fallback-details" style="margin-top: 8px;">
            <summary>高级 JSON 覆盖（可选，留空则按上方表单自动生成）</summary>
            <div style="margin-top: 10px;">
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
                  style="min-height: 80px;"
                  placeholder="留空则按上方传输/安全表单生成；填写合法 JSON 对象将直接覆盖 streamSettings"
                />
              </div>
              <div class="form-group">
                <label class="form-label">settings JSON 覆盖（编辑时后端仍自动保留已有 clients）</label>
                <textarea
                  v-model="draft.raw_settings"
                  class="textarea mono"
                  style="min-height: 76px;"
                  placeholder="留空则按协议自动生成"
                />
              </div>
              <div class="form-group" style="margin-bottom: 0;">
                <label class="form-label">sniffing JSON 覆盖</label>
                <textarea
                  v-model="draft.raw_sniffing"
                  class="textarea mono"
                  style="min-height: 64px;"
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

    <!-- 删除二次确认 & 套餐引用保护弹窗 -->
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
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import PanelModal from '../PanelModal.vue'
import { ApiError, apiDelete, apiGetCached, apiPost, apiPut, peekApiCache } from '../../api/client'
import { showToast } from '../../stores/auth'
import type { XUIInboundSummary } from '../../types'
import { formatBytes } from '../../utils/format'
import { isReliableEntityId, serializeBaseline } from '../../utils/panelCloseGuard'

const cachedInbounds = peekApiCache<{ inbounds: XUIInboundSummary[] }>('/api/admin/xui/inbounds')
const loading = ref(!cachedInbounds)
const loadError = ref('')
const inbounds = ref<XUIInboundSummary[]>(cachedInbounds?.inbounds || [])
let unmounted = false
const keyword = ref('')
const saving = ref(false)
const busyMap = reactive<Record<string, boolean>>({})

const formModal = reactive<{
  visible: boolean
  editingId: number | null
  editingSource: XUIInboundSummary | null
  savedMessage: string
  createdWithoutId: boolean
}>({
  visible: false,
  editingId: null,
  editingSource: null,
  savedMessage: '',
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
  network: 'ws',
  security: 'none',
  ws_path: '/ws',
  ws_host: '',
  grpc_service_name: '',
  xhttp_path: '/xhttp',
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
})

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
  formModal.createdWithoutId = false
  formCleanSnapshot.value = ''
}

const deleteModal = reactive<{
  target: XUIInboundSummary | null
  boundPlans: string[]
  busy: boolean
}>({
  target: null,
  boundPlans: [],
  busy: false,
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

const filteredInbounds = computed(() => {
  const kw = keyword.value.trim().toLowerCase()
  if (!kw) return inbounds.value
  return inbounds.value.filter((ib) => {
    return (
      (ib.remark || '').toLowerCase().includes(kw) ||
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

function randomizePort() {
  draft.port = Math.floor(10000 + Math.random() * 50000)
}

function parseCSVList(raw: string): string[] {
  return raw
    .split(/[,，\n]+/)
    .map((s) => s.trim())
    .filter(Boolean)
}

async function load(force = false) {
  if (force || inbounds.value.length === 0) {
    loading.value = true
  }
  loadError.value = ''
  try {
    const res = await apiGetCached<{ inbounds: XUIInboundSummary[] }>('/api/admin/xui/inbounds', {
      force,
      onRevalidate: (fresh) => {
        if (!unmounted) inbounds.value = fresh.inbounds || []
      },
    })
    if (!unmounted) inbounds.value = res.inbounds || []
  } catch (err: any) {
    loadError.value = err?.message || '读取 3x-ui 入站列表失败'
    showToast(loadError.value, 'error')
  } finally {
    loading.value = false
  }
}

function openCreate() {
  formModal.editingId = null
  formModal.editingSource = null
  formModal.savedMessage = ''
  formModal.createdWithoutId = false
  draft.remark = ''
  draft.enable = true
  draft.listen = ''
  randomizePort()
  draft.protocol = 'vless'
  draft.total_gb = 0
  draft.expiry_time = 0
  draft.network = 'ws'
  draft.security = 'none'
  draft.ws_path = '/ws'
  draft.ws_host = ''
  draft.grpc_service_name = ''
  draft.xhttp_path = '/xhttp'
  draft.xhttp_host = ''
  draft.xhttp_mode = 'auto'
  draft.sni = ''
  draft.cert_file = ''
  draft.key_file = ''
  draft.reality_dest = 'www.cloudflare.com:443'
  draft.reality_server_names_text = 'www.cloudflare.com'
  draft.reality_private_key = ''
  draft.reality_short_ids_text = ''
  draft.reality_min_client_ver = '0.0.0'
  draft.ss_method = 'aes-256-gcm'
  draft.ss_password = ''
  draft.raw_settings = ''
  draft.raw_stream_settings = ''
  draft.raw_sniffing = ''
  formCleanSnapshot.value = serializeDraft()
  formModal.visible = true
}

function openEdit(ib: XUIInboundSummary) {
  formModal.editingId = ib.id
  formModal.editingSource = ib
  formModal.savedMessage = ''
  formModal.createdWithoutId = false
  draft.remark = ib.remark || ''
  draft.enable = ib.enable
  draft.listen = ib.listen || ''
  draft.port = ib.port
  draft.protocol = (ib.protocol || 'vless').toLowerCase()
  draft.total_gb = ib.total && ib.total > 0 ? Number((ib.total / 1024 ** 3).toFixed(2)) : 0
  draft.expiry_time = ib.expiry_time || 0
  draft.network = (ib.network || 'tcp').toLowerCase()
  draft.security = (ib.security || 'none').toLowerCase()
  draft.ws_path = ib.ws_path || '/'
  draft.ws_host = ib.ws_host || ''
  draft.grpc_service_name = ib.grpc_service_name || ''
  draft.xhttp_path = ib.xhttp_path || '/'
  draft.xhttp_host = ib.xhttp_host || ''
  draft.xhttp_mode = ib.xhttp_mode || 'auto'
  draft.sni = ib.sni || ''
  draft.cert_file = ib.cert_file || ''
  draft.key_file = ib.key_file || ''
  draft.reality_dest = ib.reality_dest || ''
  draft.reality_server_names_text = (ib.reality_server_names || []).join(', ')
  draft.reality_private_key = ib.reality_private_key || ''
  draft.reality_short_ids_text = (ib.reality_short_ids || []).join(', ')
  draft.reality_min_client_ver = ib.reality_min_client_ver || ''
  draft.ss_method = ib.ss_method || 'aes-256-gcm'
  draft.ss_password = ib.ss_password || ''
  // Keep advanced override inputs blank by default so structured form edits take effect unless user explicitly overrides.
  draft.raw_settings = ''
  draft.raw_stream_settings = ''
  draft.raw_sniffing = ''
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
      showToast(`${label} 必须是 JSON 对象`, 'error')
      return false
    }
    return true
  } catch {
    showToast(`${label} 不是合法的 JSON 格式`, 'error')
    return false
  }
}

async function onSubmitForm() {
  if (saving.value) return
  if (!formModal.editingId && formModal.createdWithoutId) {
    showToast('入站已创建但未返回入站 ID，请点击右上角 × 关闭后从列表重新进入编辑', 'info')
    return
  }
  if (
    !validateOptionalJSON(draft.raw_stream_settings, 'streamSettings') ||
    !validateOptionalJSON(draft.raw_settings, 'settings') ||
    !validateOptionalJSON(draft.raw_sniffing, 'sniffing')
  ) {
    return
  }

  formModal.savedMessage = ''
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
    ws_path: draft.ws_path.trim(),
    ws_host: draft.ws_host.trim(),
    grpc_service_name: draft.grpc_service_name.trim(),
    xhttp_path: draft.xhttp_path.trim(),
    xhttp_host: draft.xhttp_host.trim(),
    xhttp_mode: draft.xhttp_mode,
    sni: draft.sni.trim(),
    cert_file: draft.cert_file.trim(),
    key_file: draft.key_file.trim(),
    reality_dest: draft.reality_dest.trim(),
    reality_server_names: parseCSVList(draft.reality_server_names_text),
    reality_private_key: draft.reality_private_key.trim(),
    reality_short_ids: parseCSVList(draft.reality_short_ids_text),
    reality_min_client_ver: draft.reality_min_client_ver.trim(),
    ss_method: draft.ss_method,
    ss_password: draft.ss_password.trim(),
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
      await load()
    } else {
      const res = await apiPost<{ status: string; inbound?: XUIInboundSummary }>('/api/admin/xui/inbounds', payload)
      if (isReliableEntityId(res?.inbound?.id)) {
        formModal.editingId = res.inbound.id
        formModal.editingSource = res.inbound
      } else {
        // 3x-ui may return 201 without inbound object/ID: never guess by port; lock further POST/PUT safely.
        formModal.createdWithoutId = true
      }
      formCleanSnapshot.value = submittedSnapshot
      if (serializeDraft() === submittedSnapshot) {
        formModal.savedMessage = formModal.editingId
          ? `入站 #${formModal.editingId} 已创建，继续修改并保存将更新此入站`
          : '入站已创建，但 3x-ui 未返回入站 ID；为防重复创建或误改其他入站，请点击右上角 × 关闭后从列表重新进入编辑'
      }
      showToast(formModal.editingId ? '入站已创建' : '入站已创建（未返回入站 ID，请关闭后从列表重新进入编辑）')
      await load(true)
    }
  } catch (err: any) {
    showToast(err?.message || '保存入站失败', 'error')
  } finally {
    saving.value = false
  }
}

async function onToggleEnable(ib: XUIInboundSummary) {
  const key = `enable-${ib.id}`
  busyMap[key] = true
  const nextEnable = !ib.enable
  try {
    await apiPost(`/api/admin/xui/inbounds/${ib.id}/enable`, { enable: nextEnable })
    ib.enable = nextEnable
    showToast(nextEnable ? `已启用入站 ${ib.remark || `#${ib.id}`}` : `已停用入站 ${ib.remark || `#${ib.id}`}`)
  } catch (err: any) {
    showToast(err?.message || '切换启停状态失败', 'error')
  } finally {
    busyMap[key] = false
  }
}

async function onResetTraffic(ib: XUIInboundSummary) {
  if (!window.confirm(`确定重置入站「${ib.remark || `#${ib.id}`}」的流量统计吗？`)) return
  const key = `reset-${ib.id}`
  busyMap[key] = true
  try {
    await apiPost(`/api/admin/xui/inbounds/${ib.id}/reset-traffic`)
    showToast('入站流量已重置')
    await load()
  } catch (err: any) {
    showToast(err?.message || '重置流量失败', 'error')
  } finally {
    busyMap[key] = false
  }
}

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
    const cleaned = res.cleaned_plans && res.cleaned_plans.length > 0
      ? `，并已清理套餐 ${res.cleaned_plans.join('、')} 中的绑定`
      : ''
    showToast(`入站已删除${cleaned}`)
    deleteModal.target = null
    deleteModal.boundPlans = []
    await load()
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

onMounted(() => load())
onBeforeUnmount(() => {
  unmounted = true
})
</script>
