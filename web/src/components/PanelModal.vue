<template>
  <Teleport to="body">
    <div
      v-if="visible"
      class="modal-backdrop"
      :data-panel-id="testId || undefined"
      :style="{ zIndex: panelZIndex }"
      @click.self.stop
      @mousedown.self.stop
      @mouseup.self.stop
      @pointerdown.self.stop
      @pointerup.self.stop
      @touchstart.self.stop
      @touchend.self.stop
    >
      <div
        ref="dialogRef"
        class="modal-box"
        :class="boxClass"
        :style="boxStyle"
        role="dialog"
        aria-modal="true"
        :aria-labelledby="titleId"
        :aria-hidden="confirmOpen ? 'true' : undefined"
        :inert="confirmOpen || undefined"
        tabindex="-1"
      >
        <div class="modal-header">
          <div class="modal-header-main">
            <div class="modal-title-row">
              <h3 :id="titleId" class="modal-title">{{ title }}</h3>
              <span v-if="dirty" class="badge badge-warning modal-dirty-badge">未保存</span>
              <slot name="header-meta" />
            </div>
            <slot name="header-subtitle" />
          </div>

          <div class="modal-header-right">
            <slot name="header-actions" />
            <button
              ref="closeBtnRef"
              type="button"
              class="modal-close-btn"
              :aria-label="closeLabel"
              :title="closeLabel"
              :disabled="busy"
              data-panel-close-btn
              @click="onCloseButtonClick"
            >
              <svg
                viewBox="0 0 24 24"
                width="16"
                height="16"
                fill="none"
                stroke="currentColor"
                stroke-width="2.1"
                stroke-linecap="round"
                stroke-linejoin="round"
                aria-hidden="true"
              >
                <line x1="18" y1="6" x2="6" y2="18" />
                <line x1="6" y1="6" x2="18" y2="18" />
              </svg>
            </button>
          </div>
        </div>

        <div v-if="savedMessage && !dirty" class="modal-saved-banner" role="status" aria-live="polite">
          <svg
            viewBox="0 0 24 24"
            width="14"
            height="14"
            fill="none"
            stroke="currentColor"
            stroke-width="2.2"
            stroke-linecap="round"
            stroke-linejoin="round"
            aria-hidden="true"
            style="flex-shrink: 0;"
          >
            <polyline points="20 6 9 17 4 12" />
          </svg>
          <span>{{ savedMessage }}</span>
        </div>

        <slot />
      </div>
    </div>

    <!-- 嵌套确认层：未保存修改点右上角 × 时的二次确认（独立于父层，焦点严格锁定在确认层内，绝不误关父层） -->
    <div
      v-if="visible && confirmOpen"
      class="modal-backdrop modal-backdrop-nested"
      data-panel-discard-confirm
      :style="{ zIndex: confirmZIndex }"
      @click.self.stop
      @mousedown.self.stop
      @mouseup.self.stop
      @pointerdown.self.stop
      @pointerup.self.stop
      @touchstart.self.stop
      @touchend.self.stop
    >
      <div
        ref="confirmDialogRef"
        class="modal-box modal-confirm-box"
        role="alertdialog"
        aria-modal="true"
        :aria-labelledby="confirmTitleId"
        tabindex="-1"
      >
        <div class="modal-header">
          <h3 :id="confirmTitleId" class="modal-title">{{ confirmTitle }}</h3>
          <button
            type="button"
            class="modal-close-btn"
            aria-label="取消放弃并返回编辑"
            title="取消放弃并返回编辑"
            data-discard-close-btn
            @click="onCancelDiscard"
          >
            <svg
              viewBox="0 0 24 24"
              width="16"
              height="16"
              fill="none"
              stroke="currentColor"
              stroke-width="2.1"
              stroke-linecap="round"
              stroke-linejoin="round"
              aria-hidden="true"
            >
              <line x1="18" y1="6" x2="6" y2="18" />
              <line x1="6" y1="6" x2="18" y2="18" />
            </svg>
          </button>
        </div>

        <p class="modal-confirm-desc">{{ confirmMessage }}</p>

        <div class="btn-group" style="justify-content: flex-end; margin-top: 16px;">
          <button
            ref="keepEditingBtnRef"
            type="button"
            class="btn"
            data-discard-cancel-btn
            @click="onCancelDiscard"
          >
            继续编辑
          </button>
          <button
            type="button"
            class="btn btn-danger"
            data-discard-confirm-btn
            @click="onConfirmDiscard"
          >
            放弃并关闭
          </button>
        </div>
      </div>
    </div>
  </Teleport>
</template>

<script setup lang="ts">
import { nextTick, onBeforeUnmount, ref, watch } from 'vue'
import {
  computeFocusTrapTarget,
  getFocusableElements,
  isNativePopupControl,
  nextPanelLayerId,
  panelLayerStack,
  shouldPreventSearchEscapeClear,
} from '../utils/panelCloseGuard'

const props = withDefaults(
  defineProps<{
    visible: boolean
    title: string
    dirty?: boolean
    busy?: boolean
    boxClass?: string
    boxStyle?: string | Record<string, string>
    closeLabel?: string
    confirmTitle?: string
    confirmMessage?: string
    savedMessage?: string
    testId?: string
  }>(),
  {
    dirty: false,
    busy: false,
    boxClass: '',
    boxStyle: undefined,
    closeLabel: '关闭',
    confirmTitle: '放弃未保存的修改？',
    confirmMessage: '当前面板存在尚未保存的修改，关闭后这些内容将会丢失。确定要放弃修改并关闭吗？',
    savedMessage: '',
    testId: '',
  },
)

const emit = defineEmits<{
  (e: 'close'): void
}>()

const layerId = nextPanelLayerId('modal')
const confirmLayerId = `${layerId}-discard-confirm`
const titleId = `${layerId}-title`
const confirmTitleId = `${confirmLayerId}-title`

const panelZIndex = ref(60)
const confirmZIndex = ref(70)
const confirmOpen = ref(false)

const dialogRef = ref<HTMLElement | null>(null)
const confirmDialogRef = ref<HTMLElement | null>(null)
const closeBtnRef = ref<HTMLButtonElement | null>(null)
const keepEditingBtnRef = ref<HTMLButtonElement | null>(null)

let openerEl: HTMLElement | null = null
let listenersBound = false

function getActiveLayerAndContainer(): { activeLayer: string; container: HTMLElement | null } {
  if (confirmOpen.value) {
    return { activeLayer: confirmLayerId, container: confirmDialogRef.value }
  }
  return { activeLayer: layerId, container: dialogRef.value }
}

function onWindowKeydown(e: KeyboardEvent) {
  if (!props.visible) return

  const { activeLayer, container } = getActiveLayerAndContainer()
  if (!panelLayerStack.isTopLayer(activeLayer)) return

  if (e.key === 'Tab') {
    if (!container) return
    const focusables = getFocusableElements(container)
    if (focusables.length === 0) {
      e.preventDefault()
      container.focus()
      return
    }
    const activeEl = document.activeElement as HTMLElement | null
    const currentIdx = activeEl ? focusables.indexOf(activeEl) : -1
    const targetIdx = computeFocusTrapTarget(focusables.length, currentIdx, e.shiftKey)
    if (targetIdx !== null) {
      e.preventDefault()
      focusables[targetIdx].focus()
    }
    return
  }

  if (e.key !== 'Escape') return

  const target = e.target as HTMLElement | null
  // Keep native <select>, date/time pickers, and datalist popups working normally on Escape.
  if (isNativePopupControl(target)) {
    return
  }

  // Prevent <input type="search"> from clearing user text on Escape inside a panel.
  if (shouldPreventSearchEscapeClear(target)) {
    e.preventDefault()
  }

  // Block any outer Escape handler while never closing the modal or nested confirm dialog.
  e.stopPropagation()
}

function onDocumentFocusIn(e: FocusEvent) {
  if (!props.visible) return
  const { activeLayer, container } = getActiveLayerAndContainer()
  if (!container || !panelLayerStack.isTopLayer(activeLayer)) return

  const target = e.target
  if (target instanceof Node && container.contains(target)) {
    return
  }

  // Prevent focus from penetrating to parent modal or background page.
  if (confirmOpen.value && keepEditingBtnRef.value) {
    keepEditingBtnRef.value.focus()
    return
  }
  const focusables = getFocusableElements(container)
  if (focusables.length > 0) {
    focusables[0].focus()
  } else {
    container.focus()
  }
}

function bindListeners() {
  if (listenersBound || typeof window === 'undefined') return
  window.addEventListener('keydown', onWindowKeydown)
  document.addEventListener('focusin', onDocumentFocusIn, true)
  listenersBound = true
}

function unbindListeners() {
  if (!listenersBound || typeof window === 'undefined') return
  window.removeEventListener('keydown', onWindowKeydown)
  document.removeEventListener('focusin', onDocumentFocusIn, true)
  listenersBound = false
}

function openConfirmLayer() {
  confirmOpen.value = true
  panelLayerStack.register(confirmLayerId)
  confirmZIndex.value = panelLayerStack.getZIndex(confirmLayerId)
  void nextTick(() => {
    keepEditingBtnRef.value?.focus()
  })
}

function closeConfirmLayer(restoreFocusToCloseBtn: boolean) {
  if (!confirmOpen.value) return
  confirmOpen.value = false
  panelLayerStack.unregister(confirmLayerId)
  if (restoreFocusToCloseBtn) {
    void nextTick(() => {
      closeBtnRef.value?.focus()
    })
  }
}

function onCloseButtonClick() {
  const decision = panelLayerStack.evaluateClose(layerId, 'close_button', {
    dirty: props.dirty,
    busy: props.busy,
  })
  if (decision.action === 'ignore') return
  if (decision.action === 'confirm_discard') {
    openConfirmLayer()
    return
  }
  emit('close')
}

function onCancelDiscard() {
  const decision = panelLayerStack.evaluateClose(confirmLayerId, 'close_button', {
    dirty: false,
    busy: false,
  })
  if (decision.action !== 'close') return
  closeConfirmLayer(true)
}

function onConfirmDiscard() {
  closeConfirmLayer(false)
  emit('close')
}

watch(
  () => props.visible,
  (isOpen, wasOpen) => {
    if (isOpen && !wasOpen) {
      if (typeof document !== 'undefined' && document.activeElement instanceof HTMLElement) {
        openerEl = document.activeElement
      } else {
        openerEl = null
      }
      panelLayerStack.register(layerId)
      panelZIndex.value = panelLayerStack.getZIndex(layerId)
      bindListeners()
      void nextTick(() => {
        if (dialogRef.value && !dialogRef.value.contains(document.activeElement)) {
          dialogRef.value.focus()
        }
      })
    } else if (!isOpen && wasOpen) {
      closeConfirmLayer(false)
      panelLayerStack.unregister(layerId)
      unbindListeners()
      if (openerEl && openerEl.isConnected) {
        const toRestore = openerEl
        openerEl = null
        void nextTick(() => {
          toRestore.focus()
        })
      } else {
        openerEl = null
      }
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  closeConfirmLayer(false)
  panelLayerStack.unregister(layerId)
  unbindListeners()
})
</script>
