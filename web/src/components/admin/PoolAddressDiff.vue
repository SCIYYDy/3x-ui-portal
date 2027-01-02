<template>
  <div class="pool-diff">
    <details v-for="group in groups" :key="group.label" :open="group.label === '无效' && group.items.length > 0">
      <summary>{{ group.label }} <strong class="mono">{{ group.items.length }}</strong></summary>
      <ul v-if="group.items.length"><li v-for="(item, i) in group.items" :key="i">{{ item }}</li></ul>
      <small v-else>无</small>
    </details>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import type { PoolDiff } from '../../utils/cfPool'

const props = defineProps<{ diff: PoolDiff }>()
const groups = computed(() => [
  { label: '新增', items: props.diff.added },
  { label: '移除', items: props.diff.removed },
  { label: '重复', items: props.diff.duplicates },
  { label: '无效', items: props.diff.invalid.map(x => `第 ${x.line} 行 · ${x.reason}`) },
])
</script>

<style scoped>
.pool-diff { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 6px; }
details { background: var(--surface-subtle); border-radius: 6px; padding: 7px 10px; overflow-wrap: anywhere; }
summary { cursor: pointer; font-size: 13px; }
ul { padding-left: 16px; margin: 6px 0; font-size: 12px; }
</style>
