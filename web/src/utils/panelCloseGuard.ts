export type CloseAttemptSource =
  | 'close_button'
  | 'backdrop_click'
  | 'outside_pointer'
  | 'drag_release_outside'
  | 'outside_touch'
  | 'escape_key'
  | 'programmatic'

export type CloseAction = 'ignore' | 'confirm_discard' | 'close'

export interface CloseDecision {
  action: CloseAction
  reason: string
}

export interface CloseEvaluateOptions {
  dirty?: boolean
  busy?: boolean
}

export interface EscapeTargetLike {
  tagName?: string
  type?: string
  getAttribute?: (name: string) => string | null
}

export class PanelLayerStack {
  private layers: string[] = []

  register(id: string): number {
    const existing = this.layers.indexOf(id)
    if (existing !== -1) return existing
    this.layers.push(id)
    return this.layers.length - 1
  }

  unregister(id: string): void {
    const idx = this.layers.indexOf(id)
    if (idx !== -1) {
      this.layers.splice(idx, 1)
    }
  }

  isTopLayer(id: string): boolean {
    return this.layers.length > 0 && this.layers[this.layers.length - 1] === id
  }

  getZIndex(id: string, baseZIndex = 60, step = 10): number {
    const idx = this.layers.indexOf(id)
    return baseZIndex + (idx >= 0 ? idx : 0) * step
  }

  size(): number {
    return this.layers.length
  }

  list(): string[] {
    return [...this.layers]
  }

  clear(): void {
    this.layers = []
  }

  evaluateClose(
    id: string,
    source: CloseAttemptSource,
    options: CloseEvaluateOptions = {},
  ): CloseDecision {
    if (source === 'programmatic') {
      return { action: 'close', reason: 'programmatic_close' }
    }

    if (source !== 'close_button') {
      return { action: 'ignore', reason: `blocked_${source}` }
    }

    if (!this.isTopLayer(id)) {
      return { action: 'ignore', reason: 'not_top_layer' }
    }

    if (options.busy) {
      return { action: 'ignore', reason: 'panel_busy' }
    }

    if (options.dirty) {
      return { action: 'confirm_discard', reason: 'unsaved_changes' }
    }

    return { action: 'close', reason: 'clean_explicit_close' }
  }
}

export const panelLayerStack = new PanelLayerStack()

let panelLayerSeq = 1
export function nextPanelLayerId(prefix = 'panel'): string {
  return `${prefix}-${panelLayerSeq++}`
}

const NATIVE_POPUP_INPUT_TYPES = new Set([
  'date',
  'time',
  'datetime-local',
  'month',
  'week',
  'color',
])

/**
 * Returns true if the focused control uses native browser popup UI (select dropdown,
 * date/time picker, or datalist) where pressing Escape should remain completely unhandled
 * by panel guards so the native control closes cleanly without closing the panel.
 */
export function isNativePopupControl(target: EscapeTargetLike | null | undefined): boolean {
  if (!target || !target.tagName) return false
  const tag = target.tagName.toUpperCase()
  if (tag === 'SELECT') return true
  if (tag === 'INPUT') {
    const type = (target.type || '').toLowerCase()
    if (NATIVE_POPUP_INPUT_TYPES.has(type)) return true
    if (typeof target.getAttribute === 'function' && target.getAttribute('list')) return true
  }
  return false
}

/**
 * In Chromium/WebKit, pressing Escape inside <input type="search"> clears its text value.
 * Preventing default on Escape for search inputs inside panels prevents accidental reset.
 */
export function shouldPreventSearchEscapeClear(target: EscapeTargetLike | null | undefined): boolean {
  if (!target || !target.tagName) return false
  return target.tagName.toUpperCase() === 'INPUT' && (target.type || '').toLowerCase() === 'search'
}

/**
 * Validates whether a backend create response returned a reliable positive integer entity ID.
 * When false, callers must NOT guess an existing record by port/name and must block further POST/PUT.
 */
export function isReliableEntityId(id: unknown): id is number {
  return typeof id === 'number' && Number.isSafeInteger(id) && id > 0
}

/**
 * Computes the wrapped focus index for Tab / Shift+Tab inside an active modal or confirm layer.
 * Returns null when native browser Tab traversal within the container should proceed normally.
 */
export function computeFocusTrapTarget(
  focusableCount: number,
  currentIndex: number,
  shiftKey: boolean,
): number | null {
  if (focusableCount <= 0) return null
  if (currentIndex < 0 || currentIndex >= focusableCount) {
    return shiftKey ? focusableCount - 1 : 0
  }
  if (shiftKey && currentIndex === 0) {
    return focusableCount - 1
  }
  if (!shiftKey && currentIndex === focusableCount - 1) {
    return 0
  }
  return null
}

const FOCUSABLE_SELECTOR = [
  'a[href]',
  'button:not([disabled])',
  'input:not([disabled]):not([type="hidden"])',
  'select:not([disabled])',
  'textarea:not([disabled])',
  'summary',
  '[tabindex]:not([tabindex="-1"])',
].join(', ')

export function getFocusableElements(container: HTMLElement | null): HTMLElement[] {
  if (!container) return []
  return Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter((el) => {
    if (el.hasAttribute('disabled') || el.getAttribute('aria-disabled') === 'true') return false
    if (el.closest('fieldset:disabled')) return false
    if (el.closest('[inert]')) return false
    if (el.getClientRects().length === 0) return false
    return true
  })
}

function canonicalize(value: unknown): unknown {
  if (value === null || value === undefined) return value
  if (Array.isArray(value)) {
    return value.map((item) => canonicalize(item))
  }
  if (typeof value === 'object') {
    const src = value as Record<string, unknown>
    const out: Record<string, unknown> = {}
    for (const key of Object.keys(src).sort()) {
      const v = src[key]
      if (v !== undefined) {
        out[key] = canonicalize(v)
      }
    }
    return out
  }
  if (typeof value === 'number' && Number.isNaN(value)) {
    return '__NaN__'
  }
  return value
}

export function serializeBaseline(value: unknown): string {
  return JSON.stringify(canonicalize(value))
}

export interface DuplicateCreateCheck {
  editingId: number | null
  lastCreatedSignature: string | null
  currentSignature: string
}

/**
 * For create-only panels (without an update endpoint), blocks repeated submission of
 * the exact same form payload after creation has already succeeded.
 */
export function shouldBlockDuplicateCreate(check: DuplicateCreateCheck): boolean {
  if (check.editingId !== null) return false
  if (check.lastCreatedSignature === null) return false
  return check.lastCreatedSignature === check.currentSignature
}
