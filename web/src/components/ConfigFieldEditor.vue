<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { NButton, NInput, NInputNumber, NSelect, NSwitch } from 'naive-ui'
import type { SchemaField } from '@/lib/api'

defineOptions({ name: 'ConfigFieldEditor' })

const props = defineProps<{ field: SchemaField; modelValue: unknown }>()
const emit = defineEmits<{ (event: 'update:modelValue', value: unknown): void }>()

const jsonText = ref('')
const jsonError = ref('')

const objectFields = computed<SchemaField[]>(() => props.field.fields ?? [])
const arrayValue = computed<unknown[]>(() => (Array.isArray(props.modelValue) ? props.modelValue : []))
const enumOptions = computed(() => (props.field.enum ?? []).map((value) => ({ label: value, value })))

watch(
  () => props.modelValue,
  (value) => {
    if (props.field.type === 'any' || props.field.kind === 'any') jsonText.value = value === undefined ? '' : safeStringify(value)
  },
  { immediate: true },
)

function safeStringify(value: unknown): string {
  try {
    return JSON.stringify(value, null, 2)
  } catch {
    return ''
  }
}

function setValue(value: unknown) { emit('update:modelValue', value) }

function defaultValue(field: SchemaField | undefined): unknown {
  if (!field) return undefined
  switch (field.type) {
    case 'boolean':
      return false
    case 'integer':
    case 'number':
      return 0
    case 'array':
      return []
    case 'object':
      return {}
    default:
      return ''
  }
}

function setChild(name: string, value: unknown) {
  const base = props.modelValue && typeof props.modelValue === 'object' && !Array.isArray(props.modelValue) ? { ...(props.modelValue as Record<string, unknown>) } : {}
  if (value === undefined) delete base[name]
  else base[name] = value
  setValue(base)
}

function childValue(name: string): unknown {
  if (props.modelValue && typeof props.modelValue === 'object' && !Array.isArray(props.modelValue)) {
    return (props.modelValue as Record<string, unknown>)[name]
  }
  return undefined
}

function setArrayItem(index: number, value: unknown) {
  const list = [...arrayValue.value]
  list[index] = value
  setValue(list)
}
function addArrayItem() { setValue([...arrayValue.value, defaultValue(props.field.items)]) }
function removeArrayItem(index: number) { setValue(arrayValue.value.filter((_, i) => i !== index)) }

function itemIsPrimitive(): boolean {
  const item = props.field.items
  return !!item && ['string', 'integer', 'number', 'boolean'].includes(item.type) && !item.enum?.length
}
function itemIsString(): boolean {
  return props.field.items?.type === 'string'
}
function itemText(item: unknown): string {
  if (typeof item === 'string') return item
  return safeStringify(item)
}
function updateItemFromText(index: number, text: string) {
  if (itemIsString()) {
    setArrayItem(index, text)
    return
  }
  try {
    setArrayItem(index, text.trim() === '' ? undefined : JSON.parse(text))
    jsonError.value = ''
  } catch (error) {
    jsonError.value = `JSON 无效：${error instanceof Error ? error.message : String(error)}`
  }
}

function commitJSON() {
  try {
    setValue(jsonText.value.trim() === '' ? undefined : JSON.parse(jsonText.value))
    jsonError.value = ''
  } catch (error) {
    jsonError.value = `JSON 无效：${error instanceof Error ? error.message : String(error)}`
  }
}
function onAnyText(text: string) {
  jsonText.value = text
  commitJSON()
}

function enumValue(): string | null {
  return typeof props.modelValue === 'string' ? props.modelValue : null
}
function numberValue(): number | null {
  return typeof props.modelValue === 'number' ? props.modelValue : null
}
function textValue(): string {
  if (props.modelValue === undefined || props.modelValue === null) return ''
  return typeof props.modelValue === 'string' ? props.modelValue : String(props.modelValue)
}
</script>

<template>
  <template v-if="field.enum?.length">
    <NSelect :value="enumValue()" :options="enumOptions" clearable @update:value="(value) => setValue(value ?? '')" />
  </template>
  <template v-else-if="field.type === 'boolean'">
    <NSwitch :value="Boolean(modelValue)" @update:value="(value) => setValue(value)" />
  </template>
  <template v-else-if="field.type === 'integer' || field.type === 'number'">
    <NInputNumber :value="numberValue()" :show-button="false" @update:value="(value) => setValue(value ?? 0)" />
  </template>
  <template v-else-if="field.type === 'array'">
    <div class="schema-array">
      <div v-for="(item, index) in arrayValue" :key="index" class="schema-array-item">
        <ConfigFieldEditor v-if="field.items && itemIsPrimitive()" :field="field.items" :model-value="item" @update:model-value="(value) => setArrayItem(index, value)" />
        <NInput v-else :value="itemText(item)" type="textarea" :autosize="{ minRows: 2, maxRows: 8 }" @update:value="(text) => updateItemFromText(index, text)" />
        <NButton size="tiny" quaternary type="error" @click="removeArrayItem(index)">删除</NButton>
      </div>
      <NButton size="tiny" dashed @click="addArrayItem">添加一项</NButton>
      <p v-if="jsonError" class="field-hint schema-error">{{ jsonError }}</p>
    </div>
  </template>
  <template v-else-if="field.type === 'object'">
    <div class="schema-object">
      <div v-for="child in objectFields" :key="child.yaml" class="schema-field">
        <label>{{ child.yaml }}<small v-if="child.enum?.length" class="muted">（{{ child.enum.join(' / ') }}）</small><small v-else class="muted">（{{ child.type }}）</small></label>
        <ConfigFieldEditor :field="child" :model-value="childValue(child.yaml)" @update:model-value="(value) => setChild(child.yaml, value)" />
      </div>
      <NInput v-if="!objectFields.length" :value="safeStringify(modelValue)" type="textarea" :autosize="{ minRows: 3, maxRows: 10 }" @update:value="onAnyText" />
    </div>
  </template>
  <template v-else-if="field.type === 'any' || field.kind === 'any'">
    <NInput :value="jsonText" type="textarea" :autosize="{ minRows: 3, maxRows: 12 }" placeholder="JSON" @update:value="onAnyText" />
    <p v-if="jsonError" class="field-hint schema-error">{{ jsonError }}</p>
  </template>
  <template v-else>
    <NInput :value="textValue()" @update:value="(value) => setValue(value)" />
  </template>
</template>
