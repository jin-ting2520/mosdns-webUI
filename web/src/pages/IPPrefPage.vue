<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { NAlert, NButton, NCard, NInput, NInputNumber, NProgress, NSelect, NSwitch, NTag } from 'naive-ui'
import { api, type ApiError, type IPPrefAppliedState, type IPPrefConfig, type IPPrefKindConfig, type IPPrefRun } from '@/lib/api'
import { notify } from '@/lib/notify'
import { confirmAction } from '@/lib/dialog'

type Kind = 'cloudflare' | 'github'

const loading = ref(false)
const saving = ref(false)
const applying = ref(false)
const starting = ref(false)
const config = ref<IPPrefConfig | null>(null)
const activeKind = ref<Kind>('cloudflare')
const runs = ref<IPPrefRun[]>([])
const applied = ref<Record<string, IPPrefAppliedState>>({})
const selectedRun = ref<IPPrefRun | null>(null)
let pollTimer: number | undefined

const kindMeta = {
  cloudflare: { label: 'Cloudflare 优选 IP', source: 'ip-pref:cloudflare', hint: '从 Cloudflare 官方 IP 段自动抽样测速，下载测速后选出低延迟高带宽 IP；应用时通过 ip_set + black_hole 按响应 IP 匹配，自动覆盖所有 Cloudflare 域名，无需维护域名列表。' },
  github: { label: 'GitHub Hosts 优化', source: 'ip-pref:github', hint: '通过 DoH 解析 GitHub 域名并做 TCP + TLS 证书校验测速，为每个域名选出最快 IP；应用时通过 black_hole 按域名改写响应 IP。' },
}

// 预设下载测速地址筛选自 XIU2/CloudflareSpeedTest 文档与社区公益列表
// （github.com/XIU2/CloudflareSpeedTest/discussions/490），均为 Cloudflare CDN
// 上的 https 直链，并已在本机实测可访问。第三方公益地址可能随时失效或限速。
const CUSTOM_TEST_URL = '__custom__'
const testUrlPresets = [
  { label: 'Cloudflare 官方 · 8 MB（推荐）', value: 'https://speed.cloudflare.com/__down?bytes=8388608' },
  { label: 'Cloudflare 官方 · 约 95 MB', value: 'https://speed.cloudflare.com/__down?bytes=99999999' },
  { label: 'Parallels CDN · 约 200 MB（Cloudflare）', value: 'https://download.parallels.com/desktop/v15/15.1.5-47309/ParallelsDesktop-15.1.5-47309.dmg' },
  { label: 'Parallels CDN · 约 317 MB（Cloudflare）', value: 'https://download.parallels.com/desktop/v17/17.1.1-51537/ParallelsDesktop-17.1.1-51537.dmg' },
  { label: 'OpenBSD 7.7 CDN · 约 483 MB（Cloudflare）', value: 'https://cloudflare.cdn.openbsd.org/pub/OpenBSD/7.7/amd64/base77.tgz' },
  { label: 'poorhub · 约 138 MB（社区公益）', value: 'https://speedtest.poorhub.pro/cf.7z' },
  { label: '178965 · 100 MB（社区公益）', value: 'https://down2.178965.xyz/download/100MB.zip' },
]
const testUrlOptions = computed(() => [...testUrlPresets, { label: '自定义链接…', value: CUSTOM_TEST_URL }])

const profile = computed<IPPrefKindConfig | null>(() => (config.value ? config.value[activeKind.value] : null))
const filteredRuns = computed(() => runs.value.filter((run) => run.kind === activeKind.value))
const activeApplied = computed(() => applied.value[activeKind.value])
const intervalHours = computed({
  get: () => (profile.value ? Math.round(profile.value.interval_seconds / 360) / 10 : 0),
  set: (value: number) => updateProfile('interval_seconds', Math.max(0, Math.round(value * 3600))),
})
const domainsText = computed({
  get: () => profile.value?.domains.join('\n') ?? '',
  set: (value: string) => updateProfile('domains', splitLines(value)),
})
const cidrURLsText = computed({
  get: () => profile.value?.cidr_urls?.join('\n') ?? '',
  set: (value: string) => updateProfile('cidr_urls', splitLines(value)),
})
const dohText = computed({
  get: () => profile.value?.doh_endpoints?.join('\n') ?? '',
  set: (value: string) => updateProfile('doh_endpoints', splitLines(value)),
})
const testUrlChoice = computed({
  get: () => {
    const url = profile.value?.test_url ?? ''
    return testUrlPresets.some((preset) => preset.value === url) ? url : CUSTOM_TEST_URL
  },
  set: (value: string) => {
    if (value === CUSTOM_TEST_URL) {
      if (testUrlPresets.some((preset) => preset.value === (profile.value?.test_url ?? ''))) updateProfile('test_url', '')
      return
    }
    updateProfile('test_url', value)
  },
})
const customTestUrl = computed({
  get: () => {
    const url = profile.value?.test_url ?? ''
    return testUrlPresets.some((preset) => preset.value === url) ? '' : url
  },
  set: (value: string) => updateProfile('test_url', value),
})

function testUrlError(value?: string): string {
  const raw = (value ?? '').trim()
  if (!raw) return '请选择预设或填写自定义下载测速 URL'
  try {
    const parsed = new URL(raw)
    if (parsed.protocol !== 'https:' || !parsed.hostname) return '下载测速 URL 必须是 https:// 开头的有效地址'
  } catch {
    return '下载测速 URL 格式无效'
  }
  return ''
}

function splitLines(value: string): string[] { return value.split(/\r?\n/).map((line) => line.trim()).filter(Boolean) }
function updateProfile<K extends keyof IPPrefKindConfig>(field: K, value: IPPrefKindConfig[K]) {
  if (!config.value) return
  config.value = { ...config.value, [activeKind.value]: { ...config.value[activeKind.value], [field]: value } }
}
function formatTime(value?: number) { return value ? new Date(value).toLocaleString() : '-' }
function statusTagType(status: string): 'success' | 'warning' | 'info' {
  if (status === 'succeeded') return 'success'
  if (status === 'running') return 'info'
  return 'warning'
}
function progressPercent(run: IPPrefRun): number { return run.total > 0 ? Math.min(100, Math.round((run.probed / run.total) * 100)) : 0 }

async function load() {
  loading.value = true
  try {
    const [cfg, runList, appliedState] = await Promise.all([api.ipPrefConfig(), api.ipPrefRuns(20), api.ipPrefApplied()])
    config.value = cfg
    runs.value = runList.items ?? []
    applied.value = appliedState ?? {}
    const latest = runs.value.find((run) => run.kind === activeKind.value)
    if (latest) await selectRun(latest)
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '无法加载优选 IP 配置')
  } finally {
    loading.value = false
  }
}

watch(activeKind, async (kind) => {
  const latest = runs.value.find((run) => run.kind === kind)
  if (latest) await selectRun(latest)
  else selectedRun.value = null
})

async function save() {
  if (!config.value) return
  const urlError = testUrlError(config.value.cloudflare.test_url)
  if (urlError) { notify.error(urlError, '下载测速 URL 无效'); return }
  saving.value = true
  try {
    config.value = await api.updateIPPrefConfig(config.value)
    notify.success('优选 IP 配置已保存')
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '保存失败')
  } finally {
    saving.value = false
  }
}

async function startRun() {
  starting.value = true
  try {
    const run = await api.startIPPrefRun(activeKind.value)
    selectedRun.value = run
    notify.success('测速任务已启动')
    schedulePoll()
    await refreshRuns()
  } catch (error) {
    const apiError = error as ApiError
    notify.error(apiError.message || (error instanceof Error ? error.message : '无法启动测速任务'))
  } finally {
    starting.value = false
  }
}

async function refreshRuns() {
  try {
    const result = await api.ipPrefRuns(20)
    runs.value = result.items ?? []
  } catch { /* keep old list */ }
}

async function selectRun(run: IPPrefRun) {
  try {
    selectedRun.value = await api.ipPrefRun(run.id)
    if (selectedRun.value.status === 'running') schedulePoll()
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '无法加载测速结果')
  }
}

function schedulePoll() {
  if (pollTimer) window.clearTimeout(pollTimer)
  pollTimer = window.setTimeout(async () => {
    const run = selectedRun.value
    if (!run || run.status !== 'running') return
    try {
      selectedRun.value = await api.ipPrefRun(run.id)
      await refreshRuns()
      if (selectedRun.value.status === 'running') schedulePoll()
      else applied.value = await api.ipPrefApplied()
    } catch {
      schedulePoll()
    }
  }, 1500)
}

async function applyRun() {
  const run = selectedRun.value
  if (!run || run.status !== 'succeeded') return
  if (!await confirmAction('将通过 mosdns 的 ip_set + black_hole 插件把匹配响应的 IP 改写为本次优选 IP（热重载，不重启监听）；同一类型再次应用会替换旧规则。继续？', { title: '应用优选 IP（black_hole）', positiveText: '应用并热重载' })) return
  applying.value = true
  try {
    const outcome = await api.applyIPPrefRun(run.id)
    applied.value = { ...applied.value, [run.kind]: { run_id: run.id, applied_at_ms: Date.now() } }
    notify.success(`已应用 black_hole 规则（配置版本 ${outcome.config_version}，${outcome.rule_count} 条匹配规则，热重载 ${outcome.reload_ms} ms）`)
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '应用优选 IP 规则失败')
  } finally {
    applying.value = false
  }
}

async function clearApplied() {
  const kind = activeKind.value
  if (!activeApplied.value) { notify.warning('当前类型没有已应用的优选 IP 规则'); return }
  if (!await confirmAction('将移除该类型的 ip_set/black_hole 规则并热重载 mosdns，继续？', { title: '清除已应用优选 IP', positiveText: '清除并热重载' })) return
  applying.value = true
  try {
    await api.clearIPPrefApplied(kind)
    const next = { ...applied.value }
    delete next[kind]
    applied.value = next
    notify.success('已清除该类型的 black_hole 规则')
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '清除失败')
  } finally {
    applying.value = false
  }
}

async function exportRun(format: 'csv' | 'hosts' | 'json') {
  const run = selectedRun.value
  if (!run) return
  try {
    const blob = await api.downloadIPPrefExport(run.id, format)
    const href = URL.createObjectURL(blob)
    const link = document.createElement('a')
    link.href = href
    link.download = `ip-pref-${run.kind}-${run.id}.${format}`
    link.click()
    URL.revokeObjectURL(href)
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '导出失败')
  }
}

onMounted(load)
onUnmounted(() => { if (pollTimer) window.clearTimeout(pollTimer) })
</script>

<template>
  <section class="page">
    <header class="page-heading">
      <div><p class="eyebrow">网络加速</p><h1>优选 IP</h1></div>
      <div class="inline-controls">
        <NButton :loading="loading" @click="load">刷新</NButton>
        <NButton :loading="saving" :disabled="!config" type="primary" @click="save">保存配置</NButton>
        <NButton :loading="starting" type="primary" :disabled="!config" @click="startRun">开始测速</NButton>
      </div>
    </header>

    <div class="inline-controls ip-kind-tabs">
      <NButton v-for="kind in (['cloudflare', 'github'] as Kind[])" :key="kind" :type="activeKind === kind ? 'primary' : 'default'" @click="activeKind = kind">{{ kindMeta[kind].label }}</NButton>
    </div>
    <p class="field-hint">{{ kindMeta[activeKind].hint }} 发布时来源标记为 <code>{{ kindMeta[activeKind].source }}</code>，可随时用新测速结果替换。</p>
    <NAlert type="info" class="form-alert" :show-icon="true">
      Cloudflare 按响应 IP 匹配（自动覆盖所有 Cloudflare 域名），GitHub 按域名精确匹配；两者都由 black_hole 返回静态 A/AAAA（TTL=300）。旧 answer 规则虽然可配置 TTL/优先级，但只能命中明确域名，无法按响应 IP 覆盖整个 Cloudflare 网段，因此本项目统一使用 black_hole。
    </NAlert>

    <NCard v-if="config && profile" size="small" title="测速配置" class="ip-config-card">
      <div class="ip-config-grid">
        <label class="ip-switch"><NSwitch :value="profile.enabled" @update:value="(value) => updateProfile('enabled', value)" /> 启用定时自动刷新</label>
        <label>自动刷新间隔（小时）<NInputNumber :value="intervalHours" :min="0" :max="168" :step="0.5" @update:value="(value) => intervalHours = value ?? 0" /></label>
        <label v-if="activeKind === 'github'" class="ip-domain-field">需要优化的 GitHub 域名（每行一个）<NInput :value="domainsText" type="textarea" :autosize="{ minRows: 4, maxRows: 10 }" @update:value="(value) => domainsText = value" /></label>
        <label v-if="activeKind === 'cloudflare'">Cloudflare IP 段列表 URL（每行一个）<NInput :value="cidrURLsText" type="textarea" :autosize="{ minRows: 2, maxRows: 6 }" @update:value="(value) => cidrURLsText = value" /></label>
        <label v-if="activeKind === 'cloudflare'" class="ip-domain-field">
          下载测速 URL（Cloudflare CDN 直链）
          <NSelect v-model:value="testUrlChoice" :options="testUrlOptions" />
          <NInput v-if="testUrlChoice === CUSTOM_TEST_URL" v-model:value="customTestUrl" placeholder="https://example.com/download.bin" />
          <code v-if="profile.test_url" class="ip-test-url-preview">{{ profile.test_url }}</code>
          <span class="field-hint">预设筛选自 XIU2/CloudflareSpeedTest 文档及其社区公益测速列表（均已实测返回 200，且由 Cloudflare 边缘节点提供）；第三方公益地址可能随时失效或限速，失效时请切换预设或选择「自定义链接」填写 https 直链。</span>
        </label>
        <label v-if="activeKind === 'github'">DoH 解析端点（每行一个）<NInput :value="dohText" type="textarea" :autosize="{ minRows: 2, maxRows: 6 }" @update:value="(value) => dohText = value" /></label>
        <label v-if="activeKind === 'github'">可选 hosts 数据源 URL（GitHub520 等，可留空；不内置第三方数据）<NInput :value="profile.hosts_url ?? ''" placeholder="https://example.com/hosts" @update:value="(value) => updateProfile('hosts_url', value)" /></label>
        <label>并发探测数<NInputNumber :value="profile.concurrent" :min="1" :max="256" @update:value="(value) => updateProfile('concurrent', value ?? 32)" /></label>
        <label>TCP 超时（ms）<NInputNumber :value="profile.tcp_timeout_ms" :min="100" :max="10000" :step="100" @update:value="(value) => updateProfile('tcp_timeout_ms', value ?? 1000)" /></label>
        <label v-if="activeKind === 'github'">TLS 超时（ms）<NInputNumber :value="profile.tls_timeout_ms" :min="100" :max="10000" :step="100" @update:value="(value) => updateProfile('tls_timeout_ms', value ?? 2500)" /></label>
        <label>最大延迟（ms）<NInputNumber :value="profile.max_latency_ms" :min="10" :max="5000" :step="10" @update:value="(value) => updateProfile('max_latency_ms', value ?? 300)" /></label>
        <label>发布/导出 IP 数<NInputNumber :value="profile.top_n" :min="1" :max="32" @update:value="(value) => updateProfile('top_n', value ?? 4)" /></label>
        <label v-if="activeKind === 'cloudflare'">下载测速数量<NInputNumber :value="profile.download_count" :min="0" :max="64" @update:value="(value) => updateProfile('download_count', value ?? 8)" /></label>
        <label class="ip-switch"><NSwitch :value="profile.apply" @update:value="(value) => updateProfile('apply', value)" /> 测速完成后自动写入 mosdns 配置（black_hole）</label>
      </div>
    </NCard>

    <NCard v-if="selectedRun" size="small" class="ip-result-card">
      <template #header>
        <div class="ip-result-header">
          <div><span class="muted">#{{ selectedRun.id }}</span> {{ selectedRun.kind === 'cloudflare' ? 'Cloudflare' : 'GitHub' }} 测速
            <NTag size="small" :type="statusTagType(selectedRun.status)">{{ selectedRun.status }}</NTag>
          </div>
          <div class="inline-controls">
            <NButton size="small" type="primary" :loading="applying" :disabled="selectedRun.status !== 'succeeded'" @click="applyRun">应用 black_hole 规则</NButton>
            <NButton size="small" :disabled="!activeApplied" @click="clearApplied">清除已应用</NButton>
            <NButton size="small" :disabled="selectedRun.status !== 'succeeded'" @click="exportRun('hosts')">导出 hosts</NButton>
            <NButton size="small" :disabled="selectedRun.status !== 'succeeded'" @click="exportRun('csv')">导出 CSV</NButton>
            <NButton size="small" :disabled="selectedRun.status !== 'succeeded'" @click="exportRun('json')">导出 JSON</NButton>
          </div>
        </div>
      </template>
      <div class="ip-run-summary">
        <span v-if="activeApplied">已应用运行 #{{ activeApplied.run_id }}（{{ formatTime(activeApplied.applied_at_ms) }}）</span>
        <span>进度：{{ selectedRun.probed }}/{{ selectedRun.total }}（可用 {{ selectedRun.succeeded }}）</span>
        <span>开始：{{ formatTime(selectedRun.started_at_ms) }}</span>
        <span>结束：{{ formatTime(selectedRun.finished_at_ms) }}</span>
      </div>
      <NProgress v-if="selectedRun.status === 'running'" :percentage="progressPercent(selectedRun)" :show-indicator="false" processing />
      <NAlert v-if="selectedRun.error" type="warning" class="form-alert">{{ selectedRun.error }}</NAlert>
      <div class="table-wrap">
        <table>
          <thead><tr><th>#</th><th v-if="selectedRun.kind === 'github'">域名</th><th>IP</th><th>族</th><th>延迟</th><th>丢包</th><th v-if="selectedRun.kind === 'cloudflare'">下载</th><th>TLS</th><th>错误</th></tr></thead>
          <tbody>
            <tr v-for="item in selectedRun.results ?? []" :key="`${item.rank}-${item.ip}`">
              <td>{{ item.rank }}</td>
              <td v-if="selectedRun.kind === 'github'" class="mono">{{ item.domain || '-' }}</td>
              <td class="mono">{{ item.ip }}</td>
              <td>IPv{{ item.family }}</td>
              <td>{{ item.latency_ms.toFixed(1) }} ms</td>
              <td>{{ (item.loss * 100).toFixed(0) }}%</td>
              <td v-if="selectedRun.kind === 'cloudflare'">{{ item.download_mbps ? `${item.download_mbps.toFixed(2)} Mbps` : '-' }}</td>
              <td>{{ item.tls_ok ? '✓' : '-' }}</td>
              <td class="ip-error-cell">{{ item.error || '' }}</td>
            </tr>
            <tr v-if="!(selectedRun.results ?? []).length"><td colspan="9" class="empty-cell">暂无结果</td></tr>
          </tbody>
        </table>
      </div>
    </NCard>

    <NCard size="small" :title="`测速历史（${kindMeta[activeKind].label}）`" class="ip-history-card">
      <div class="table-wrap">
        <table>
          <thead><tr><th>#</th><th>类型</th><th>状态</th><th>进度</th><th>可用</th><th>开始</th><th>结束</th><th></th></tr></thead>
          <tbody>
            <tr v-for="run in filteredRuns" :key="run.id">
              <td>{{ run.id }}</td>
              <td>{{ run.kind === 'cloudflare' ? 'Cloudflare' : 'GitHub' }}</td>
              <td><NTag size="small" :type="statusTagType(run.status)">{{ run.status }}</NTag></td>
              <td>{{ run.probed }}/{{ run.total }}</td>
              <td>{{ run.succeeded }}</td>
              <td>{{ formatTime(run.started_at_ms) }}</td>
              <td>{{ formatTime(run.finished_at_ms) }}</td>
              <td><NButton size="tiny" @click="selectRun(run)">查看</NButton></td>
            </tr>
            <tr v-if="!filteredRuns.length"><td colspan="8" class="empty-cell">该类型暂无测速记录</td></tr>
          </tbody>
        </table>
      </div>
    </NCard>
  </section>
</template>
