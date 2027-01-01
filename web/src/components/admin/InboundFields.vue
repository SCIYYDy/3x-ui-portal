<template>
  <div v-if="fields.length" class="inbound-fields">
    <label v-for="field in fields" :key="field.path" class="form-group">
      <span class="form-label">{{ field.label }}</span>
      <select
        v-if="field.kind === 'select'"
        class="select"
        v-field-error="errors?.[field.path]"
        :class="{ 'is-invalid': errors?.[field.path] }"
        :aria-invalid="errors?.[field.path] ? true : undefined"
        :value="get(field)"
        @change="onInput(field, $event)"
      >
        <option v-if="get(field) && !field.options?.includes(get(field))" :value="get(field)">
          {{ get(field) }}
        </option>
        <option v-for="option in field.options" :key="option">{{ option }}</option>
      </select>
      <input
        v-else-if="field.kind === 'checkbox'"
        type="checkbox"
        :checked="Boolean(get(field))"
        @change="onInput(field, $event)"
      />
      <textarea
        v-else-if="field.kind === 'json'"
        class="input mono"
        rows="2"
        spellcheck="false"
        :value="jsonText(get(field))"
        @input="onInput(field, $event)"
      />
      <input
        v-else-if="field.kind === 'list'"
        class="input mono"
        :value="(get(field) || []).join(', ')"
        placeholder="多个值用逗号分隔"
        @input="emit('pending', field.path, true)"
        @change="onInput(field, $event)"
      />
      <input
        v-else
        :type="field.kind"
        class="input mono"
        :value="get(field) ?? ''"
        autocomplete="off"
        :placeholder="field.hint"
        @input="onInput(field, $event)"
      />
      <span v-if="errors?.[field.path]" class="form-error" role="alert">{{ errors[field.path] }}</span>
    </label>
  </div>
</template>

<script setup lang="ts">
import type { FunctionDirective } from 'vue'
import { fieldValue, type InboundField } from '../../utils/inboundFields'
import type { JsonObject } from '../../utils/inboundForm'
const props = defineProps<{ fields: InboundField[]; object: JsonObject; errors?: Record<string, string> }>()
const vFieldError: FunctionDirective<HTMLSelectElement, string | undefined> = (element, binding) => {
  element.setCustomValidity(binding.value || '')
}
const emit = defineEmits<{ change: [path: string, value: any]; pending: [path: string, dirty: boolean] }>()
const get = (field: InboundField) => fieldValue(props.object, field.path)
const jsonText = (v: unknown) => (v == null ? '' : JSON.stringify(v, null, 2))
function onInput(field: InboundField, event: Event) {
  const input = event.target as HTMLInputElement
  let value: any = input.value
  if (field.kind === 'checkbox') value = input.checked
  if (field.kind === 'number') value = input.value === '' ? undefined : input.valueAsNumber
  if (field.kind === 'list')
    value = input.value
      .split(',')
      .map((s) => s.trim())
      .filter(Boolean)
  if (field.kind === 'json') {
    try {
      value = input.value.trim() ? JSON.parse(input.value) : undefined
      input.setCustomValidity('')
    } catch {
      input.setCustomValidity('请输入有效的 JSON')
      emit('pending', field.path, true)
      return
    }
  }
  emit('pending', field.path, false)
  emit('change', field.path, value)
}
</script>

<style scoped>
.inbound-fields {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 0 16px;
}
.form-group {
  min-width: 0;
}
.form-label {
  display: block;
}
@media (max-width: 600px) {
  .inbound-fields {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
