import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import {
  PanelLayerStack,
  isNativePopupControl,
  serializeBaseline,
  shouldBlockDuplicateCreate,
  shouldPreventSearchEscapeClear,
  type CloseAttemptSource,
} from '../src/utils/panelCloseGuard.ts'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const WEB_SRC_DIR = path.resolve(__dirname, '../src')

function collectFiles(dir: string, ext: string): string[] {
  const results: string[] = []
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name)
    if (entry.isDirectory()) {
      results.push(...collectFiles(full, ext))
    } else if (entry.name.endsWith(ext)) {
      results.push(full)
    }
  }
  return results.sort()
}

test('PanelLayerStack blocks all accidental close sources (backdrop, outside pointer, drag-out, touch, Escape)', () => {
  const stack = new PanelLayerStack()
  stack.register('modal-1')

  const blockedSources: CloseAttemptSource[] = [
    'backdrop_click',
    'outside_pointer',
    'drag_release_outside',
    'outside_touch',
    'escape_key',
  ]

  for (const dirty of [false, true]) {
    for (const src of blockedSources) {
      const decision = stack.evaluateClose('modal-1', src, { dirty, busy: false })
      assert.equal(decision.action, 'ignore', `expected ${src} (dirty=${dirty}) to be ignored`)
    }
  }
})

test('PanelLayerStack allows top-right close button: clean closes directly, dirty requires discard confirmation, busy ignores', () => {
  const stack = new PanelLayerStack()
  stack.register('modal-form')

  assert.deepEqual(stack.evaluateClose('modal-form', 'close_button', { dirty: false, busy: false }), {
    action: 'close',
    reason: 'clean_explicit_close',
  })

  assert.deepEqual(stack.evaluateClose('modal-form', 'close_button', { dirty: true, busy: false }), {
    action: 'confirm_discard',
    reason: 'unsaved_changes',
  })

  assert.deepEqual(stack.evaluateClose('modal-form', 'close_button', { dirty: false, busy: true }), {
    action: 'ignore',
    reason: 'panel_busy',
  })
})

test('Nested panel layers isolate top layer and prevent closing parent layer while child layer is open', () => {
  const stack = new PanelLayerStack()
  stack.register('parent-panel')
  stack.register('child-confirm')

  assert.equal(stack.isTopLayer('parent-panel'), false)
  assert.equal(stack.isTopLayer('child-confirm'), true)
  assert.ok(stack.getZIndex('child-confirm') > stack.getZIndex('parent-panel'))

  // Attempting to close parent while child confirm is open must be ignored
  assert.equal(stack.evaluateClose('parent-panel', 'close_button', { dirty: false }).action, 'ignore')
  assert.equal(stack.evaluateClose('parent-panel', 'backdrop_click', { dirty: false }).action, 'ignore')

  // Accidental close on child must not close child or parent
  assert.equal(stack.evaluateClose('child-confirm', 'backdrop_click').action, 'ignore')
  assert.equal(stack.evaluateClose('child-confirm', 'escape_key').action, 'ignore')

  // Explicit close on child closes only child and restores parent as top layer
  assert.equal(stack.evaluateClose('child-confirm', 'close_button').action, 'close')
  stack.unregister('child-confirm')

  assert.equal(stack.isTopLayer('parent-panel'), true)
  assert.equal(stack.size(), 1)
  assert.equal(stack.evaluateClose('parent-panel', 'close_button', { dirty: true }).action, 'confirm_discard')
})

test('Escape helpers leave native dropdowns and date pickers untouched while preventing search-input clear', () => {
  assert.equal(isNativePopupControl({ tagName: 'SELECT' }), true)
  assert.equal(isNativePopupControl({ tagName: 'INPUT', type: 'date' }), true)
  assert.equal(isNativePopupControl({ tagName: 'INPUT', type: 'datetime-local' }), true)
  assert.equal(isNativePopupControl({ tagName: 'INPUT', type: 'time' }), true)
  assert.equal(
    isNativePopupControl({
      tagName: 'INPUT',
      type: 'text',
      getAttribute: (name) => (name === 'list' ? 'rulesets-list' : null),
    }),
    true,
  )

  assert.equal(isNativePopupControl({ tagName: 'INPUT', type: 'text' }), false)
  assert.equal(isNativePopupControl({ tagName: 'TEXTAREA' }), false)
  assert.equal(isNativePopupControl({ tagName: 'BUTTON' }), false)

  assert.equal(shouldPreventSearchEscapeClear({ tagName: 'INPUT', type: 'search' }), true)
  assert.equal(shouldPreventSearchEscapeClear({ tagName: 'INPUT', type: 'text' }), false)
})

test('Baseline serialization and duplicate-create guard prevent duplicate POSTs after creation', () => {
  const baseA = serializeBaseline({ b: 2, a: 'hello', nested: [{ y: 1, x: 2 }] })
  const baseB = serializeBaseline({ a: 'hello', nested: [{ x: 2, y: 1 }], b: 2 })
  assert.equal(baseA, baseB)

  const edited = serializeBaseline({ a: 'hello-edited', nested: [{ x: 2, y: 1 }], b: 2 })
  assert.notEqual(baseA, edited)

  // Before first create -> allowed
  assert.equal(
    shouldBlockDuplicateCreate({ editingId: null, lastCreatedSignature: null, currentSignature: baseA }),
    false,
  )
  // Immediately after create-only submit with unchanged payload -> blocked
  assert.equal(
    shouldBlockDuplicateCreate({ editingId: null, lastCreatedSignature: baseA, currentSignature: baseB }),
    true,
  )
  // After editing payload -> allowed
  assert.equal(
    shouldBlockDuplicateCreate({ editingId: null, lastCreatedSignature: baseA, currentSignature: edited }),
    false,
  )
  // When transitioned into edit mode (editingId set) -> PUT updates allowed
  assert.equal(
    shouldBlockDuplicateCreate({ editingId: 42, lastCreatedSignature: baseA, currentSignature: baseB }),
    false,
  )
})

test('Portal-wide static audit: all modals use PanelModal and no backdrop or bottom cancel bypasses close guard', () => {
  const vueFiles = collectFiles(WEB_SRC_DIR, '.vue')
  assert.ok(vueFiles.length >= 15, 'expected all Portal Vue SFCs to be scanned')

  for (const filePath of vueFiles) {
    const rel = path.relative(WEB_SRC_DIR, filePath)
    const content = fs.readFileSync(filePath, 'utf8')

    // 1. No component outside PanelModal.vue may declare a raw .modal-backdrop
    if (rel !== 'components/PanelModal.vue') {
      assert.equal(
        content.includes('class="modal-backdrop"'),
        false,
        `${rel} must use PanelModal instead of raw .modal-backdrop`,
      )
    }

    // 2. No @click.self close handlers anywhere in Vue templates
    assert.equal(
      /@click\.self\s*=\s*"[^"]*(?:false|null|close|emit)/i.test(content),
      false,
      `${rel} must not close a panel on @click.self`,
    )
  }

  // 3. AppShell mobile drawer backdrop must not close drawer on click
  const appShell = fs.readFileSync(path.join(WEB_SRC_DIR, 'components/AppShell.vue'), 'utf8')
  const siderBackdropTag = appShell.match(/<div[\s\S]*?class="sider-backdrop"[\s\S]*?\/>/)?.[0] || ''
  assert.ok(siderBackdropTag.length > 0, 'AppShell.vue should render .sider-backdrop')
  assert.equal(
    siderBackdropTag.includes('mobileDrawerOpen = false'),
    false,
    'AppShell.vue .sider-backdrop must not close mobileDrawerOpen on click',
  )

  // 4. Every form modal file must bind :dirty on PanelModal and omit footer close/cancel buttons
  const formModalFiles = [
    'components/admin/AdminInboundsTab.vue',
    'components/admin/AdminPlansTab.vue',
    'components/admin/AdminUsersTab.vue',
    'components/admin/AdminInvitesTab.vue',
    'components/admin/AdminTutorialsTab.vue',
    'components/admin/AdminDownloadsTab.vue',
    'components/admin/AdminSettingsTab.vue',
  ]
  for (const rel of formModalFiles) {
    const content = fs.readFileSync(path.join(WEB_SRC_DIR, rel), 'utf8')
    assert.ok(content.includes('<PanelModal'), `${rel} must use PanelModal`)
    assert.ok(content.includes(':dirty='), `${rel} must pass :dirty to PanelModal`)
    assert.equal(
      /<button[^>]*>\s*(?:取消|关闭)\s*<\/button>/.test(content),
      false,
      `${rel} must not keep bottom/header text Cancel/Close buttons bypassing top-right X`,
    )
  }

  // 5. Confirmation & read-only modals must also use PanelModal with no bottom Cancel/Close buttons
  for (const rel of ['components/QrModal.vue', 'views/DashboardView.vue', 'components/admin/TrafficMonitorCard.vue']) {
    const content = fs.readFileSync(path.join(WEB_SRC_DIR, rel), 'utf8')
    assert.ok(content.includes('<PanelModal'), `${rel} must use PanelModal`)
    assert.equal(
      /<button[^>]*>\s*(?:取消|关闭)\s*<\/button>/.test(content),
      false,
      `${rel} must not keep bottom/header text Cancel/Close buttons`,
    )
  }

  // 6. Toast stack z-index must stay above modal and nested confirm layers
  const css = fs.readFileSync(path.join(WEB_SRC_DIR, 'styles/main.css'), 'utf8')
  const toastZ = Number(css.match(/\.toast-stack\s*\{[\s\S]*?z-index:\s*(\d+)/)?.[1] || 0)
  assert.ok(toastZ >= 200, `expected .toast-stack z-index >= 200, got ${toastZ}`)
})
