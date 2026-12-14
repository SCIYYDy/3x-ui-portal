<template>
  <div class="toast-stack">
    <div v-for="t in authState.toasts" :key="t.id" class="toast" :class="`toast-${t.type}`">
      {{ t.message }}
    </div>
  </div>
  <router-view />
</template>

<script setup lang="ts">
import { authState } from './stores/auth'
</script>
