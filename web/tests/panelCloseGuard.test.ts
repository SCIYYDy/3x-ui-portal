import assert from 'node:assert/strict'
import fs from 'node:fs'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import {
  PanelLayerStack,
  computeFocusTrapTarget,
  isNativePopupControl,
  isReliableEntityId,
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
    'components/admin/InboundFormModal.vue',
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

test('isReliableEntityId only accepts positive safe integers and rejects missing/invalid create IDs', () => {
  assert.equal(isReliableEntityId(1), true)
  assert.equal(isReliableEntityId(42), true)
  assert.equal(isReliableEntityId(0), false)
  assert.equal(isReliableEntityId(-5), false)
  assert.equal(isReliableEntityId(1.5), false)
  assert.equal(isReliableEntityId(NaN), false)
  assert.equal(isReliableEntityId(Infinity), false)
  assert.equal(isReliableEntityId(null), false)
  assert.equal(isReliableEntityId(undefined), false)
  assert.equal(isReliableEntityId('3'), false)
})

test('computeFocusTrapTarget keeps Tab and Shift+Tab strictly inside the active top layer', () => {
  // 3 focusables: [closeX(0), keepEditing(1), confirmDiscard(2)]
  assert.equal(computeFocusTrapTarget(3, 2, false), 0) // Tab at last -> wrap to first
  assert.equal(computeFocusTrapTarget(3, 0, true), 2) // Shift+Tab at first -> wrap to last
  assert.equal(computeFocusTrapTarget(3, 1, false), null) // middle -> native forward
  assert.equal(computeFocusTrapTarget(3, 1, true), null) // middle -> native backward
  assert.equal(computeFocusTrapTarget(3, -1, false), 0) // outside -> pull into first
  assert.equal(computeFocusTrapTarget(3, -1, true), 2) // outside + Shift -> pull into last
  assert.equal(computeFocusTrapTarget(0, -1, false), null) // empty container
})

test('Portal-wide review guard audit: in-flight locks, no port guessing, unapplied batch dirty, stale banner hide, and focus trap', () => {
  const panelModal = fs.readFileSync(path.join(WEB_SRC_DIR, 'components/PanelModal.vue'), 'utf8')
  assert.ok(panelModal.includes('savedMessage && !dirty'), 'PanelModal must hide saved banner when form is dirty')
  assert.ok(panelModal.includes(':inert="confirmOpen || undefined"'), 'PanelModal must mark parent modal inert when confirm layer opens')
  assert.ok(panelModal.includes('computeFocusTrapTarget'), 'PanelModal must trap Tab focus inside active layer')
  assert.ok(panelModal.includes('focusin'), 'PanelModal must contain focusin inside active layer')

  // Inbounds must never guess newly created record by port and must guard node config & pool edits
  const inbounds = fs.readFileSync(path.join(WEB_SRC_DIR, 'components/admin/AdminInboundsTab.vue'), 'utf8')
  assert.equal(inbounds.includes('item.port === payload.port'), false, 'AdminInboundsTab must not guess created inbound by port')
  const inboundForm = fs.readFileSync(path.join(WEB_SRC_DIR, 'components/admin/InboundFormModal.vue'), 'utf8')
  assert.ok(inboundForm.includes('if (saving.value) return'), 'create/edit prevents concurrent submission')
  assert.ok(inbounds.includes('if (nodeConfigModal.saving || !nodeConfigModal.inbound) return'), 'AdminInboundsTab node config must enforce in-flight mutex')
  const pool = fs.readFileSync(path.join(WEB_SRC_DIR, 'components/admin/CFPoolPanel.vue'), 'utf8')
  assert.ok(pool.includes('!!manual.value.trim() || domainDirty.value || sourceDirty.value'), 'Pool tab must track all unapplied input as dirty')
  assert.ok(inbounds.includes('<fieldset :disabled='), 'AdminInboundsTab must lock form controls during submit')

  // Plans must keep unapplied save-as-new input independent of main save clean baseline and guard create/save mutexes
  const plans = fs.readFileSync(path.join(WEB_SRC_DIR, 'components/admin/AdminPlansTab.vue'), 'utf8')
  assert.ok(plans.includes('hasUnappliedSaveAsNewInput'), 'AdminPlansTab must track unapplied save-as-new input separately')
  assert.ok(plans.includes('isReliableEntityId('), 'AdminPlansTab must validate reliable create ID')
  assert.ok(plans.includes('createdWithoutId'), 'AdminPlansTab must guard against create success without ID')
  assert.ok(plans.includes('if (saving.value || saveAsNewBusy.value) return'), 'AdminPlansTab must enforce in-flight submit mutex across Save & Save-As-New')
  assert.ok(plans.includes('<fieldset :disabled='), 'AdminPlansTab must lock form controls during submit')

  // Tutorials, Downloads, Users, Invites all enforce in-flight lock + mutex + no-ID guard where applicable
  for (const rel of [
    'components/admin/AdminTutorialsTab.vue',
    'components/admin/AdminDownloadsTab.vue',
  ]) {
    const content = fs.readFileSync(path.join(WEB_SRC_DIR, rel), 'utf8')
    assert.ok(content.includes('isReliableEntityId('), `${rel} must validate reliable create ID`)
    assert.ok(content.includes('createdWithoutId'), `${rel} must guard against create success without ID`)
    assert.ok(content.includes('<fieldset :disabled='), `${rel} must lock form controls during submit`)
  }

  const users = fs.readFileSync(path.join(WEB_SRC_DIR, 'components/admin/AdminUsersTab.vue'), 'utf8')
  assert.ok(users.includes('if (saving.value) return'), 'AdminUsersTab edit must enforce in-flight mutex')
  assert.ok(users.includes('if (pwModal.saving || !pwModal.password) return'), 'AdminUsersTab pw reset must enforce in-flight mutex')
  assert.ok(users.includes('<fieldset :disabled="saving"'), 'AdminUsersTab edit must lock form during submit')
  assert.ok(users.includes('<fieldset :disabled="pwModal.saving"'), 'AdminUsersTab pw reset must lock form during submit')

  const invites = fs.readFileSync(path.join(WEB_SRC_DIR, 'components/admin/AdminInvitesTab.vue'), 'utf8')
  assert.ok(invites.includes('if (creating.value) return'), 'AdminInvitesTab must enforce in-flight mutex')
  assert.ok(invites.includes('<fieldset :disabled="creating"'), 'AdminInvitesTab must lock form during submit')
})
