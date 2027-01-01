<template>
  <div class="comparison">
    <section v-for="group in groups" :key="group.label">
      <h4>{{ group.label }} · {{ group.bindings.length }} 个节点</h4>
      <div v-for="(binding, index) in group.bindings" :key="index" class="binding">
        <strong>{{ binding.remark || catalogById.get(binding.inbound_id)?.name || `入站 #${binding.inbound_id}` }}</strong>
        <small>{{ protocol(binding.inbound_id) }} · 入站 #{{ binding.inbound_id }}</small>
        <span class="mono">{{ endpoint(binding) }}</span>
        <details v-if="parameters(binding).length">
          <summary>订阅参数</summary>
          <div v-for="line in parameters(binding)" :key="line">{{ line }}</div>
        </details>
      </div>
    </section>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { NodeCatalogItem, PlanInboundBinding } from '../../types'

const props = defineProps<{ before: PlanInboundBinding[]; after: PlanInboundBinding[]; nodes: NodeCatalogItem[] }>()
const groups = computed(() => [{ label: '转换前', bindings: props.before }, { label: '转换后', bindings: props.after }])
const catalogById = computed(() => new Map(props.nodes.map(n => [n.inbound_id, n])))
function protocol(id: number) {
  const n = catalogById.value.get(id)
  return n?.protocol ? [n.protocol, n.network, n.security].filter(Boolean).join(' / ') : '协议未知'
}
function endpoint(b: PlanInboundBinding) {
  const host = b.public_host || '跟随默认主机'
  return (host.includes(':') ? '[' + host + ']' : host) + (b.public_port ? ':' + b.public_port : ' · 跟随入站端口')
}
const labels = { sni: 'SNI', ws_host: 'Host', ws_path: 'Path', tls_override: 'TLS', flow: 'Flow', grpc_authority: 'gRPC Authority', grpc_service_name: 'gRPC 服务', grpc_user_agent: 'gRPC UA' } as const
function parameters(b: PlanInboundBinding) {
  return (Object.keys(labels) as (keyof typeof labels)[]).filter(k => b[k]).map(k => labels[k] + ' · ' + b[k])
}
</script>

<style scoped>
.comparison { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 10px; }
.comparison section { border: 1px solid var(--border); border-radius: 7px; padding: 10px; }
.comparison h4 { margin: 0 0 6px; }
.binding { display: grid; gap: 3px; border-top: 1px solid var(--border-subtle); padding: 7px 0; font-size: 13px; overflow-wrap: anywhere; }
.binding small, .binding details { color: var(--text-secondary); }
.binding summary { cursor: pointer; }
@media (max-width: 600px) { .comparison { grid-template-columns: 1fr; } }
</style>
