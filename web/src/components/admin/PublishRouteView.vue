<template>
  <div class="publish-route">
    <div><span class="route-label">源站监听</span> <span class="mono">{{ endpointText(route.origin, route.network, true) }}</span></div>
    <div><span class="route-label">{{ draft ? '拟发布' : '对外入口' }}</span> <span class="mono">{{ endpointText(route.public, route.network) }}</span></div>
    <div v-if="route.public || route.client_support" class="route-scope">{{ supportText(route.client_support) }}</div>
    <div v-if="route.public" class="route-status"><span v-if="!hints && route.conditions?.length">需核对前置条件 · </span>业务请求：{{ businessLabel(route.protocol_status, route.protocol_evidence) }}</div>
    <div v-for="hint in conditions" :key="hint" class="route-condition">{{ hint }}</div>
  </div>
</template>
<script setup lang="ts">
import { computed } from 'vue'
import type { PublishRoute } from '../../types'
import { businessLabel, endpointText, mappingConditions, supportText } from '../../utils/publishRoute'

const props = defineProps<{ route: PublishRoute; draft?: boolean; hints?: boolean }>()
const conditions = computed(() => props.hints
  ? props.route.conditions ?? mappingConditions(props.route.origin, props.route.public, props.route.network)
  : [])
</script>
<style scoped>
.publish-route { color: var(--text); display: grid; gap: 3px; min-width: 0; margin-block: 4px; font-size: 12px; line-height: 1.5; white-space: normal; overflow-wrap: anywhere; }
.route-label, .route-scope, .route-status { color: var(--text-secondary); }
.route-label { font-weight: 600; }
.route-condition { color: var(--warning); }
</style>
