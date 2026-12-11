<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { NAlert, NButton, NCard, NInput, NTag } from 'naive-ui'
import { parse as parseYAML, stringify as stringifyYAML } from 'yaml'
import { api, type ApiError, type MosdnsConfigSchema, type MosdnsConfigSnapshot, type MosdnsConfigValidation, type MosdnsConfigVersion, type PluginSchema, type SchemaField } from '@/lib/api'
import { notify } from '@/lib/notify'
import { confirmAction } from '@/lib/dialog'
import ConfigFieldEditor from '@/components/ConfigFieldEditor.vue'

type PluginConfig = { tag: string; type: string; args: unknown }

const loading = ref(false)
const saving = ref(false)
const validating = ref(false)
const unavailable = ref('')
const restartNotice = ref('')
const snapshot = ref<MosdnsConfigSnapshot | null>(null)
const schema = ref<MosdnsConfigSchema | null>(null)
const versions = ref<MosdnsConfigVersion[]>([])
const mode = ref<'form' | 'yaml'>('form')
const rawYAML = ref('')
const yamlError = ref('')
const configObject = ref<Record<string, unknown>>({ plugins: [] })
const validation = ref<MosdnsConfigValidation | null>(null)
const validationError = ref('')
const argsDrafts = ref<Record<number, string>>({})

const pluginSchemas = computed<Record<string, PluginSchema>>(() => Object.fromEntries((schema.value?.plugin_types ?? []).map((item) => [item.type, item])))
const pluginOptions = computed(() => (schema.value?.plugin_types ?? []).map((item) => ({ label: item.type, value: item.type })))
const topFields = computed(() => (schema.value?.top_level ?? []).filter((field) => field.yaml !== 'plugins'))
const plugins = computed<PluginConfig[]>(() => (Array.isArray(configObject.value.plugins) ? (configObject.value.plugins as PluginConfig[]) : []))

function normalizeConfig(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('配置必须是 YAML 映射（对象）')
  const config = { ...(value as Record<string, unknown>) }
  config.plugins = Array.isArray(config.plugins) ? (config.plugins as unknown[]).map((item) => ({ ...(item as Record<string, unknown>) })) : []
  return config
}

function contentText(): string {
  return mode.value === 'yaml' ? rawYAML.value : stringifyYAML(configObject.value)
}

function parseIntoForm(content: string) {
  try {
    configObject.value = normalizeConfig(parseYAML(content))
    yamlError.value = ''
  } catch (error) {
    yamlError.value = `YAML 无效：${error instanceof Error ? error.message : String(error)}`
  }
}

function setTopField(field: SchemaField, value: unknown) {
  configObject.value = { ...configObject.value, [field.yaml]: value }
}

function pluginSchema(type: string): PluginSchema | undefined { return pluginSchemas.value[type] }
function hasStructuredArgs(type: string): boolean {
  const plugin = pluginSchema(type)
  return !!plugin && plugin.fields.length > 0
}
function pluginArgsField(type: string): SchemaField {
  const plugin = pluginSchema(type)
  return { name: 'Args', yaml: 'args', type: 'object', kind: 'object', fields: plugin?.fields ?? [] }
}

function updatePlugin(index: number, patch: Partial<PluginConfig>) {
  const list = [...plugins.value]
  list[index] = { ...list[index]!, ...patch }
  configObject.value = { ...configObject.value, plugins: list }
}
function updatePluginType(index: number, type: string) {
  const plugin = pluginSchemas.value[type]
  updatePlugin(index, { type, args: plugin && plugin.fields.length ? (plugins.value[index]?.args ?? {}) : (plugins.value[index]?.args ?? '') })
  const drafts = { ...argsDrafts.value }
  delete drafts[index]
  argsDrafts.value = drafts
}
function updatePluginArgs(index: number, args: unknown) { updatePlugin(index, { args }) }
function pluginArgsJSON(index: number): string {
  if (argsDrafts.value[index] !== undefined) return argsDrafts.value[index]!
  const args = plugins.value[index]?.args
  try { return JSON.stringify(args ?? {}, null, 2) } catch { return '' }
}
function updatePluginArgsJSON(index: number, text: string) {
  argsDrafts.value = { ...argsDrafts.value, [index]: text }
  try {
    updatePluginArgs(index, text.trim() === '' ? {} : JSON.parse(text))
    validationError.value = ''
  } catch (error) {
    validationError.value = `插件参数 JSON 无效：${error instanceof Error ? error.message : String(error)}`
  }
}
function addPlugin() {
  const type = pluginOptions.value[0]?.value ?? 'sequence'
  const list = [...plugins.value]
  list.push({ tag: `plugin_${list.length + 1}`, type, args: pluginSchema(type)?.fields.length ? {} : '' })
  configObject.value = { ...configObject.value, plugins: list }
}
function removePlugin(index: number) {
  configObject.value = { ...configObject.value, plugins: plugins.value.filter((_, i) => i !== index) }
}
function movePlugin(index: number, delta: number) {
  const target = index + delta
  const list = [...plugins.value]
  if (target < 0 || target >= list.length) return
  const [item] = list.splice(index, 1)
  if (item) list.splice(target, 0, item)
  configObject.value = { ...configObject.value, plugins: list }
}
function switchMode(next: 'form' | 'yaml') {
  if (next === mode.value) return
  if (next === 'form') {
    parseIntoForm(rawYAML.value)
    if (yamlError.value) { notify.error('YAML 存在语法错误，无法切换到表单模式'); return }
  } else {
    rawYAML.value = stringifyYAML(configObject.value)
  }
  mode.value = next
}

async function load() {
  loading.value = true
  unavailable.value = ''
  try {
    const [nextSnapshot, nextSchema, nextVersions] = await Promise.all([api.mosdnsConfig(), api.mosdnsConfigSchema(), api.mosdnsConfigVersions(50)])
    snapshot.value = nextSnapshot
    schema.value = nextSchema
    versions.value = nextVersions.items
    rawYAML.value = nextSnapshot.current.content
    parseIntoForm(nextSnapshot.current.content)
  } catch (error) {
    const apiError = error as ApiError
    if (apiError.code === 'CONFIG_MANAGER_UNAVAILABLE') unavailable.value = apiError.message
    else notify.error(error instanceof Error ? error.message : '无法加载 mosdns 配置')
  } finally {
    loading.value = false
  }
}

async function validate() {
  if (mode.value === 'yaml' && yamlError.value) return
  validating.value = true
  validation.value = null
  validationError.value = ''
  try {
    validation.value = await api.validateMosdnsConfig(contentText())
    notify.success('配置校验通过')
  } catch (error) {
    validationError.value = error instanceof Error ? error.message : '配置校验失败'
  } finally {
    validating.value = false
  }
}

async function apply() {
  if (mode.value === 'yaml' && yamlError.value) { notify.error('YAML 存在语法错误，请先修正'); return }
  if (!await confirmAction('将把整个 mosdns 配置原子写入并热重载插件图（DNS 监听保持不变）。继续？', { title: '应用 mosdns 配置', positiveText: '校验并应用' })) return
  saving.value = true
  validation.value = null
  validationError.value = ''
  restartNotice.value = ''
  try {
    const result = await api.applyMosdnsConfig(contentText(), snapshot.value?.current.config_sha256)
    validation.value = result.validation
    notify.success(`配置已热重载：generation ${result.reload.generation}，${result.reload.duration_ms} ms`)
    await load()
  } catch (error) {
    const apiError = error as ApiError
    if (apiError.code === 'SERVER_RESTART_REQUIRED') {
      restartNotice.value = apiError.message
      notify.error(apiError.message, '需要重启 mosdns')
    } else if (apiError.code === 'CONFIG_INVALID') {
      validationError.value = apiError.message
      notify.error(apiError.message, '配置校验失败')
    } else {
      notify.error(error instanceof Error ? error.message : '配置应用失败')
    }
  } finally {
    saving.value = false
  }
}

async function rollback(version: MosdnsConfigVersion) {
  if (!await confirmAction(`将重新应用版本 #${version.id}（${version.config_sha256.slice(0, 12)}…）并回滚当前配置，继续？`, { title: '回滚 mosdns 配置', positiveText: '回滚并热重载' })) return
  saving.value = true
  try {
    const result = await api.rollbackMosdnsConfig(version.id)
    notify.success(`已回滚并热重载：generation ${result.reload.generation}`)
    await load()
  } catch (error) {
    const apiError = error as ApiError
    if (apiError.code === 'SERVER_RESTART_REQUIRED') restartNotice.value = apiError.message
    notify.error(error instanceof Error ? error.message : '回滚失败')
  } finally {
    saving.value = false
  }
}

function statusTagType(status: string): 'success' | 'warning' | 'default' {
  if (status === 'active') return 'success'
  if (status === 'failed') return 'warning'
  return 'default'
}
function formatTime(ms?: number) { return ms ? new Date(ms).toLocaleString() : '-' }

onMounted(load)
</script>

<template>
  <section class="page">
    <header class="page-heading">
      <div><p class="eyebrow">数据面配置</p><h1>mosdns 配置</h1></div>
      <div class="inline-controls">
        <NButton :loading="loading" @click="load">刷新</NButton>
        <NButton :loading="validating" :disabled="loading || !schema" @click="validate">校验</NButton>
        <NButton type="primary" :loading="saving" :disabled="loading || !schema" @click="apply">校验并热重载</NButton>
      </div>
    </header>

    <NAlert v-if="unavailable" type="warning" class="form-alert" :show-icon="true">{{ unavailable }}</NAlert>
    <NAlert v-if="restartNotice" type="error" class="form-alert" :show-icon="true">{{ restartNotice }}</NAlert>

    <div v-if="snapshot" class="config-status-grid">
      <NCard size="small" title="运行状态">
        <dl class="status-list">
          <dt>generation</dt><dd>{{ snapshot.status.generation }}</dd>
          <dt>非 server 插件</dt><dd>{{ snapshot.status.plugin_count }}</dd>
          <dt>server 插件</dt><dd>{{ snapshot.status.server_count }}</dd>
          <dt>配置文件</dt><dd class="mono">{{ snapshot.status.config_file }}</dd>
          <dt>当前 sha256</dt><dd class="mono">{{ snapshot.current.config_sha256.slice(0, 16) }}…</dd>
          <dt>最近热重载</dt><dd>{{ snapshot.status.last_reload_error || (snapshot.status.last_reload_duration_ms !== undefined ? `${snapshot.status.last_reload_duration_ms} ms` : '-') }}</dd>
        </dl>
      </NCard>
      <NCard size="small" title="编辑方式">
        <div class="config-mode-switch">
          <NButton :type="mode === 'form' ? 'primary' : 'default'" size="small" @click="switchMode('form')">可视化表单</NButton>
          <NButton :type="mode === 'yaml' ? 'primary' : 'default'" size="small" @click="switchMode('yaml')">YAML 高级编辑</NButton>
        </div>
        <p class="field-hint">表单根据 mosdns 插件参数 schema 自动生成；复杂/未覆盖参数请使用 YAML 模式。监听地址等 server 插件变更会提示需要重启 mosdns。</p>
      </NCard>
    </div>

    <template v-if="schema && !unavailable">
      <NAlert v-if="validationError" type="error" class="form-alert" :show-icon="true">{{ validationError }}</NAlert>
      <NAlert v-else-if="validation" type="success" class="form-alert" :show-icon="true">
        校验通过：{{ validation.plugin_count }} 个可热重载插件，{{ validation.server_config_count }} 个 server 配置，sha256 {{ validation.config_sha256.slice(0, 16) }}…
        <template v-if="validation.warnings?.length"> 警告：{{ validation.warnings.join('；') }}</template>
      </NAlert>

      <div v-if="mode === 'yaml'" class="config-yaml-editor">
        <NInput v-model:value="rawYAML" type="textarea" :autosize="{ minRows: 18, maxRows: 40 }" placeholder="mosdns config.yaml" class="mono" />
        <p v-if="yamlError" class="field-hint schema-error">{{ yamlError }}</p>
      </div>

      <template v-else>
        <NCard size="small" title="顶层配置">
          <div class="config-top-fields">
            <div v-for="field in topFields" :key="field.yaml" class="schema-field">
              <label>{{ field.yaml }}<small class="muted">（{{ field.type }}）</small></label>
              <ConfigFieldEditor :field="field" :model-value="configObject[field.yaml]" @update:model-value="(value) => setTopField(field, value)" />
            </div>
          </div>
        </NCard>

        <div class="config-plugin-heading">
          <h2>插件列表<span class="muted">（{{ plugins.length }}）</span></h2>
          <NButton size="small" dashed @click="addPlugin">添加插件</NButton>
        </div>
        <div class="config-plugin-list">
          <NCard v-for="(plugin, index) in plugins" :key="index" size="small" class="config-plugin-card">
            <template #header>
              <div class="config-plugin-header">
                <NInput :value="plugin.tag" size="small" class="config-plugin-tag" placeholder="tag" @update:value="(value) => updatePlugin(index, { tag: value })" />
                <NSelect :value="plugin.type" size="small" :options="pluginOptions" filterable @update:value="(value: string) => updatePluginType(index, value)" />
                <div class="inline-controls">
                  <NButton size="tiny" quaternary :disabled="index === 0" @click="movePlugin(index, -1)">上移</NButton>
                  <NButton size="tiny" quaternary :disabled="index === plugins.length - 1" @click="movePlugin(index, 1)">下移</NButton>
                  <NButton size="tiny" type="error" secondary @click="removePlugin(index)">删除</NButton>
                </div>
              </div>
            </template>
            <div v-if="hasStructuredArgs(plugin.type)" class="config-plugin-args">
              <ConfigFieldEditor :field="pluginArgsField(plugin.type)" :model-value="plugin.args" @update:model-value="(value) => updatePluginArgs(index, value)" />
            </div>
            <div v-else class="config-plugin-args">
              <label class="schema-field-label">args（JSON；该插件参数不是结构体，使用原始 JSON 编辑）</label>
              <NInput :value="pluginArgsJSON(index)" type="textarea" :autosize="{ minRows: 3, maxRows: 16 }" @update:value="(text) => updatePluginArgsJSON(index, text)" />
            </div>
          </NCard>
          <p v-if="!plugins.length" class="muted">暂无插件配置</p>
        </div>
      </template>

      <NCard size="small" title="配置版本历史" class="config-history">
        <div class="table-wrap">
          <table>
            <thead><tr><th>#</th><th>sha256</th><th>状态</th><th>操作人</th><th>创建时间</th><th>应用时间</th><th></th></tr></thead>
            <tbody>
              <tr v-for="version in versions" :key="version.id">
                <td>{{ version.id }}</td>
                <td class="mono">{{ version.config_sha256.slice(0, 16) }}…</td>
                <td><NTag size="small" :type="statusTagType(version.status)">{{ version.status }}</NTag></td>
                <td>{{ version.created_by ? `#${version.created_by}` : '-' }}</td>
                <td>{{ formatTime(version.created_at_ms) }}</td>
                <td>{{ formatTime(version.applied_at_ms) }}</td>
                <td><NButton size="tiny" :disabled="version.status === 'active' || saving" @click="rollback(version)">回滚</NButton></td>
              </tr>
              <tr v-if="!versions.length"><td colspan="7" class="empty-cell">暂无配置版本</td></tr>
            </tbody>
          </table>
        </div>
      </NCard>
    </template>
  </section>
</template>
