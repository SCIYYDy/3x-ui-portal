<template>
  <div>
    <!-- 顶部标签导航栏（复用 .tabs / .tab-btn，样式对齐运维概览） -->
    <div class="settings-tabs-bar">
      <div class="tabs settings-tabs" role="tablist" aria-label="系统设置分组">
        <button
          v-for="(tab, idx) in SETTINGS_TABS"
          :id="`settings-tab-${tab.key}`"
          :key="tab.key"
          :ref="(el) => setTabBtnRef(tab.key, el)"
          type="button"
          role="tab"
          class="tab-btn"
          :class="{ active: activeTab === tab.key }"
          :aria-selected="activeTab === tab.key"
          :aria-controls="`settings-panel-${tab.key}`"
          :tabindex="activeTab === tab.key ? 0 : -1"
          :data-settings-tab="tab.key"
          @click="selectTab(tab.key)"
          @keydown="onTabKeydown($event, idx)"
        >
          <span>{{ tab.label }}</span>
          <span
            v-if="tabErrorCounts[tab.key] > 0"
            class="settings-tab-error-badge"
            :title="`有 ${tabErrorCounts[tab.key]} 项校验错误`"
          >
            {{ tabErrorCounts[tab.key] }}
          </span>
          <span
            v-else-if="dirtyTabSet.has(tab.key)"
            class="settings-tab-dirty-dot"
            title="有未保存更改"
            aria-label="有未保存更改"
          />
        </button>
      </div>
    </div>

    <!-- 顶部状态与保存条 -->
    <div class="status-bar-card">
      <div class="status-bar-left">
        <strong style="font-size: 14px;">系统设置</strong>
        <span class="status-bar-meta">「保存设置」统一提交全部分组修改；同步规则集会自动先保存未提交修改，图标上传即时生效</span>
        <span v-if="isDirty" class="badge badge-warning">未保存：{{ dirtyTabLabels }}</span>
        <span v-if="totalErrorCount > 0" class="badge badge-danger">{{ totalErrorCount }} 项待修正</span>
        <span v-if="activeBackgroundTaskText" class="badge badge-info">{{ activeBackgroundTaskText }}</span>
      </div>
      <div class="status-bar-actions">
        <button type="button" class="btn btn-primary btn-sm" :disabled="isSettingsMutationLocked" @click="onSave">
          {{ saving ? '保存中...' : '保存设置' }}
        </button>
      </div>
    </div>

    <!-- 常驻隐藏文件选择器：切换标签时不卸载，确保上传流程与状态不中断 -->
    <input
      ref="siteLogoInputRef"
      type="file"
      accept=".png,.ico,.webp,.jpg,.jpeg,image/png,image/x-icon,image/vnd.microsoft.icon,image/webp,image/jpeg"
      style="display: none;"
      @change="onSiteLogoSelected"
    />
    <input
      ref="uploadInputRef"
      type="file"
      accept=".txt,.yaml,.yml"
      style="display: none;"
      @change="onUploadFileSelected"
    />

    <div v-if="loading" class="card" style="color: var(--text-muted);">加载设置中...</div>
    <template v-else>
      <!-- 分组 1：基础设置（3x-ui 连接 + 门户与订阅外观） -->
      <section
        id="settings-panel-basic"
        class="settings-tab-panel"
        role="tabpanel"
        aria-labelledby="settings-tab-basic"
        :hidden="activeTab !== 'basic'"
        v-show="activeTab === 'basic'"
      >
        <fieldset class="panel-form-fieldset" :disabled="isSettingsMutationLocked">
        <div class="grid-2">
          <div class="card">
            <div class="card-header">
              <h3 class="card-title">3x-ui 连接</h3>
              <button type="button" class="btn btn-sm" :disabled="testing || isSettingsMutationLocked" @click="onTest">
                {{ testing ? '测试中...' : '测试连通并拉取入站' }}
              </button>
            </div>
            <div class="form-group">
              <label class="form-label" for="setting-field-xui-base_url">3x-ui Base URL（支持子路径）</label>
              <input
                id="setting-field-xui-base_url"
                v-model="form.xui.base_url"
                class="input mono"
                placeholder="http://127.0.0.1:2053/panel-path"
              />
              <div class="form-hint">兼容 3x-ui v3.x（Bearer Token / Session）与 v2.x，支持带子路径面板地址。</div>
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
          </div>

          <div class="card">
            <div class="card-header">
              <h3 class="card-title">门户与订阅外观</h3>
            </div>
            <div class="grid-2" style="gap: 10px;">
              <div class="form-group">
                <label class="form-label" for="setting-field-site_name">站点名称</label>
                <input id="setting-field-site_name" v-model="form.site_name" class="input" placeholder="Portal" />
              </div>
              <div class="form-group">
                <label class="form-label" for="setting-field-sub_title">订阅 Profile 标题</label>
                <input id="setting-field-sub_title" v-model="form.sub_title" class="input" placeholder="团队节点订阅" />
              </div>
            </div>
            <div class="form-group">
              <label class="form-label">浏览器标签页图标（Tab Logo）</label>
              <div class="site-logo-panel">
                <div class="site-logo-preview-group">
                  <div class="site-logo-thumb" :class="{ 'is-empty': !siteLogoUrl }">
                    <img v-if="siteLogoUrl" :src="siteLogoUrl" alt="Tab Logo 预览" class="site-logo-thumb-img" />
                    <svg v-else width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                      <circle cx="12" cy="12" r="9" />
                      <path d="M3.6 9h16.8M3.6 15h16.8M12 3a14 14 0 0 1 0 18M12 3a14 14 0 0 0 0 18" />
                    </svg>
                  </div>
                  <div class="site-logo-tab-mock" title="浏览器标签页效果预览">
                    <img v-if="siteLogoUrl" :src="siteLogoUrl" alt="" class="site-logo-tab-icon" />
                    <span v-else class="site-logo-tab-dot" />
                    <span class="site-logo-tab-title">{{ form.site_name || 'Portal' }}</span>
                  </div>
                  <span v-if="!siteLogoUrl" class="site-logo-status-text">使用默认图标</span>
                </div>
                <div class="site-logo-actions">
                  <button
                    type="button"
                    class="btn btn-sm"
                    :disabled="siteLogoUploading || siteLogoDeleting"
                    @click="triggerSiteLogoUpload"
                  >
                    {{ siteLogoUploading ? '上传中...' : '上传图标' }}
                  </button>
                  <button
                    type="button"
                    class="btn btn-sm"
                    :disabled="!siteLogoUrl || siteLogoUploading || siteLogoDeleting"
                    @click="onDeleteSiteLogo"
                  >
                    {{ siteLogoDeleting ? '恢复中...' : '恢复默认' }}
                  </button>
                </div>
              </div>
              <div class="form-hint">支持 PNG / ICO / WebP / JPG（最大 2 MB，推荐 64×64 或 128×128 正方形），上传后立即生效并持久保存在数据目录。</div>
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
            <div class="form-group" style="margin-bottom: 0;">
              <label class="form-label">站点公告</label>
              <textarea v-model="form.announcement" class="textarea" style="min-height: 96px;" />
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
        </fieldset>
      </section>

      <!-- 分组 2：设备监控（HWID 设备管控与节点探活 + 网卡流量监控设置） -->
      <section
        id="settings-panel-monitor"
        class="settings-tab-panel"
        role="tabpanel"
        aria-labelledby="settings-tab-monitor"
        :hidden="activeTab !== 'monitor'"
        v-show="activeTab === 'monitor'"
      >
        <fieldset class="panel-form-fieldset" :disabled="isSettingsMutationLocked">
        <div class="grid-2">
          <div class="card">
            <div class="card-header">
              <h3 class="card-title">HWID 设备管控与节点探活</h3>
            </div>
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
                <label class="form-label" for="setting-field-self_unbind_weekly_limit">成员每 7 天自助解绑上限</label>
                <input
                  id="setting-field-self_unbind_weekly_limit"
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
                <label class="form-label" for="setting-field-probe_interval_seconds">单机节点探活间隔（秒）</label>
                <input
                  id="setting-field-probe_interval_seconds"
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

          <div class="card">
            <div class="card-header">
              <h3 class="card-title">网卡流量监控设置</h3>
            </div>
            <div class="grid-2" style="gap: 10px;">
              <div class="form-group">
                <label class="form-label" for="setting-field-traffic_sample_interval_seconds">采样周期（秒）</label>
                <input
                  id="setting-field-traffic_sample_interval_seconds"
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
                <label class="form-label" for="setting-field-traffic_nic_factor">网卡双向折算系数（1.0–4.0）</label>
                <input
                  id="setting-field-traffic_nic_factor"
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
                <label class="form-label" for="setting-field-traffic_alert_ratio_percent">非节点异常告警占比（%）</label>
                <input
                  id="setting-field-traffic_alert_ratio_percent"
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
                <label class="form-label" for="setting-field-traffic_alert_min_mb">非节点告警最低流量阈值（MB）</label>
                <input
                  id="setting-field-traffic_alert_min_mb"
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
        </fieldset>
      </section>

      <!-- 分组 3：Clash 参数（自动测速与传输优化） -->
      <section
        id="settings-panel-clash"
        class="settings-tab-panel"
        role="tabpanel"
        aria-labelledby="settings-tab-clash"
        :hidden="activeTab !== 'clash'"
        v-show="activeTab === 'clash'"
      >
        <fieldset class="panel-form-fieldset" :disabled="isSettingsMutationLocked">
        <div class="card">
          <div class="card-header">
            <h3 class="card-title">Clash 订阅参数与自动测速（auto）策略组</h3>
            <span class="status-bar-meta">DNS 默认采用国内 DoH + UDP Bootstrap，已移除不可达海外 fallback</span>
          </div>
          <div class="grid-4" style="gap: 10px;">
            <div class="form-group">
              <label class="form-label" for="setting-field-clash_auto_group_name">auto 策略组名称</label>
              <input id="setting-field-clash_auto_group_name" v-model="form.clash_auto_group_name" class="input mono" placeholder="auto" />
              <div class="form-hint">修改后「分流规则」中的目标策略组下拉与校验会实时同步。</div>
            </div>
            <div class="form-group">
              <label class="form-label" for="setting-field-clash_auto_interval">测速间隔（秒，60–3600）</label>
              <input
                id="setting-field-clash_auto_interval"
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
              <label class="form-label" for="setting-field-clash_auto_tolerance">容差阈值（ms，0–500）</label>
              <input
                id="setting-field-clash_auto_tolerance"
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
              <label class="form-label" for="setting-field-clash_auto_timeout">单次超时（ms，500–10000）</label>
              <input
                id="setting-field-clash_auto_timeout"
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
              <label class="form-label" for="setting-field-clash_auto_url">auto 测速 URL</label>
              <input
                id="setting-field-clash_auto_url"
                v-model="form.clash_auto_url"
                class="input mono"
                :class="{ 'is-invalid': Boolean(fieldErrors.clash_auto_url) }"
                placeholder="https://www.gstatic.com/generate_204"
              />
              <div v-if="fieldErrors.clash_auto_url" class="form-error">{{ fieldErrors.clash_auto_url }}</div>
            </div>
            <div class="form-group">
              <label class="form-label" for="setting-field-clash_grpc_user_agent">默认 gRPC User-Agent（过 Cloudflare 边缘防 403）</label>
              <input id="setting-field-clash_grpc_user_agent" v-model="form.clash_grpc_user_agent" class="input mono" placeholder="留空自动使用 Chrome 桌面端 UA" />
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
        </fieldset>
      </section>

      <!-- 分组 4：分流规则（按真实生效优先级从上到下排布） -->
      <section
        id="settings-panel-rules"
        class="settings-tab-panel"
        role="tabpanel"
        aria-labelledby="settings-tab-rules"
        :hidden="activeTab !== 'rules'"
        v-show="activeTab === 'rules'"
      >
        <fieldset class="panel-form-fieldset" :disabled="isSettingsMutationLocked">
        <div class="card">
          <div class="card-header" style="flex-wrap: wrap; gap: 8px;">
            <div>
              <h3 class="card-title">Clash 分流规则</h3>
              <div class="form-hint" style="margin: 2px 0 0; line-height: 1.55;">
                按实际生效优先级从上到下排布。默认托管规则集上游为
                <a
                  href="https://github.com/Loyalsoldier/clash-rules"
                  target="_blank"
                  rel="noopener noreferrer"
                  class="inline-link"
                >Loyalsoldier/clash-rules</a>，由本门户拉取缓存并通过 <span class="mono">/clash-rules/*.txt</span> 免登录只读托管，客户端无需直连 GitHub。
              </div>
            </div>
            <div class="btn-group">
              <button type="button" class="btn btn-sm" :disabled="rulesetsLoading || isSettingsMutationLocked" @click="loadRulesets(true)">
                {{ rulesetsLoading ? '刷新中...' : '刷新状态' }}
              </button>
              <button type="button" class="btn btn-sm" :disabled="isSettingsMutationLocked" @click="restoreDefaultFiveRulesets">恢复默认 5 套</button>
              <button
                type="button"
                class="btn btn-primary btn-sm"
                :disabled="isSettingsMutationLocked"
                title="将先自动保存全部分组的未提交修改，再执行全量同步"
                @click="onSyncAllRulesets"
              >
                {{ syncingAll ? '同步中...' : '立即全量同步' }}
              </button>
            </div>
          </div>

          <!-- 顶部控制栏 -->
          <div class="grid-3" style="gap: 10px; margin-bottom: 14px;">
            <div class="form-group" style="margin-bottom: 0;">
              <label class="form-label">规则模式</label>
              <select v-model="form.clash_ruleset_mode" class="select">
                <option value="managed">托管规则集 + 前置自定义规则（推荐）</option>
                <option value="manual">纯手动规则模式（仅使用下方自定义规则）</option>
              </select>
            </div>
            <div class="form-group" style="margin-bottom: 0;">
              <label class="form-label" for="setting-field-clash_ruleset_sync_hours">自动同步周期（小时，0 仅手动）</label>
              <input
                id="setting-field-clash_ruleset_sync_hours"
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

          <!-- 区块 ①：前置自定义规则 -->
          <div class="rules-section">
            <div class="rules-section-header">
              <div>
                <h4 class="rules-section-title">
                  <span class="rules-step-badge">1</span>
                  <span>
                    {{
                      form.clash_ruleset_mode === 'managed'
                        ? '前置自定义规则（高优先级，排在托管规则集之前生效）'
                        : '手动分流规则（纯手动模式下全权接管，留空使用内置国内直连规则）'
                    }}
                  </span>
                </h4>
                <div class="form-hint" style="margin: 3px 0 0 28px;">
                  支持上方单行快捷插入或直接批量粘贴；保存时服务端严格按 Mihomo 语法校验、自动去除完全重复规则并干跑 YAML。
                </div>
              </div>
            </div>

            <!-- 单行快捷插入表单 -->
            <div class="rules-quick-bar">
              <select v-model="quickRule.type" class="select mono rules-quick-type" aria-label="规则类型">
                <option v-for="rt in QUICK_INSERT_RULE_TYPES" :key="rt" :value="rt">{{ rt }}</option>
              </select>

              <input
                v-model="quickRule.value"
                class="input mono rules-quick-value"
                :list="quickRule.type === 'RULE-SET' ? 'enabled-rulesets-datalist' : undefined"
                :placeholder="ruleValuePlaceholder(quickRule.type)"
                @keydown.enter.prevent="insertQuickRule"
              />
              <datalist id="enabled-rulesets-datalist">
                <option v-for="rs in enabledRulesetOptions" :key="rs.name" :value="rs.name" />
              </datalist>

              <select v-model="quickRule.target" class="select rules-quick-target" aria-label="目标策略组">
                <optgroup v-if="proxyGroupTargets.length > 0" label="订阅策略组（动态）">
                  <option v-for="t in proxyGroupTargets" :key="t.value" :value="t.value">{{ t.label }}</option>
                </optgroup>
                <optgroup v-if="actionTargets.length > 0" label="Mihomo 内置动作">
                  <option v-for="t in actionTargets" :key="t.value" :value="t.value">{{ t.label }}</option>
                </optgroup>
              </select>

              <label
                class="rules-no-resolve"
                :class="{ 'is-disabled': !quickRuleAllowsNoResolve }"
                :title="quickRuleAllowsNoResolve ? '避免本地 DNS 泄漏（适用于 IP / GEOIP / RULE-SET）' : '当前规则类型不支持 no-resolve'"
              >
                <input
                  v-model="quickRule.noResolve"
                  type="checkbox"
                  :disabled="!quickRuleAllowsNoResolve"
                />
                <span class="mono">no-resolve</span>
              </label>

              <button type="button" class="btn btn-primary btn-sm" @click="insertQuickRule">+ 插入规则</button>
            </div>

            <!-- 原生等宽文本框 -->
            <textarea
              id="setting-field-clash_rules_template"
              v-model="form.clash_rules_template"
              class="textarea mono"
              :class="{ 'is-invalid': combinedRuleErrors.length > 0 }"
              style="min-height: 150px; font-size: 12.5px; line-height: 1.55;"
              :placeholder="
                form.clash_ruleset_mode === 'managed'
                  ? `# 示例（支持 # 注释与空行）\nDOMAIN-SUFFIX,corp.example.com,DIRECT\nDOMAIN-SUFFIX,custom.example.org,${selectGroupName}`
                  : `DOMAIN-SUFFIX,example.com,DIRECT\nGEOIP,CN,DIRECT\nMATCH,${fallbackGroupName}`
              "
            />

            <!-- 实时解析与校验反馈 -->
            <div class="rules-feedback-bar">
              <div style="display: flex; align-items: center; gap: 6px; flex-wrap: wrap;">
                <span class="badge badge-info">有效规则 {{ rulesAnalysis.validCount }} 条</span>
                <span v-if="combinedRuleErrors.length > 0" class="badge badge-danger">
                  语法 / 冲突错误 {{ combinedRuleErrors.length }} 处
                </span>
                <span v-else class="badge badge-success">语法校验通过</span>
                <span v-if="rulesAnalysis.duplicates.length > 0" class="badge badge-warning">
                  发现 {{ rulesAnalysis.duplicates.length }} 条重复（保存时自动去重）
                </span>
              </div>

              <button
                v-if="rulesAnalysis.hasProxyTypo"
                type="button"
                class="btn btn-outline-primary btn-sm"
                @click="onReplaceProxyTypo"
              >
                一键将 PROXY 替换为 {{ selectGroupName }}
              </button>
            </div>

            <div v-if="rulesAnalysis.matchTruncationLine !== null" class="rules-feedback-list is-warning">
              <strong>MATCH 截断提醒：</strong>
              第 {{ rulesAnalysis.matchTruncationLine }} 行包含 <code>MATCH</code> 兜底规则，其后的
              {{ form.clash_ruleset_mode === 'managed' ? '自定义规则与下方自托管规则集' : '后续自定义规则' }}
              将不会被匹配到；如非刻意全量接管，请移除或将其置于末尾。
            </div>

            <div v-if="combinedRuleErrors.length > 0" class="rules-feedback-list is-error">
              <strong>请修正以下错误后再保存：</strong>
              <ul>
                <li v-for="(err, idx) in combinedRuleErrors" :key="`${err.line}-${idx}`">
                  {{ err.message }}
                </li>
              </ul>
            </div>

            <div v-if="rulesAnalysis.duplicates.length > 0" class="rules-feedback-list is-warning">
              <strong>检测到完全重复规则（保存时将自动去重，保留首次出现优先级）：</strong>
              <ul>
                <li v-for="dup in rulesAnalysis.duplicates" :key="`${dup.line}-${dup.firstLine}`">
                  第 {{ dup.line }} 行与第 {{ dup.firstLine }} 行重复：<span class="mono">{{ dup.rule }}</span>
                </li>
              </ul>
            </div>
          </div>

          <!-- 区块 ②：自托管规则集（managed 模式下展示与生效） -->
          <div v-if="form.clash_ruleset_mode === 'managed'" class="rules-section">
            <div class="rules-section-header">
              <div>
                <h4 class="rules-section-title">
                  <span class="rules-step-badge">2</span>
                  <span>自托管规则集（<span class="mono">RULE-SET</span>，按表格从上到下顺序生成并匹配）</span>
                </h4>
                <div class="form-hint" style="margin: 3px 0 0 28px;">
                  支持自由增删、启停、调整匹配顺序及自定义目标策略组；仅「已启用且已缓存就绪」的规则集写入订阅 YAML。
                </div>
              </div>
              <button type="button" class="btn btn-outline-primary btn-sm" :disabled="isSettingsMutationLocked" @click="openAddRulesetModal">
                + 添加托管规则集
              </button>
            </div>

            <div class="table-wrap">
              <table class="table">
                <thead>
                  <tr>
                    <th style="width: 78px;">顺序</th>
                    <th style="width: 58px;">启用</th>
                    <th>规则集 / 行为</th>
                    <th style="min-width: 170px;">匹配目标</th>
                    <th>来源与状态</th>
                    <th style="min-width: 240px;">上游拉取地址</th>
                    <th>规则数 / 上次同步</th>
                    <th>操作</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="(rs, idx) in form.clash_rulesets" :key="rs.name">
                    <td>
                      <div class="rules-order-cell">
                        <button
                          type="button"
                          class="rules-order-btn"
                          title="上移"
                          :disabled="idx === 0"
                          @click="moveRuleset(idx, -1)"
                        >
                          ↑
                        </button>
                        <button
                          type="button"
                          class="rules-order-btn"
                          title="下移"
                          :disabled="idx === form.clash_rulesets.length - 1"
                          @click="moveRuleset(idx, 1)"
                        >
                          ↓
                        </button>
                      </div>
                    </td>
                    <td>
                      <button
                        type="button"
                        role="switch"
                        class="ant-switch"
                        :class="{ 'is-checked': rs.enabled }"
                        :aria-checked="rs.enabled"
                        :title="rs.enabled ? '点击停用该规则集' : '点击启用该规则集'"
                        @click="rs.enabled = !rs.enabled"
                      >
                        <span class="ant-switch-handle" />
                      </button>
                    </td>
                    <td>
                      <strong class="mono">{{ rs.name }}</strong>
                      <div style="margin-top: 4px;">
                        <select
                          v-model="form.clash_rulesets[idx].behavior"
                          class="select mono"
                          style="height: 26px; font-size: 11.5px; padding: 0 6px; width: 102px;"
                        >
                          <option value="domain">domain</option>
                          <option value="ipcidr">ipcidr</option>
                          <option value="classical">classical</option>
                        </select>
                      </div>
                    </td>
                    <td>
                      <select
                        v-model="form.clash_rulesets[idx].target"
                        class="select"
                        style="height: 30px; font-size: 12.5px;"
                      >
                        <option
                          v-if="rs.target && !effectiveRuleTargets.some((t) => t.value === rs.target)"
                          :value="rs.target"
                        >
                          {{ rs.target }}（当前无效，请重选）
                        </option>
                        <optgroup v-if="proxyGroupTargets.length > 0" label="订阅策略组">
                          <option v-for="t in proxyGroupTargets" :key="t.value" :value="t.value">{{ t.label }}</option>
                        </optgroup>
                        <optgroup v-if="actionTargets.length > 0" label="内置动作">
                          <option v-for="t in actionTargets" :key="t.value" :value="t.value">{{ t.label }}</option>
                        </optgroup>
                      </select>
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
                      <div v-if="rulesetStatusOf(rs.name)?.last_error" class="form-error" style="margin-top: 4px; max-width: 210px;">
                        {{ rulesetStatusOf(rs.name)?.last_error }}
                      </div>
                    </td>
                    <td>
                      <input
                        v-model="form.clash_rulesets[idx].upstream_url"
                        class="input mono"
                        style="font-size: 12px;"
                        :placeholder="
                          rs.source === 'uploaded'
                            ? '本地上传模式（可选填恢复地址）'
                            : `https://github.com/Loyalsoldier/clash-rules/releases/latest/download/${rs.name}.txt`
                        "
                      />
                    </td>
                    <td class="mono" style="white-space: nowrap; font-size: 12px;">
                      <template v-if="rulesetStatusOf(rs.name)?.ready">
                        <div>{{ rulesetStatusOf(rs.name)?.rule_count || 0 }} 条 · {{ formatBytes(rulesetStatusOf(rs.name)?.size_bytes || 0) }}</div>
                      </template>
                      <div v-else style="color: var(--text-muted);">未缓存</div>
                      <div class="form-hint" style="margin: 2px 0 0; font-size: 11px;">
                        {{ rulesetStatusOf(rs.name)?.last_sync_at ? formatTimeShort(rulesetStatusOf(rs.name)?.last_sync_at) : '尚未同步' }}
                      </div>
                    </td>
                    <td style="white-space: nowrap;">
                      <div class="btn-group">
                        <button
                          type="button"
                          class="btn btn-sm"
                          :disabled="isSettingsMutationLocked || rs.source === 'uploaded'"
                          title="将先自动保存全部分组的未提交修改，再同步该规则集"
                          @click="onSyncOneRuleset(rs.name)"
                        >
                          {{ syncingName === rs.name ? '同步中...' : '同步' }}
                        </button>
                        <button
                          type="button"
                          class="btn btn-sm"
                          :disabled="isSettingsMutationLocked"
                          @click="triggerUpload(rs.name)"
                        >
                          {{ uploadingName === rs.name ? '上传中...' : '上传覆盖' }}
                        </button>
                        <button
                          v-if="rs.source === 'uploaded'"
                          type="button"
                          class="btn btn-sm"
                          :disabled="isSettingsMutationLocked"
                          @click="onRestoreRuleset(rs.name)"
                        >
                          {{ restoringName === rs.name ? '恢复中...' : '恢复地址同步' }}
                        </button>
                        <button
                          type="button"
                          class="btn btn-soft-danger btn-sm"
                          :disabled="isSettingsMutationLocked"
                          @click="onDeleteRuleset(rs)"
                        >
                          {{ deletingName === rs.name ? '删除中...' : '删除' }}
                        </button>
                      </div>
                    </td>
                  </tr>
                  <tr v-if="form.clash_rulesets.length === 0">
                    <td colspan="8" style="text-align: center; color: var(--text-muted);">
                      当前暂无托管规则集，可点击右上角「+ 添加托管规则集」或「恢复默认 5 套」。
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>

          <!-- 区块 ③：内置兜底规则（只读展示） -->
          <div v-if="form.clash_ruleset_mode === 'managed'" class="rules-section">
            <div class="rules-section-header" style="margin-bottom: 8px;">
              <h4 class="rules-section-title">
                <span class="rules-step-badge">3</span>
                <span>内置兜底规则（只读，在所有托管规则集之后生效）</span>
              </h4>
            </div>
            <div class="rules-fallback-chain mono">
              <span class="rules-fallback-item">GEOIP,LAN,DIRECT</span>
              <span class="rules-fallback-arrow">→</span>
              <span class="rules-fallback-item">GEOIP,CN,DIRECT</span>
              <span class="rules-fallback-arrow">→</span>
              <span class="rules-fallback-item">MATCH,{{ fallbackGroupName }}</span>
            </div>
          </div>
        </div>
        </fieldset>
      </section>
    </template>

    <!-- 添加托管规则集弹窗 -->
    <PanelModal
      :visible="addRulesetModal.visible"
      :title="addRulesetModal.editingIndex !== null ? '编辑已添加的托管规则集' : '添加托管规则集'"
      :dirty="isAddRulesetDirty"
      :busy="isSettingsMutationLocked"
      :saved-message="addRulesetModal.savedMessage"
      box-style="max-width: 520px;"
      test-id="admin-settings-add-ruleset-modal"
      @close="closeAddRulesetModal"
    >
      <form @submit.prevent="confirmAddRuleset">
        <fieldset class="panel-form-fieldset" :disabled="isSettingsMutationLocked">
          <div class="grid-2" style="gap: 10px;">
            <div class="form-group">
              <label class="form-label">标识名（小写字母/数字/-/_）</label>
              <input
                v-model="addRulesetModal.name"
                class="input mono"
                required
                placeholder="例如 custom_ai 或 reject"
              />
              <div class="form-hint">公开托管路径为 <span class="mono">/clash-rules/{{ addRulesetModal.name.trim().toLowerCase() || 'name' }}.txt</span></div>
            </div>
            <div class="form-group">
              <label class="form-label">规则行为（behavior）</label>
              <select v-model="addRulesetModal.behavior" class="select mono">
                <option value="domain">domain（域名列表）</option>
                <option value="ipcidr">ipcidr（IP 段列表）</option>
                <option value="classical">classical（经典混合规则）</option>
              </select>
            </div>
          </div>

          <div class="grid-2" style="gap: 10px;">
            <div class="form-group">
              <label class="form-label">匹配目标策略组</label>
              <select v-model="addRulesetModal.target" class="select" required>
                <optgroup v-if="proxyGroupTargets.length > 0" label="订阅策略组（动态）">
                  <option v-for="t in proxyGroupTargets" :key="t.value" :value="t.value">{{ t.label }}</option>
                </optgroup>
                <optgroup v-if="actionTargets.length > 0" label="Mihomo 内置动作">
                  <option v-for="t in actionTargets" :key="t.value" :value="t.value">{{ t.label }}</option>
                </optgroup>
              </select>
            </div>
            <div class="form-group">
              <label class="form-label">来源方式</label>
              <select v-model="addRulesetModal.source" class="select">
                <option value="url">远程地址同步（url）</option>
                <option value="uploaded">本地上传文件（uploaded）</option>
              </select>
            </div>
          </div>

          <div v-if="addRulesetModal.source === 'url'" class="form-group">
            <label class="form-label">上游拉取地址（http / https）</label>
            <input
              v-model="addRulesetModal.upstream_url"
              class="input mono"
              required
              placeholder="https://github.com/Loyalsoldier/clash-rules/releases/latest/download/reject.txt"
            />
          </div>
          <div v-else class="form-hint" style="margin-bottom: 12px;">
            添加后请点击表格中该行的「上传覆盖」上传规则文件（支持 YAML payload 或纯文本逐行规则）。
          </div>

          <label style="display: flex; align-items: center; gap: 8px; cursor: pointer; font-size: 13px; margin-bottom: 14px;">
            <input v-model="addRulesetModal.enabled" type="checkbox" />
            添加后立即启用
          </label>

          <div class="btn-group" style="justify-content: flex-end;">
            <button type="submit" class="btn btn-primary" :disabled="isSettingsMutationLocked">
              {{ addRulesetModal.editingIndex !== null ? '保存修改' : '确认添加' }}
            </button>
          </div>
        </fieldset>
        </form>
    </PanelModal>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch, type ComponentPublicInstance } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import PanelModal from '../PanelModal.vue'
import {
  apiDelete,
  apiGetCached,
  apiPost,
  apiPut,
  apiUpload,
  peekApiCache,
  setApiCacheData,
} from '../../api/client'
import { authState, showToast } from '../../stores/auth'
import type {
  AdminRulesetsResponse,
  AdminSettingsResponse,
  ClashRuleTargetOption,
  ClashRuleValidationError,
  ClashRulesetBehavior,
  ClashRulesetConfig,
  ClashRulesetSource,
  ClashRulesetStatus,
  SiteSettings,
  XUIInboundSummary,
} from '../../types'
import {
  NO_RESOLVE_RULE_TYPES,
  QUICK_INSERT_RULE_TYPES,
  RULESET_NAME_RE,
  analyzeClashRules,
  computeEffectiveRuleTargets,
  findFallbackGroupName,
  findSelectGroupName,
  replaceProxyTarget,
  ruleValuePlaceholder,
} from '../../utils/clashRules'
import { formatBytes, formatTimeShort } from '../../utils/format'
import { applySiteFavicon } from '../../utils/favicon'
import { serializeBaseline } from '../../utils/panelCloseGuard'
import {
  DEFAULT_SETTINGS_TAB,
  SETTINGS_TABS,
  type SettingsTabKey,
  cloneSiteSettings,
  computeDirtySettingsTabs,
  computeSettingsTabErrorCounts,
  createSettingsTabSnapshots,
  getNextTabKeyForKeyboard,
  getSettingsTabLabel,
  inferServerSettingsErrorLocation,
  locateFirstSettingsValidationError,
  parseSettingsTab,
  patchPersistedRulesetInBaseline,
  serializeSettingsForm,
  shouldApplyPutResponseToForm,
} from '../../utils/settingsTabs'

const route = useRoute()
const router = useRouter()

const activeTab = ref<SettingsTabKey>(parseSettingsTab(route.query.tab))
const tabBtnRefs = reactive<Partial<Record<SettingsTabKey, HTMLButtonElement | null>>>({})

function setTabBtnRef(key: SettingsTabKey, el: Element | ComponentPublicInstance | null) {
  tabBtnRefs[key] = el instanceof HTMLButtonElement ? el : null
}

function selectTab(key: SettingsTabKey, options: { focus?: boolean } = {}) {
  const changed = activeTab.value !== key
  activeTab.value = key

  const nextQueryTab = key === DEFAULT_SETTINGS_TAB ? undefined : key
  const currentQueryTab = Array.isArray(route.query.tab) ? route.query.tab[0] : route.query.tab
  if (currentQueryTab !== nextQueryTab) {
    const nextQuery = { ...route.query }
    if (nextQueryTab === undefined) {
      delete nextQuery.tab
    } else {
      nextQuery.tab = nextQueryTab
    }
    void router.replace({ query: nextQuery })
  }

  if (changed || options.focus) {
    void nextTick(() => {
      const btn = tabBtnRefs[key]
      if (!btn) return
      if (options.focus) {
        btn.focus()
      }
      if (typeof btn.scrollIntoView === 'function') {
        btn.scrollIntoView({ behavior: 'smooth', block: 'nearest', inline: 'nearest' })
      }
    })
  }
}

function onTabKeydown(event: KeyboardEvent, currentIndex: number) {
  const nextKey = getNextTabKeyForKeyboard(currentIndex, event.key)
  if (!nextKey) return
  event.preventDefault()
  selectTab(nextKey, { focus: true })
}

watch(
  () => route.query.tab,
  (nextQueryTab) => {
    const parsed = parseSettingsTab(nextQueryTab)
    if (parsed !== activeTab.value) {
      activeTab.value = parsed
    }
  },
)

const pendingFocusField = ref('')

function focusSettingsField(field?: string) {
  if (!field || typeof document === 'undefined') return
  const normalized = field.replace(/\./g, '-')
  const el = document.getElementById(`setting-field-${normalized}`) as HTMLElement | null
  if (!el) return
  if (typeof el.scrollIntoView === 'function') {
    el.scrollIntoView({ behavior: 'smooth', block: 'center' })
  }
  el.focus({ preventScroll: true })
}

function scheduleFocusSettingsField(field?: string) {
  if (!field) return
  if (isSettingsMutationLocked.value) {
    pendingFocusField.value = field
    return
  }
  void nextTick(() => focusSettingsField(field))
}

const DEFAULT_RULESET_PREFIX = 'https://github.com/Loyalsoldier/clash-rules/releases/latest/download/'
const DEFAULT_CANONICAL_NAMES = new Set(['private', 'direct', 'proxy', 'cncidr', 'lancidr'])

function defaultRulesets(selectGroup: string): ClashRulesetConfig[] {
  return [
    { name: 'private', behavior: 'domain', target: 'DIRECT', upstream_url: `${DEFAULT_RULESET_PREFIX}private.txt`, source: 'url', enabled: true },
    { name: 'direct', behavior: 'domain', target: 'DIRECT', upstream_url: `${DEFAULT_RULESET_PREFIX}direct.txt`, source: 'url', enabled: true },
    { name: 'proxy', behavior: 'domain', target: selectGroup, upstream_url: `${DEFAULT_RULESET_PREFIX}proxy.txt`, source: 'url', enabled: true },
    { name: 'cncidr', behavior: 'ipcidr', target: 'DIRECT', upstream_url: `${DEFAULT_RULESET_PREFIX}cncidr.txt`, source: 'url', enabled: true },
    { name: 'lancidr', behavior: 'ipcidr', target: 'DIRECT', upstream_url: `${DEFAULT_RULESET_PREFIX}lancidr.txt`, source: 'url', enabled: true },
  ]
}

const cachedSettings = peekApiCache<AdminSettingsResponse>('/api/admin/settings')
const cachedRulesets = peekApiCache<AdminRulesetsResponse>('/api/admin/rulesets')

const loading = ref(!cachedSettings)
const saving = ref(false)
const testing = ref(false)
const apiTokenSet = ref(false)
const xuiPasswordSet = ref(false)
const testInbounds = ref<XUIInboundSummary[]>([])

const serverRuleTargets = ref<ClashRuleTargetOption[]>([])
const savedAutoGroupName = ref('auto')
const serverRuleErrors = ref<ClashRuleValidationError[]>([])
const serverFieldErrors = reactive<Record<string, string>>({})

const rulesetsLoading = ref(false)
const rulesetStatuses = ref<ClashRulesetStatus[]>(cachedRulesets?.rulesets || [])
const syncingAll = ref(false)
const syncingName = ref('')
const uploadingName = ref('')
const restoringName = ref('')
const deletingName = ref('')
const pendingUploadTarget = ref('')
const mirrorPrefix = ref('')
const uploadInputRef = ref<HTMLInputElement | null>(null)
const siteLogoUrl = ref(cachedSettings?.settings.site_logo_url || authState.siteLogoUrl || '')
const siteLogoUploading = ref(false)
const siteLogoDeleting = ref(false)
const siteLogoInputRef = ref<HTMLInputElement | null>(null)

let unmounted = false
const cleanSettingsBaseline = ref<SiteSettings | null>(null)
const cleanSnapshot = ref('')
const cleanTabSnapshots = ref<Partial<Record<SettingsTabKey, string>>>({})

const form = reactive<SiteSettings>({
  site_name: '',
  site_logo_url: '',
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
  clash_rulesets: [],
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

function serializeForm(): string {
  return serializeSettingsForm(form)
}

function syncCleanSnapshotsFromBaseline() {
  if (!cleanSettingsBaseline.value) {
    cleanSnapshot.value = ''
    cleanTabSnapshots.value = {}
    return
  }
  cleanSnapshot.value = serializeSettingsForm(cleanSettingsBaseline.value)
  cleanTabSnapshots.value = createSettingsTabSnapshots(cleanSettingsBaseline.value)
}

function setCleanBaseline(settings: SiteSettings) {
  cleanSettingsBaseline.value = cloneSiteSettings(settings)
  syncCleanSnapshotsFromBaseline()
}

function markFormClean() {
  setCleanBaseline(form)
}

const isSettingsMutationLocked = computed(
  () =>
    saving.value ||
    syncingAll.value ||
    Boolean(syncingName.value) ||
    Boolean(uploadingName.value) ||
    Boolean(restoringName.value) ||
    Boolean(deletingName.value),
)

watch(isSettingsMutationLocked, (locked) => {
  if (!locked && pendingFocusField.value) {
    const field = pendingFocusField.value
    pendingFocusField.value = ''
    void nextTick(() => focusSettingsField(field))
  }
})

const isDirty = computed(() => cleanSnapshot.value !== '' && serializeForm() !== cleanSnapshot.value)
const dirtyTabs = computed<SettingsTabKey[]>(() =>
  cleanSnapshot.value ? computeDirtySettingsTabs(form, cleanTabSnapshots.value) : [],
)
const dirtyTabSet = computed(() => new Set<SettingsTabKey>(dirtyTabs.value))
const dirtyTabLabels = computed(() => dirtyTabs.value.map((k) => getSettingsTabLabel(k)).join('、'))

const activeBackgroundTaskText = computed(() => {
  if (saving.value) return '正在保存设置...'
  if (siteLogoUploading.value) return '正在上传图标...'
  if (siteLogoDeleting.value) return '正在恢复默认图标...'
  if (uploadingName.value) return `正在上传规则集 ${uploadingName.value}...`
  if (syncingAll.value) return '正在全量同步规则集...'
  if (syncingName.value) return `正在同步规则集 ${syncingName.value}...`
  if (restoringName.value) return `正在恢复规则集 ${restoringName.value}...`
  if (deletingName.value) return `正在删除规则集 ${deletingName.value}...`
  return ''
})

const effectiveRuleTargets = computed(() =>
  computeEffectiveRuleTargets(serverRuleTargets.value, savedAutoGroupName.value, form.clash_auto_group_name),
)

const proxyGroupTargets = computed(() => effectiveRuleTargets.value.filter((t) => t.kind === 'proxy-group'))
const actionTargets = computed(() => effectiveRuleTargets.value.filter((t) => t.kind === 'action'))
const selectGroupName = computed(() => findSelectGroupName(effectiveRuleTargets.value))
const fallbackGroupName = computed(() => findFallbackGroupName(effectiveRuleTargets.value))
const enabledRulesetOptions = computed(() => form.clash_rulesets.filter((rs) => rs.enabled))

const quickRule = reactive({
  type: 'DOMAIN-SUFFIX' as string,
  value: '',
  target: 'DIRECT',
  noResolve: false,
})

const quickRuleAllowsNoResolve = computed(() => NO_RESOLVE_RULE_TYPES.has(quickRule.type))

watch(
  () => quickRule.type,
  (nextType) => {
    if (!NO_RESOLVE_RULE_TYPES.has(nextType)) {
      quickRule.noResolve = false
    }
  },
)

watch(
  effectiveRuleTargets,
  (targets) => {
    if (targets.length === 0) return
    if (!targets.some((t) => t.value === quickRule.target)) {
      quickRule.target = targets.find((t) => t.value === 'DIRECT')?.value || targets[0].value
    }
  },
  { immediate: true },
)

watch(
  () => form.clash_rules_template,
  () => {
    if (serverRuleErrors.value.length > 0) {
      serverRuleErrors.value = []
    }
  },
)

watch(
  () => form.clash_auto_url,
  () => {
    if (serverFieldErrors.clash_auto_url) {
      delete serverFieldErrors.clash_auto_url
    }
  },
)

const rulesAnalysis = computed(() =>
  analyzeClashRules(
    form.clash_rules_template,
    effectiveRuleTargets.value,
    form.clash_rulesets,
    form.clash_ruleset_mode,
  ),
)

const combinedRuleErrors = computed<ClashRuleValidationError[]>(() => {
  if (rulesAnalysis.value.errors.length > 0) {
    return rulesAnalysis.value.errors
  }
  return serverRuleErrors.value
})

const addRulesetModal = reactive({
  visible: false,
  editingIndex: null as number | null,
  savedMessage: '',
  name: '',
  behavior: 'domain' as ClashRulesetBehavior,
  target: 'DIRECT',
  source: 'url' as ClashRulesetSource,
  upstream_url: '',
  enabled: true,
})
const addRulesetCleanSnapshot = ref('')

function serializeAddRuleset(): string {
  return serializeBaseline({
    name: addRulesetModal.name,
    behavior: addRulesetModal.behavior,
    target: addRulesetModal.target,
    source: addRulesetModal.source,
    upstream_url: addRulesetModal.upstream_url,
    enabled: addRulesetModal.enabled,
  })
}

const currentAddRulesetSnapshot = computed(() => serializeAddRuleset())

const isAddRulesetDirty = computed(
  () =>
    addRulesetModal.visible &&
    addRulesetCleanSnapshot.value !== '' &&
    currentAddRulesetSnapshot.value !== addRulesetCleanSnapshot.value,
)

watch(currentAddRulesetSnapshot, (next, prev) => {
  if (
    addRulesetModal.visible &&
    prev &&
    next !== prev &&
    next !== addRulesetCleanSnapshot.value &&
    addRulesetModal.savedMessage
  ) {
    addRulesetModal.savedMessage = ''
  }
})

function closeAddRulesetModal() {
  addRulesetModal.visible = false
  addRulesetModal.editingIndex = null
  addRulesetModal.savedMessage = ''
  addRulesetCleanSnapshot.value = ''
}

function rulesetStatusOf(name: string): ClashRulesetStatus | undefined {
  return rulesetStatuses.value.find((item) => item.name === name)
}

function normalizeRulesetsFromResponse(res: AdminSettingsResponse): ClashRulesetConfig[] {
  return (res.settings.clash_rulesets || []).map((item) => ({
    ...item,
    enabled: item.enabled !== false,
    target: item.target || (item.name === 'proxy' ? selectGroupName.value : 'DIRECT'),
  }))
}

function applySettingsResponse(res: AdminSettingsResponse) {
  if (res.valid_rule_targets && res.valid_rule_targets.length > 0) {
    serverRuleTargets.value = res.valid_rule_targets.map((t) => ({ ...t }))
  }
  savedAutoGroupName.value = (res.settings.clash_auto_group_name || '').trim() || 'auto'

  Object.assign(form, res.settings)
  Object.assign(form.xui, res.settings.xui)
  form.clash_rulesets = normalizeRulesetsFromResponse(res)
  apiTokenSet.value = res.api_token_set
  xuiPasswordSet.value = res.xui_password_set
  if (!siteLogoUploading.value && !siteLogoDeleting.value) {
    const nextLogoUrl = res.settings.site_logo_url || ''
    siteLogoUrl.value = nextLogoUrl
    authState.siteLogoUrl = nextLogoUrl
    applySiteFavicon(nextLogoUrl)
  } else {
    form.site_logo_url = siteLogoUrl.value
  }
  serverRuleErrors.value = []
  for (const k of Object.keys(serverFieldErrors)) {
    delete serverFieldErrors[k]
  }
  markFormClean()
}

function applySettingsResponseBaselineOnly(res: AdminSettingsResponse) {
  if (res.valid_rule_targets && res.valid_rule_targets.length > 0) {
    serverRuleTargets.value = res.valid_rule_targets.map((t) => ({ ...t }))
  }
  savedAutoGroupName.value = (res.settings.clash_auto_group_name || '').trim() || 'auto'
  apiTokenSet.value = res.api_token_set
  xuiPasswordSet.value = res.xui_password_set
  if (!siteLogoUploading.value && !siteLogoDeleting.value) {
    const nextLogoUrl = res.settings.site_logo_url || ''
    siteLogoUrl.value = nextLogoUrl
    authState.siteLogoUrl = nextLogoUrl
    applySiteFavicon(nextLogoUrl)
  }
  setCleanBaseline({
    ...res.settings,
    xui: { ...res.settings.xui },
    clash_rulesets: normalizeRulesetsFromResponse(res),
  })
}

if (cachedSettings) {
  applySettingsResponse(cachedSettings)
}

function applyRulesetsStatus(res: AdminRulesetsResponse, syncSourceIntoForm: boolean) {
  rulesetStatuses.value = res.rulesets || []
  if (syncSourceIntoForm && !isSettingsMutationLocked.value && cleanSettingsBaseline.value) {
    let baselineChanged = false
    for (const st of rulesetStatuses.value) {
      const baseItem = cleanSettingsBaseline.value.clash_rulesets.find((c) => c.name === st.name)
      const cfgItem = form.clash_rulesets.find((c) => c.name === st.name)
      if (baseItem && cfgItem && cfgItem.source === baseItem.source && baseItem.source !== st.source) {
        cfgItem.source = st.source
        baseItem.source = st.source
        baselineChanged = true
      }
    }
    if (baselineChanged) {
      syncCleanSnapshotsFromBaseline()
    }
  }
}

async function loadRulesets(force = false) {
  rulesetsLoading.value = true
  try {
    const res = await apiGetCached<AdminRulesetsResponse>('/api/admin/rulesets', {
      force,
      onRevalidate: (fresh) => {
        if (unmounted) return
        applyRulesetsStatus(fresh, true)
      },
    })
    if (!unmounted) {
      applyRulesetsStatus(res, true)
    }
  } catch (err: any) {
    showToast(err?.message || '读取规则集状态失败', 'error')
  } finally {
    rulesetsLoading.value = false
  }
}

async function load() {
  if (!cachedSettings) {
    loading.value = true
  }
  try {
    const [settingsRes, rulesetsRes] = await Promise.all([
      apiGetCached<AdminSettingsResponse>('/api/admin/settings', {
        onRevalidate: (fresh) => {
          if (unmounted) return
          if (fresh.valid_rule_targets && fresh.valid_rule_targets.length > 0) {
            serverRuleTargets.value = fresh.valid_rule_targets.map((t) => ({ ...t }))
          }
          // Dirty-state & in-flight mutation protection: never clobber unsaved local edits during background SWR refresh!
          if (!isDirty.value && !isSettingsMutationLocked.value) {
            applySettingsResponse(fresh)
          } else if (!siteLogoUploading.value && !siteLogoDeleting.value) {
            const nextLogoUrl = fresh.settings.site_logo_url || ''
            siteLogoUrl.value = nextLogoUrl
            authState.siteLogoUrl = nextLogoUrl
            applySiteFavicon(nextLogoUrl)
          }
        },
      }),
      apiGetCached<AdminRulesetsResponse>('/api/admin/rulesets', {
        onRevalidate: (fresh) => {
          if (unmounted) return
          applyRulesetsStatus(fresh, true)
        },
      }).catch(() => null),
    ])
    if (unmounted) return
    if ((!isDirty.value && !isSettingsMutationLocked.value) || !cleanSnapshot.value) {
      applySettingsResponse(settingsRes)
    }
    if (rulesetsRes) {
      applyRulesetsStatus(rulesetsRes, true)
    }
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

  for (const [k, msg] of Object.entries(serverFieldErrors)) {
    if (msg && !errs[k]) {
      errs[k] = msg
    }
  }

  return errs
})

const tabErrorCounts = computed(() => computeSettingsTabErrorCounts(fieldErrors.value, combinedRuleErrors.value))
const totalErrorCount = computed(() =>
  Object.values(tabErrorCounts.value).reduce((sum, count) => sum + count, 0),
)

function insertQuickRule() {
  const val = quickRule.value.trim()
  if (!val) {
    showToast('请输入匹配值', 'error')
    return
  }
  if (!quickRule.target) {
    showToast('请选择目标策略组', 'error')
    return
  }
  const line = `${quickRule.type},${val},${quickRule.target}${quickRuleAllowsNoResolve.value && quickRule.noResolve ? ',no-resolve' : ''}`
  const check = analyzeClashRules(line, effectiveRuleTargets.value, form.clash_rulesets, form.clash_ruleset_mode)
  if (check.errors.length > 0) {
    showToast(check.errors[0].message, 'error')
    return
  }
  const cur = form.clash_rules_template.replace(/\s+$/, '')
  form.clash_rules_template = cur ? `${cur}\n${line}` : line
  quickRule.value = ''
  showToast(`已插入规则：${line}`)
}

function onReplaceProxyTypo() {
  form.clash_rules_template = replaceProxyTarget(form.clash_rules_template, selectGroupName.value)
  showToast(`已将 PROXY 替换为 ${selectGroupName.value}`)
}

function moveRuleset(idx: number, delta: number) {
  const nextIdx = idx + delta
  if (nextIdx < 0 || nextIdx >= form.clash_rulesets.length) return
  const list = [...form.clash_rulesets]
  const [moved] = list.splice(idx, 1)
  list.splice(nextIdx, 0, moved)
  form.clash_rulesets = list
}

function openAddRulesetModal() {
  if (isSettingsMutationLocked.value) return
  addRulesetModal.editingIndex = null
  addRulesetModal.savedMessage = ''
  addRulesetModal.name = ''
  addRulesetModal.behavior = 'domain'
  addRulesetModal.target = selectGroupName.value || 'DIRECT'
  addRulesetModal.source = 'url'
  addRulesetModal.upstream_url = ''
  addRulesetModal.enabled = true
  addRulesetCleanSnapshot.value = serializeAddRuleset()
  addRulesetModal.visible = true
}

function confirmAddRuleset() {
  if (isSettingsMutationLocked.value) return
  addRulesetModal.savedMessage = ''
  const name = addRulesetModal.name.trim().toLowerCase()
  if (!RULESET_NAME_RE.test(name)) {
    showToast('规则集标识名仅支持小写字母、数字、-、_，首字符为字母或数字，最长 32 位', 'error')
    return
  }
  const hasConflict = form.clash_rulesets.some(
    (rs, idx) => idx !== addRulesetModal.editingIndex && rs.name.toLowerCase() === name,
  )
  if (hasConflict) {
    showToast(`规则集「${name}」已存在，请更换名称`, 'error')
    return
  }
  if (addRulesetModal.source === 'url' && !addRulesetModal.upstream_url.trim()) {
    showToast('地址同步模式下必须填写上游 URL', 'error')
    return
  }
  const nextEntry: ClashRulesetConfig = {
    name,
    behavior: addRulesetModal.behavior,
    target: addRulesetModal.target,
    source: addRulesetModal.source,
    upstream_url: addRulesetModal.upstream_url.trim(),
    enabled: addRulesetModal.enabled,
  }
  addRulesetModal.name = name
  addRulesetModal.upstream_url = nextEntry.upstream_url

  if (
    addRulesetModal.editingIndex !== null &&
    addRulesetModal.editingIndex >= 0 &&
    addRulesetModal.editingIndex < form.clash_rulesets.length
  ) {
    form.clash_rulesets[addRulesetModal.editingIndex] = nextEntry
    addRulesetCleanSnapshot.value = serializeAddRuleset()
    addRulesetModal.savedMessage = `规则集「${name}」配置已更新，关闭后请点击页面顶部「保存设置」生效`
    showToast(`已更新规则集「${name}」，请点击「保存设置」生效`)
  } else {
    form.clash_rulesets.push(nextEntry)
    addRulesetModal.editingIndex = form.clash_rulesets.length - 1
    addRulesetCleanSnapshot.value = serializeAddRuleset()
    addRulesetModal.savedMessage = `已添加规则集「${name}」，继续修改并保存将更新此项；关闭后请点击「保存设置」`
    showToast(`已添加规则集「${name}」，请点击「保存设置」或「同步 / 上传覆盖」生效`)
  }
}

function restoreDefaultFiveRulesets() {
  if (isSettingsMutationLocked.value) return
  const defaults = defaultRulesets(selectGroupName.value)
  const customOnly = form.clash_rulesets.filter((rs) => !DEFAULT_CANONICAL_NAMES.has(rs.name.toLowerCase()))
  const msg =
    customOnly.length > 0
      ? `将恢复并补齐默认 5 套 Loyalsoldier 规则集（保留您自定义的 ${customOnly.length} 套规则集），确定继续吗？`
      : '确定恢复默认 5 套 Loyalsoldier 规则集配置吗？'
  if (!window.confirm(msg)) return

  form.clash_rulesets = [...defaults, ...customOnly]
  mirrorPrefix.value = ''
  showToast(
    customOnly.length > 0
      ? `已恢复默认 5 套并保留 ${customOnly.length} 套自定义规则集，请点击「保存设置」生效`
      : '已恢复默认 5 套 Loyalsoldier 规则集，请点击「保存设置」生效',
  )
}

async function persistSettingsSilently(): Promise<AdminSettingsResponse | null> {
  const located = locateFirstSettingsValidationError(
    fieldErrors.value,
    rulesAnalysis.value.errors,
    activeTab.value,
  )
  if (located) {
    selectTab(located.tab)
    showToast(`【${getSettingsTabLabel(located.tab)}】${located.message}`, 'error')
    scheduleFocusSettingsField(located.field)
    return null
  }
  const submittedSnapshot = serializeForm()
  try {
    const res = await apiPut<AdminSettingsResponse>('/api/admin/settings', form)
    if (shouldApplyPutResponseToForm(submittedSnapshot, serializeForm())) {
      applySettingsResponse(res)
    } else {
      applySettingsResponseBaselineOnly(res)
    }
    setApiCacheData('/api/admin/settings', res)
    const nextSiteName = (res.settings.site_name || '').trim() || 'Portal'
    authState.siteName = nextSiteName
    document.title = nextSiteName
    return res
  } catch (err: any) {
    const ruleErrs: ClashRuleValidationError[] | null = Array.isArray(err?.data?.rule_errors)
      ? err.data.rule_errors
      : null
    if (ruleErrs) {
      serverRuleErrors.value = ruleErrs
    }
    const loc = inferServerSettingsErrorLocation(err?.message || '', ruleErrs)
    if (loc) {
      if (loc.field === 'clash_auto_url') {
        serverFieldErrors.clash_auto_url = err?.message || 'auto 测速 URL 格式无效，仅支持 http 或 https 协议'
      }
      selectTab(loc.tab)
      scheduleFocusSettingsField(loc.field)
      if (err && typeof err === 'object') {
        err.__settingsErrorTab = loc.tab
      }
    }
    throw err
  }
}

async function onSave() {
  if (isSettingsMutationLocked.value) return
  saving.value = true
  try {
    const res = await persistSettingsSilently()
    if (!res) return
    const dedup = res.rules_dedup_removed || 0
    if (dedup > 0) {
      showToast(`配置已保存（已自动去除 ${dedup} 条重复规则）`)
    } else {
      showToast('配置已保存')
    }
    await loadRulesets(true)
  } catch (err: any) {
    const errTab = err?.__settingsErrorTab as SettingsTabKey | undefined
    const prefix = errTab ? `【${getSettingsTabLabel(errTab)}】` : ''
    showToast(`${prefix}${err?.message || '保存失败'}`, 'error')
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
  let updated = 0
  for (const rs of form.clash_rulesets) {
    if (DEFAULT_CANONICAL_NAMES.has(rs.name)) {
      rs.upstream_url = `${prefix}${DEFAULT_RULESET_PREFIX}${rs.name}.txt`
      updated++
    } else if (rs.upstream_url.startsWith('https://github.com/')) {
      rs.upstream_url = `${prefix}${rs.upstream_url}`
      updated++
    }
  }
  showToast(`已更新 ${updated} 条规则集上游地址，请点击「保存设置」或「立即全量同步」生效`)
}

function resetDefaultRulesetURLs() {
  for (const rs of form.clash_rulesets) {
    if (DEFAULT_CANONICAL_NAMES.has(rs.name)) {
      rs.upstream_url = `${DEFAULT_RULESET_PREFIX}${rs.name}.txt`
    }
  }
  mirrorPrefix.value = ''
  showToast('已恢复默认 Loyalsoldier 上游地址')
}

async function onSyncAllRulesets() {
  if (isSettingsMutationLocked.value) return
  syncingAll.value = true
  let savedSettings = false
  try {
    const saved = await persistSettingsSilently()
    if (!saved) return
    savedSettings = true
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
    const errTab = err?.__settingsErrorTab as SettingsTabKey | undefined
    const prefix = errTab ? `【${getSettingsTabLabel(errTab)}】` : ''
    showToast(`${prefix}${err?.message || '规则集同步失败'}`, 'error')
    if (savedSettings) {
      await loadRulesets(true)
    }
  } finally {
    syncingAll.value = false
  }
}

async function onSyncOneRuleset(name: string) {
  if (isSettingsMutationLocked.value) return
  syncingName.value = name
  try {
    const saved = await persistSettingsSilently()
    if (!saved) return
    const res = await apiPost<{ rulesets?: ClashRulesetStatus[] }>('/api/admin/rulesets/sync', { name })
    if (res.rulesets) {
      rulesetStatuses.value = res.rulesets
    }
    showToast(`规则集 ${name} 同步成功`)
  } catch (err: any) {
    if (err?.data?.rulesets) {
      rulesetStatuses.value = err.data.rulesets
    }
    const errTab = err?.__settingsErrorTab as SettingsTabKey | undefined
    const prefix = errTab ? `【${getSettingsTabLabel(errTab)}】` : ''
    showToast(`${prefix}${err?.message || `规则集 ${name} 同步失败`}`, 'error')
  } finally {
    syncingName.value = ''
  }
}

function triggerUpload(name: string) {
  if (isSettingsMutationLocked.value) return
  pendingUploadTarget.value = name
  if (uploadInputRef.value) {
    uploadInputRef.value.value = ''
    uploadInputRef.value.click()
  }
}

async function onUploadFileSelected(ev: Event) {
  if (isSettingsMutationLocked.value) return
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  const name = pendingUploadTarget.value
  if (!file || !name) return

  uploadingName.value = name
  try {
    // Ensure newly added custom rulesets exist in server settings before uploading
    if (!rulesetStatuses.value.some((s) => s.name === name)) {
      const saved = await persistSettingsSilently()
      if (!saved) return
    }
    const fd = new FormData()
    fd.append('file', file)
    const res = await apiUpload<{ rulesets?: ClashRulesetStatus[] }>(`/api/admin/rulesets/${name}/upload`, fd)
    if (res.rulesets) {
      rulesetStatuses.value = res.rulesets
    }
    const cfgItem = form.clash_rulesets.find((c) => c.name === name)
    if (cfgItem) cfgItem.source = 'uploaded'
    cleanSettingsBaseline.value = patchPersistedRulesetInBaseline(cleanSettingsBaseline.value, {
      type: 'source',
      name,
      source: 'uploaded',
    })
    syncCleanSnapshotsFromBaseline()
    showToast(`规则集 ${name} 已上传覆盖（不再被定时同步覆盖）`)
  } catch (err: any) {
    const errTab = err?.__settingsErrorTab as SettingsTabKey | undefined
    const prefix = errTab ? `【${getSettingsTabLabel(errTab)}】` : ''
    showToast(`${prefix}${err?.message || `上传规则集 ${name} 失败`}`, 'error')
  } finally {
    uploadingName.value = ''
    pendingUploadTarget.value = ''
  }
}

async function onRestoreRuleset(name: string) {
  if (isSettingsMutationLocked.value) return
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
    cleanSettingsBaseline.value = patchPersistedRulesetInBaseline(cleanSettingsBaseline.value, {
      type: 'source',
      name,
      source: 'url',
    })
    syncCleanSnapshotsFromBaseline()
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

async function onDeleteRuleset(rs: ClashRulesetConfig) {
  if (isSettingsMutationLocked.value) return
  const name = rs.name
  if (!window.confirm(`确定删除规则集「${name}」吗？将同时清理该规则集的本地缓存文件。`)) return
  if (isSettingsMutationLocked.value) return

  const existsOnServer = rulesetStatuses.value.some((s) => s.name === name)
  if (!existsOnServer) {
    const localIdx = form.clash_rulesets.findIndex((c) => c.name === name)
    if (localIdx >= 0) {
      form.clash_rulesets.splice(localIdx, 1)
    }
    showToast(`已移除未保存的规则集「${name}」`)
    return
  }

  deletingName.value = name
  try {
    const res = await apiDelete<{ rulesets?: ClashRulesetStatus[] }>(`/api/admin/rulesets/${name}`)
    const currentIdx = form.clash_rulesets.findIndex((c) => c.name === name)
    if (currentIdx >= 0) {
      form.clash_rulesets.splice(currentIdx, 1)
    }
    if (res.rulesets) {
      rulesetStatuses.value = res.rulesets
    } else {
      rulesetStatuses.value = rulesetStatuses.value.filter((s) => s.name !== name)
    }
    cleanSettingsBaseline.value = patchPersistedRulesetInBaseline(cleanSettingsBaseline.value, {
      type: 'delete',
      name,
    })
    syncCleanSnapshotsFromBaseline()
    showToast(`已删除规则集「${name}」并清理缓存`)
  } catch (err: any) {
    showToast(err?.message || `删除规则集 ${name} 失败`, 'error')
  } finally {
    deletingName.value = ''
  }
}

function triggerSiteLogoUpload() {
  if (siteLogoUploading.value || siteLogoDeleting.value || isSettingsMutationLocked.value) return
  if (siteLogoInputRef.value) {
    siteLogoInputRef.value.value = ''
    siteLogoInputRef.value.click()
  }
}

async function onSiteLogoSelected(ev: Event) {
  if (siteLogoUploading.value || siteLogoDeleting.value || isSettingsMutationLocked.value) return
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return

  if (file.size === 0) {
    showToast('上传的图标文件不能为空', 'error')
    return
  }
  if (file.size > 2 * 1024 * 1024) {
    showToast('图标文件大小不能超过 2 MB', 'error')
    return
  }
  if (file.type === 'image/svg+xml' || file.name.toLowerCase().endsWith('.svg')) {
    showToast('不支持 SVG 格式，请上传 PNG / ICO / WebP / JPG 图片', 'error')
    return
  }

  siteLogoUploading.value = true
  try {
    const fd = new FormData()
    fd.append('file', file)
    const res = await apiUpload<{ site_logo_url: string }>('/api/admin/site-logo', fd)
    const nextLogoUrl = res.site_logo_url || ''
    siteLogoUrl.value = nextLogoUrl
    form.site_logo_url = nextLogoUrl
    authState.siteLogoUrl = nextLogoUrl
    applySiteFavicon(nextLogoUrl)
    showToast('浏览器标签页图标已更新')
  } catch (err: any) {
    showToast(err?.message || '上传图标失败', 'error')
  } finally {
    siteLogoUploading.value = false
  }
}

async function onDeleteSiteLogo() {
  if (!siteLogoUrl.value || siteLogoUploading.value || siteLogoDeleting.value || isSettingsMutationLocked.value) return
  siteLogoDeleting.value = true
  try {
    await apiDelete<{ site_logo_url: string }>('/api/admin/site-logo')
    siteLogoUrl.value = ''
    form.site_logo_url = ''
    authState.siteLogoUrl = ''
    applySiteFavicon('')
    showToast('已恢复默认标签页图标')
  } catch (err: any) {
    showToast(err?.message || '恢复默认图标失败', 'error')
  } finally {
    siteLogoDeleting.value = false
  }
}

async function onTest() {
  if (testing.value || isSettingsMutationLocked.value) return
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
onBeforeUnmount(() => {
  unmounted = true
})
</script>
