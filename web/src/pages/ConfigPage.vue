<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { NAlert, NButton, NCard, NInput, NTag } from 'naive-ui'
import { parse as parseYAML, stringify as stringifyYAML } from 'yaml'
import { api, type ApiError, type MosdnsConfigSchema, type MosdnsConfigSnapshot, type MosdnsConfigValidation, type MosdnsConfigVersion, type SchemaField, type SystemStatus } from '@/lib/api'
import { notify } from '@/lib/notify'
import { confirmAction } from '@/lib/dialog'
import ConfigFieldEditor from '@/components/ConfigFieldEditor.vue'
import DnsSettingsPanel from '@/components/DnsSettingsPanel.vue'

type GlobalField = { key: string; label: string; hint?: string }
type GlobalSection = { key: string; title: string; description: string; fields: GlobalField[] }

const router = useRouter()
const globalSections: GlobalSection[] = [
  {
    key: 'log',
    title: '日志',
    description: 'mosdns 启动日志配置。修改会写入 YAML，但日志输出属于启动配置，需要重启 mosdns 才会切换。',
    fields: [
      { key: 'level', label: '日志级别', hint: 'trace / debug / info / warn / error' },
      { key: 'file', label: '日志文件', hint: '留空输出到 stderr（推荐，由 journald 收集）；如需文件请使用 /var/lib/mosdns/mosdns.log，服务对 /var/log 无写权限' },
      { key: 'production', label: '生产模式', hint: '开启后使用 JSON 结构化日志' },
    ],
  },
  {
    key: 'api',
    title: '内部 API',
    description: '控制器和 mosdns 插件调用的内部 HTTP API，只应监听本机或容器内网。',
    fields: [{ key: 'http', label: 'HTTP 监听地址' }],
  },
  {
    key: 'include',
    title: '额外配置文件',
    description: '可选：把额外的 YAML 文件合并进配置（路径相对配置文件目录或绝对路径）。',
    fields: [{ key: '__array__', label: 'include 文件列表' }],
  },
]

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
const configObject = ref<Record<string, unknown>>({})
const validation = ref<MosdnsConfigValidation | null>(null)
const validationError = ref('')
const dirty = ref(false)
const runtimeStatus = ref<SystemStatus | null>(null)
const runtimeRegistry = ref<{ version: number; default_group_id: string } | null>(null)
const runtimeApplied = ref<Record<string, { run_id: number; applied_at_ms: number }>>({})
const runtimeErrors = ref<Record<string, string>>({})

const topFields = computed(() => schema.value?.top_level ?? [])

function normalizeConfig(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('配置必须是 YAML 映射（对象）')
  return { ...(value as Record<string, unknown>) }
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
function sectionNode(section: GlobalSection): Record<string, unknown> {
  const value = configObject.value[section.key]
  if (value && typeof value === 'object' && !Array.isArray(value)) return value as Record<string, unknown>
  return {}
}
function schemaFieldFor(section: GlobalSection, key: string): SchemaField {
  const sectionField = topFields.value.find((field) => field.yaml === section.key)
  if (key === '__array__') return sectionField ?? { name: section.key, yaml: section.key, type: 'array', items: { name: 'path', yaml: 'path', type: 'string' } }
  const child = sectionField?.fields?.find((field) => field.yaml === key)
  return child ?? { name: key, yaml: key, type: 'string' }
}
function valueFor(section: GlobalSection, key: string): unknown {
  if (key === '__array__') return configObject.value[section.key]
  return sectionNode(section)[key]
}
function markDirty() { dirty.value = true }
function go(path: string) { void router.push(path) }
function setGlobalValue(section: GlobalSection, key: string, value: unknown) {
  dirty.value = true
  if (key === '__array__') {
    configObject.value = { ...configObject.value, [section.key]: value }
    return
  }
  const current = sectionNode(section)
  const next = { ...current }
  if (value === undefined) delete next[key]
  else next[key] = value
  configObject.value = { ...configObject.value, [section.key]: next }
}
function onRawInput(value: string) { rawYAML.value = value; dirty.value = true }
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

async function loadRuntime() {
  const [statusResult, registryResult, appliedResult] = await Promise.allSettled([
    api.systemStatus(),
    api.upstreamGroups(),
    api.ipPrefApplied(),
  ])
  runtimeStatus.value = statusResult.status === 'fulfilled' ? statusResult.value : null
  runtimeRegistry.value = registryResult.status === 'fulfilled'
    ? { version: registryResult.value.version, default_group_id: registryResult.value.default_group_id }
    : null
  runtimeApplied.value = appliedResult.status === 'fulfilled' ? (appliedResult.value ?? {}) : {}
  runtimeErrors.value = {
    status: statusResult.status === 'rejected' ? (statusResult.reason instanceof Error ? statusResult.reason.message : '运行时不可用') : '',
    registry: registryResult.status === 'rejected' ? (registryResult.reason instanceof Error ? registryResult.reason.message : '上游注册表不可用') : '',
    applied: appliedResult.status === 'rejected' ? (appliedResult.reason instanceof Error ? appliedResult.reason.message : '应用状态不可用') : '',
  }
}

async function load() {
  loading.value = true
  unavailable.value = ''
  try {
    const [nextSnapshot, nextSchema, nextVersions] = await Promise.all([api.mosdnsConfig(), api.mosdnsConfigSchema(), api.mosdnsConfigVersions(10)])
    snapshot.value = nextSnapshot
    schema.value = nextSchema
    versions.value = nextVersions.items
    rawYAML.value = nextSnapshot.current.content
    parseIntoForm(nextSnapshot.current.content)
    dirty.value = false
  } catch (error) {
    const apiError = error as ApiError
    if (apiError.code === 'CONFIG_MANAGER_UNAVAILABLE') unavailable.value = apiError.message
    else notify.error(error instanceof Error ? error.message : '无法加载 mosdns 配置')
  } finally {
    loading.value = false
  }
  await loadRuntime()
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
  if (!await confirmAction('将把完整 mosdns 配置原子写入并热重载插件图（DNS 监听保持不变）。继续？', { title: '应用 mosdns 配置', positiveText: '校验并应用' })) return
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
      <div><p class="eyebrow">数据面配置</p><h1>mosdns 启动配置</h1></div>
      <div class="inline-controls">
        <NButton :loading="loading" @click="load">刷新</NButton>
        <NButton :type="mode === 'yaml' ? 'primary' : 'default'" :disabled="!schema" @click="switchMode(mode === 'form' ? 'yaml' : 'form')">{{ mode === 'form' ? '高级：完整 YAML' : '返回全局配置' }}</NButton>
        <NTag v-if="dirty" type="warning" size="small">有未保存修改</NTag>
        <NButton :loading="validating" :disabled="loading || !schema" @click="validate">校验</NButton>
        <NButton type="primary" :loading="saving" :disabled="loading || !schema" @click="apply">保存全局配置并热重载</NButton>
      </div>
    </header>

    <NAlert v-if="unavailable" type="warning" class="form-alert" :show-icon="true">{{ unavailable }}</NAlert>
    <NAlert v-if="restartNotice" type="error" class="form-alert" :show-icon="true">{{ restartNotice }}</NAlert>
    <NAlert type="info" class="form-alert" :show-icon="true">
      当前使用 <strong>mosdns v5 配置格式</strong>。官方 v5 的顶层全局配置只有 <code>log</code>（level/file/production）、<code>api</code>（http）、<code>include</code> 和 <code>plugins</code> 四类；本页管理启动配置和全局日志/API/include。
    </NAlert>
    <NAlert type="warning" class="form-alert" :show-icon="true">
      规则和上游组<strong>不会写进这个 YAML</strong>：它们由 WebUI 通过 mosdns 动态插件 API 热更新，并持久化到 <code>/var/lib/mosdns/dynamic-rules.json</code> 与上游注册表快照。mosdns 重启时会从这些快照恢复，所以 YAML 只需描述插件和启动参数。规则、上游请分别到「规则管理」「上游 DNS」页面配置。
    </NAlert>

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
      <NCard size="small" title="说明">
        <p class="field-hint">表单模式只显示全局配置项，保存时会保留完整 <code>plugins</code> 配置。需要编辑插件或排查配置时再切换到「高级：完整 YAML」。</p>
        <p class="field-hint">监听端口与 53 端口重定向开关已移动到「系统设置」。</p>
      </NCard>
    </div>

    <NCard size="small" title="运行时生效状态（动态数据，不写入 YAML）" class="config-runtime-card">
      <div class="config-runtime-grid">
        <div><span>DNS 规则快照</span><strong>v{{ runtimeStatus?.mosdns?.snapshot_version ?? '-' }}</strong><small class="mono">{{ runtimeStatus?.mosdns?.checksum ? runtimeStatus.mosdns.checksum.slice(0, 24) + '…' : (runtimeErrors.status || '运行时不可用') }}</small></div>
        <div><span>上游注册表</span><strong>v{{ runtimeRegistry?.version ?? '-' }}</strong><small>默认组：{{ runtimeRegistry?.default_group_id || runtimeErrors.registry || '-' }}</small></div>
        <div><span>优选 IP black_hole</span><strong>{{ Object.keys(runtimeApplied).length ? '已应用' : '未应用' }}</strong><small>{{ Object.entries(runtimeApplied).map(([kind, state]) => `${kind} #${state.run_id}`).join('、') || runtimeErrors.applied || '暂无应用' }}</small></div>
      </div>
      <NAlert v-if="Object.values(runtimeErrors).some(Boolean)" type="warning" :show-icon="false" class="form-alert">部分运行时数据获取失败：{{ Object.values(runtimeErrors).filter(Boolean).join('；') }}</NAlert>
      <div class="inline-controls">
        <NButton size="small" @click="go('/rules')">规则管理</NButton>
        <NButton size="small" @click="go('/upstreams')">上游 DNS</NButton>
        <NButton size="small" @click="go('/ip-pref')">网络加速</NButton>
        <NButton size="small" @click="go('/geodata')">数据库更新</NButton>
      </div>
    </NCard>

    <template v-if="schema && !unavailable">
      <NAlert v-if="validationError" type="error" class="form-alert" :show-icon="true">{{ validationError }}</NAlert>
      <NAlert v-else-if="validation" type="success" class="form-alert" :show-icon="true">
        校验通过：{{ validation.plugin_count }} 个可热重载插件，{{ validation.server_config_count }} 个 server 配置，sha256 {{ validation.config_sha256.slice(0, 16) }}…
        <template v-if="validation.warnings?.length"> 警告：{{ validation.warnings.join('；') }}</template>
      </NAlert>

      <div v-if="mode === 'yaml'" class="config-yaml-editor">
        <NInput :value="rawYAML" type="textarea" :autosize="{ minRows: 20, maxRows: 44 }" placeholder="mosdns config.yaml" class="mono" @update:value="onRawInput" />
        <p v-if="yamlError" class="field-hint schema-error">{{ yamlError }}</p>
      </div>

      <template v-else>
        <NCard v-for="section in globalSections" :key="section.key" size="small" :title="section.title" class="config-global-card">
          <p class="field-hint config-global-description">{{ section.description }}</p>
          <div class="config-global-grid">
            <div v-for="field in section.fields" :key="field.key" class="schema-field">
              <label>{{ field.label }}<small class="muted">（{{ field.key === '__array__' ? section.key : field.key }}）</small></label>
              <ConfigFieldEditor :field="schemaFieldFor(section, field.key)" :model-value="valueFor(section, field.key)" @update:model-value="(value) => setGlobalValue(section, field.key, value)" />
              <p v-if="field.hint" class="field-hint">{{ field.hint }}</p>
            </div>
          </div>
        </NCard>
      </template>

      <div class="config-save-bar"><span v-if="dirty" class="muted">有未保存的全局配置修改</span><NButton :disabled="loading" @click="load">放弃修改</NButton><NButton type="primary" :loading="saving" :disabled="loading" @click="apply">保存全局配置并热重载</NButton></div>

      <DnsSettingsPanel />

      <NCard size="small" title="配置版本历史（仅保留最近 10 条）" class="config-history">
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
