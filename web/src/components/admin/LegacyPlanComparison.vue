<template>
  <div class="comparison">
    <section v-for="group in groups" :key="group.label">
      <h4>{{ group.label }} · {{ group.routes.length }} 个节点</h4>
      <div v-for="(route, index) in group.routes" :key="index" class="binding">
        <strong>{{ route.name || catalogById.get(route.inbound_id)?.name || `入站 #${route.inbound_id}` }}</strong>
        <small>#{{ route.inbound_id }} · {{ [route.protocol, route.network].filter(Boolean).join(' / ') }}</small>
        <PublishRouteView :route="route" hints />
        <small v-if="group.bindings[index]?.grpc_user_agent">gRPC UA · {{ group.bindings[index].grpc_user_agent }}</small>
        <strong v-if="group.changed && changes.get(route.inbound_id)" class="change">{{ changes.get(route.inbound_id) }}</strong>
      </div>
    </section>
  </div>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import type { NodeCatalogItem, PlanInboundBinding, PublishRoute } from '../../types'
import { changedRouteFields, legacyRoute } from '../../utils/publishRoute'
import PublishRouteView from './PublishRouteView.vue'

const props = defineProps<{
  before: PlanInboundBinding[]; after: PlanInboundBinding[]; nodes: NodeCatalogItem[]
  beforeRoutes?: PublishRoute[]; afterRoutes?: PublishRoute[]; editing?: boolean
}>()
const catalogById = computed(() => new Map(props.nodes.map(n => [n.inbound_id, n])))
function projected(bindings: PlanInboundBinding[], routes?: PublishRoute[]) {
  if (!bindings.length) return routes || []
  return bindings.map((b, index) => {
    const n = catalogById.value.get(b.inbound_id)
    const r = routes?.[index]
    return r && r.inbound_id === b.inbound_id && (!b.public_host || b.public_host === r.public?.host)
      ? r : {...legacyRoute(n, b), name: b.remark}
  })
}
const groups = computed(() => [
  { label: props.editing ? '当前入口' : '转换前', routes: projected(props.before, props.beforeRoutes), bindings: props.before, changed: false },
  { label: props.editing ? '保存后' : '转换后', routes: projected(props.after, props.afterRoutes), bindings: props.after, changed: true },
])
const changes = computed(() => changedRouteFields(groups.value[0].routes, groups.value[1].routes))
</script>
<style scoped>
.comparison { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 10px; }
.comparison section { min-width: 0; border: 1px solid var(--border); border-radius: 7px; padding: 10px; }
.comparison h4 { margin: 0 0 6px; }
.binding { display: grid; gap: 3px; border-top: 1px solid var(--border-subtle); padding: 7px 0; font-size: 13px; overflow-wrap: anywhere; }
.binding small { color: var(--text-secondary); }
.change { color: var(--warning); }
@media (max-width: 600px) { .comparison { grid-template-columns: 1fr; } }
</style>
