<template>
  <div v-if="visible" class="modal-backdrop" @click.self="$emit('close')">
    <div class="modal-box" style="max-width: 380px; text-align: center;">
      <div class="modal-header">
        <h3 class="modal-title">{{ title }}</h3>
        <button class="btn btn-sm" @click="$emit('close')">关闭</button>
      </div>
      <div v-if="dataUrl" style="padding: 12px 0;">
        <img :src="dataUrl" alt="订阅二维码" style="width: 240px; height: 240px; border-radius: 10px; border: 1px solid var(--border);" />
      </div>
      <div class="form-hint" style="margin-bottom: 12px;">
        二维码由浏览器本地生成，不会上传至任何第三方服务。
      </div>
      <div class="mono" style="font-size: 11px; color: var(--text-muted); word-break: break-all; margin-bottom: 14px;">
        {{ text }}
      </div>
      <button class="btn btn-primary" style="width: 100%;" @click="onCopy">复制链接</button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, watch } from 'vue'
import QRCode from 'qrcode'
import { copyText } from '../utils/format'
import { showToast } from '../stores/auth'

const props = defineProps<{
  visible: boolean
  title: string
  text: string
}>()

defineEmits<{ (e: 'close'): void }>()

const dataUrl = ref('')

watch(
  () => [props.visible, props.text] as const,
  async ([vis, txt]) => {
    if (vis && txt) {
      dataUrl.value = await QRCode.toDataURL(txt, {
        width: 280,
        margin: 2,
        color: { dark: '#0f172a', light: '#ffffff' },
      })
    }
  },
  { immediate: true },
)

async function onCopy() {
  if (await copyText(props.text)) {
    showToast('已复制订阅链接')
  }
}
</script>
