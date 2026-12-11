<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { NAlert, NButton, NInput, NInputNumber, NModal, NSelect, NSwitch } from 'naive-ui'
import { Download, Plus, Upload } from '@lucide/vue'
import { api, type ApiError, type GeodataCategory, type Rule, type RuleInput, type RuleSubscription, type RuleSubscriptionInput, type UpstreamGroup } from '@/lib/api'
import { notify } from '@/lib/notify'
import { confirmAction } from '@/lib/dialog'

const rules = ref<Rule[]>([])
const subscriptions = ref<RuleSubscription[]>([])
const groups = ref<UpstreamGroup[]>([])
const registryVersion = ref(0)
const defaultGroupID = ref('')
const active = ref('block')
const ruleView = ref<'manual' | 'subscription'>('manual')
const loading = ref(false)
const showEditor = ref(false)
const showSourceEditor = ref(false)
const editingSubscription = ref<RuleSubscription | null>(null)
const showBindingEditor = ref(false)
const editing = ref<Rule | null>(null)
const bindingTarget = ref<RuleSubscription | null>(null)
const uploadInput = ref<HTMLInputElement | null>(null)
const ruleImportInput = ref<HTMLInputElement | null>(null)
const uploadFiles = ref<File[]>([])
const draft = reactive({ category: 'access', action: 'block', upstream_group_id: '', match_type: 'domain', pattern: '', priority: 100, source: 'manual', comment: '', enabled: true, ipv4_text: '', ipv6_text: '', ttl: 300 })
type SubscriptionFormat = 'text' | 'dat'
const router = useRouter()
const sourceDraft = reactive<{ name: string; url: string; urls: string[]; dat_codes: string[]; refresh_minutes: number; upstream_group_id: string; priority: number; format: SubscriptionFormat }>({ name: '', url: '', urls: [], dat_codes: [], refresh_minutes: 1440, upstream_group_id: '', priority: 100, format: 'text' })
const geoCodes = ref<GeodataCategory[]>([])
const geoCodesOptions = computed(() => geoCodes.value.map((item) => ({ label: `${item.code}（${item.count.toLocaleString()} 条）`, value: item.code })))
const subscriptionFormatOptions = computed(() => selected.value.category === 'route'
  ? [{ label: '文本域名列表（每行一个）', value: 'text' }, { label: 'V2Ray geosite.dat（本地数据库）', value: 'dat' }]
  : [{ label: '文本/广告过滤规则（每行一个或 hosts/Adblock）', value: 'text' }])
async function ensureGeoCodes() {
  try { const result = await api.geodataCategories(); geoCodes.value = result.geosite ?? [] }
  catch (error) { notify.error(error instanceof Error ? error.message : '无法读取 GeoSet 数据库分类') }
}
function goGeoData() { void router.push('/geodata') }
const adSourcePresets = [
  { label: 'anti-ad easylist（Adblock 规则）', value: 'https://anti-ad.net/easylist.txt' },
  { label: 'anti-ad domains（纯域名）', value: 'https://anti-ad.net/domains.txt' },
  { label: 'StevenBlack hosts（hosts 规则）', value: 'https://raw.githubusercontent.com/StevenBlack/hosts/master/hosts' },
  { label: 'AdGuard DNS filter（Adblock 规则）', value: 'https://adguardteam.github.io/AdGuardSDNSFilter/Filters/filter.txt' },
  { label: '217heidai adblockfilters（Adblock 规则）', value: 'https://raw.githubusercontent.com/217heidai/adblockfilters/main/rules/adblockfilters.txt' },
]
const isAdBlacklist = computed(() => selected.value.category === 'access' && selected.value.action === 'block')
const routeUsedPriorities = computed(() => {
  const used = new Map<number, string>()
  for (const rule of rules.value) {
    if (rule.category === 'route' && rule.action === 'upstream') used.set(rule.priority, `规则 ${rule.pattern}`)
  }
  for (const source of subscriptions.value) {
    if (source.category === 'route' && source.action === 'upstream' && source.binding) used.set(source.binding.priority, `订阅源 ${source.name}`)
  }
  return used
})
function nextRoutePriority(excludeRuleID = 0, excludeSubID = 0): number {
  const used = new Set<number>()
  for (const rule of rules.value) {
    if (rule.category === 'route' && rule.action === 'upstream' && rule.id !== excludeRuleID) used.add(rule.priority)
  }
  for (const source of subscriptions.value) {
    if (source.category === 'route' && source.action === 'upstream' && source.binding && source.id !== excludeSubID) used.add(source.binding.priority)
  }
  for (let value = 0; value <= 1000; value++) {
    if (!used.has(value)) return value
  }
  return 1000
}
function routePriorityConflict(priority: number, excludeRuleID = 0, excludeSubID = 0): string {
  const used = new Map<number, string>()
  for (const rule of rules.value) {
    if (rule.category === 'route' && rule.action === 'upstream' && rule.id !== excludeRuleID) used.set(rule.priority, `规则 ${rule.pattern}`)
  }
  for (const source of subscriptions.value) {
    if (source.category === 'route' && source.action === 'upstream' && source.binding && source.id !== excludeSubID) used.set(source.binding.priority, `订阅源 ${source.name}`)
  }
  return used.get(priority) ?? ''
}
const bindingDraft = reactive({ upstream_group_id: '', priority: 100 })
const editMode = computed(() => editingSubscription.value !== null)
const editManaged = computed(() => editingSubscription.value?.managed_dataset === 'geosite')
const editUpload = computed(() => editingSubscription.value?.kind === 'upload' && !editManaged.value)
const tabs = [
  { key: 'allow', label: '白名单', category: 'access', action: 'allow', description: '作为黑名单的放行例外，适合处理订阅误拦截；未命中黑名单时不会改变正常解析结果。' },
  { key: 'block', label: '黑名单', category: 'access', action: 'block', description: '拦截匹配域名并返回 NXDOMAIN。规则在缓存前生效，新增拦截无需等待已有缓存过期。' },
  { key: 'route', label: '路由规则', category: 'route', action: 'upstream', description: '将匹配域名交给指定上游组。手工路由优先于订阅源绑定；优先级/执行顺序数值越小越先执行，等同配置文件中的规则顺序。' },
	{ key: 'answer', label: '自定义解析', category: 'answer', action: 'static', description: '直接返回自定义 IPv4/IPv6 地址；黑名单仍优先，未配置的地址族返回空应答。' },
  { key: 'no_log', label: '不记录', category: 'logging', action: 'no_log', description: '匹配域名仍会正常解析，但不会写入查询日志，也不会进入基于查询日志生成的统计。' },
]
const selected = computed(() => tabs.find((tab) => tab.key === active.value) ?? tabs[1]!)
const visibleRules = computed(() => rules.value.filter((rule) => rule.category === selected.value.category && (!selected.value.action || rule.action === selected.value.action)))
const visibleSubscriptions = computed(() => subscriptions.value.filter((source) => source.category === selected.value.category && (!selected.value.action || source.action === selected.value.action)))
const supportsSubscriptions = computed(() => selected.value.category === 'access' || selected.value.category === 'route')
const draftPatterns = computed(() => draft.pattern.split(/\r?\n/).map((pattern) => pattern.trim()).filter(Boolean))
const enabledGroupOptions = computed(() => groups.value.filter((group) => group.enabled).map((group) => ({ label: `${group.name} (${group.id})`, value: group.id })))

function matchesTab(category: string, action: string, rule: { category: string; action: string }) { return rule.category === category && (!action || rule.action === action) }
function tabRuleCount(category: string, action: string) { return rules.value.filter((rule) => matchesTab(category, action, rule)).length + subscriptions.value.filter((source) => matchesTab(category, action, source)).reduce((sum, source) => sum + source.rule_count, 0) }
function formatTime(value: number) { return value ? new Date(value).toLocaleString() : '-' }
function groupName(id: string) { const group = groups.value.find((item) => item.id === id); return group ? `${group.name} (${group.id})` : id }
function selectTab(key: string) { active.value = key; ruleView.value = 'manual' }
function preferredGroupID() { return groups.value.some((group) => group.enabled && group.id === defaultGroupID.value) ? defaultGroupID.value : enabledGroupOptions.value[0]?.value ?? '' }
function resetDraft() { Object.assign(draft, { category: selected.value.category, action: selected.value.category === 'route' ? 'upstream' : selected.value.action, upstream_group_id: selected.value.category === 'route' ? preferredGroupID() : '', match_type: 'domain', pattern: '', priority: selected.value.category === 'route' ? nextRoutePriority() : 100, source: 'manual', comment: '', enabled: true, ipv4_text: '', ipv6_text: '', ttl: 300 }); editing.value = null }
function openCreate() { resetDraft(); showEditor.value = true }
function openEdit(rule: Rule) {
  resetDraft()
  editing.value = rule
  Object.assign(draft, {
    category: rule.category,
    action: rule.action,
    upstream_group_id: rule.upstream_group_id ?? '',
    match_type: rule.match_type,
    pattern: rule.pattern,
    priority: rule.priority,
    source: rule.source,
    comment: rule.comment,
    enabled: rule.enabled,
    ipv4_text: (rule.ipv4_addresses ?? []).join('\n'),
    ipv6_text: (rule.ipv6_addresses ?? []).join('\n'),
    ttl: rule.ttl ?? 300,
  })
  showEditor.value = true
}
// 按类别构造请求体：ttl/地址字段只对 answer 规则有效，避免把草稿里的默认值泄漏给其它类别。
function rulePayload(pattern: string, priority = draft.priority): RuleInput {
  const category = selected.value.category
  return {
    category,
    action: selected.value.action,
    match_type: draft.match_type,
    pattern,
    priority,
    source: draft.source || 'manual',
    comment: draft.comment,
    enabled: draft.enabled,
    ...(category === 'route' ? { upstream_group_id: draft.upstream_group_id, expected_upstream_registry_version: registryVersion.value } : {}),
    ...(category === 'answer' ? { ipv4_addresses: addresses(draft.ipv4_text), ipv6_addresses: addresses(draft.ipv6_text), ttl: draft.ttl } : {}),
  }
}
function addresses(value: string) { return value.split(/\s+/).map((item) => item.trim()).filter(Boolean) }
async function openSources() { editingSubscription.value = null; Object.assign(sourceDraft, { name: '', url: '', urls: [], dat_codes: [], refresh_minutes: 1440, upstream_group_id: preferredGroupID(), priority: selected.value.category === 'route' ? nextRoutePriority() : 100, format: 'text' }); uploadFiles.value = []; showSourceEditor.value = true; if (selected.value.category === 'route') await ensureGeoCodes() }
async function openEditSubscription(source: RuleSubscription) { editingSubscription.value = source; Object.assign(sourceDraft, { name: source.name, url: source.kind === 'url' ? source.source_url : '', urls: source.kind === 'url' ? [source.source_url] : [], dat_codes: source.dat_code ? source.dat_code.split(/[,\s;]+/).filter(Boolean) : [], refresh_minutes: Math.max(15, Math.round(source.refresh_interval_seconds / 60)), upstream_group_id: source.binding?.upstream_group_id ?? preferredGroupID(), priority: source.binding?.priority ?? nextRoutePriority(0, source.id), format: (source.format as SubscriptionFormat) || 'text' }); uploadFiles.value = []; showSourceEditor.value = true; if (source.category === 'route') await ensureGeoCodes() }
function openBinding(source: RuleSubscription) { bindingTarget.value = source; Object.assign(bindingDraft, { upstream_group_id: source.binding?.upstream_group_id ?? preferredGroupID(), priority: source.binding?.priority ?? nextRoutePriority(0, source.id) }); showBindingEditor.value = true }
function chooseFiles() { uploadInput.value?.click() }
function selectFiles(event: Event) { uploadFiles.value = Array.from((event.target as HTMLInputElement).files ?? []) }

function exportRules() {
  const items: RuleInput[] = visibleRules.value.map((rule) => ({
    category: rule.category, action: rule.action, upstream_group_id: rule.upstream_group_id,
    match_type: rule.match_type, pattern: rule.pattern, priority: rule.priority,
    source: rule.source, comment: rule.comment, enabled: rule.enabled,
    ...(rule.category === 'answer' ? { ipv4_addresses: rule.ipv4_addresses ?? [], ipv6_addresses: rule.ipv6_addresses ?? [], ttl: rule.ttl ?? 300 } : {}),
  }))
  const payload = { format: 'managed-dns-rules', version: 1, category: selected.value.category, action: selected.value.action, exported_at: new Date().toISOString(), rules: items }
  const blob = new Blob([`${JSON.stringify(payload, null, 2)}\n`], { type: 'application/json' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url; link.download = `managed-dns-${selected.value.key}-${new Date().toISOString().slice(0, 10)}.json`; link.click()
  URL.revokeObjectURL(url)
  notify.success(`已导出 ${items.length} 条${selected.value.label}手工规则`)
}
function chooseRuleImport() { ruleImportInput.value?.click() }
function importRuleInput(value: unknown): RuleInput {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('规则条目必须是 JSON 对象')
  const item = value as Partial<Rule>
  if (item.category !== selected.value.category || item.action !== selected.value.action) throw new Error(`文件包含不属于“${selected.value.label}”的规则`)
  if (typeof item.pattern !== 'string' || !item.pattern.trim()) throw new Error('规则缺少有效域名')
  if (!['domain', 'full', 'regexp'].includes(item.match_type ?? '')) throw new Error(`规则 ${item.pattern} 的匹配类型无效`)
  if (typeof item.priority !== 'number' || !Number.isInteger(item.priority) || item.priority < 0 || item.priority > 1000) throw new Error(`规则 ${item.pattern} 的优先级无效`)
  if (selected.value.category === 'route' && (typeof item.upstream_group_id !== 'string' || !item.upstream_group_id)) throw new Error(`路由规则 ${item.pattern} 缺少上游组`)
  return {
    category: selected.value.category, action: selected.value.action, upstream_group_id: item.upstream_group_id,
    match_type: item.match_type!, pattern: item.pattern, priority: item.priority,
    source: typeof item.source === 'string' && item.source ? item.source : 'import', comment: typeof item.comment === 'string' ? item.comment : '', enabled: item.enabled !== false,
    ...(selected.value.category === 'answer' ? { ipv4_addresses: item.ipv4_addresses ?? [], ipv6_addresses: item.ipv6_addresses ?? [], ttl: item.ttl ?? 300 } : {}),
    ...(selected.value.category === 'route' ? { expected_upstream_registry_version: registryVersion.value } : {}),
  }
}
async function importRuleFile(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  loading.value = true
  try {
    if (file.size > 10 * 1024 * 1024) throw new Error('导入文件不能超过 10 MB')
    const decoded: unknown = JSON.parse(await file.text())
    const rawRules = Array.isArray(decoded) ? decoded : decoded && typeof decoded === 'object' ? (decoded as { rules?: unknown }).rules : undefined
    if (!Array.isArray(rawRules) || !rawRules.length) throw new Error('导入文件中没有规则')
    if (rawRules.length > 200000) throw new Error('导入规则不能超过 200,000 条')
    const entries = rawRules.map(importRuleInput)
    const seen = new Set<string>()
    for (const rule of entries) {
      const normalizedPattern = rule.match_type === 'regexp' ? rule.pattern.trim() : rule.pattern.trim().toLowerCase().replace(/\.$/, '')
      const key = `${rule.match_type}\u0000${normalizedPattern}`
      if (seen.has(key)) throw new Error(`导入文件包含重复规则：${rule.pattern}`)
      seen.add(key)
      if (visibleRules.value.some((current) => current.match_type === rule.match_type && (rule.match_type === 'regexp' ? current.pattern.trim() : current.pattern.toLowerCase().replace(/\.$/, '')) === normalizedPattern)) throw new Error(`规则已存在：${rule.pattern}`)
    }
    if (!await confirmAction(`将向“${selected.value.label}”追加导入 ${entries.length} 条手工规则，并立即发布新版本。`, { title: '确认导入规则', positiveText: '导入并发布' })) return
    const preview = await api.previewRuleImport(entries)
    const published = await api.importRules(preview.rules)
    notify.success(`已导入 ${entries.length} 条规则并发布版本 ${published.version}`)
    await load()
  } catch (error) { notify.error(error instanceof Error ? error.message : '导入规则失败') } finally { loading.value = false }
}

async function load() {
  loading.value = true
  try {
    const [ruleResult, sourceResult, registry] = await Promise.all([api.rules(), api.ruleSubscriptions(), api.upstreamGroups()])
    rules.value = ruleResult.items ?? []; subscriptions.value = sourceResult.items ?? []; groups.value = registry.groups ?? []; registryVersion.value = registry.version; defaultGroupID.value = registry.default_group_id
  } catch (e) { notify.error(e instanceof Error ? e.message : '无法加载规则') } finally { loading.value = false }
}
async function save() {
  loading.value = true
  try {
    const patterns = draftPatterns.value
    if (!patterns.length) throw new Error('请至少填写一个域名')
    if (selected.value.category === 'route' && !draft.upstream_group_id) throw new Error('请选择上游组')
    if (selected.value.category === 'route') {
      const excludeRuleID = editing.value?.id ?? 0
      const conflict = routePriorityConflict(draft.priority, excludeRuleID)
      if (conflict) throw new Error(`执行顺序 ${draft.priority} 已被${conflict}使用，请使用唯一值`)
      if (patterns.length > 1) {
        const used = new Set<number>()
        for (const rule of rules.value) if (rule.category === 'route' && rule.id !== excludeRuleID) used.add(rule.priority)
        for (const source of subscriptions.value) if (source.category === 'route' && source.binding) used.add(source.binding.priority)
        for (let index = 0; index < patterns.length; index++) {
          const priority = draft.priority + index
          if (priority > 1000 || used.has(priority)) throw new Error(`批量路由规则需要连续且唯一的执行顺序；从 ${draft.priority} 开始的第 ${index + 1} 个顺序已被占用`)
        }
      }
    }
    if (selected.value.category === 'answer' && !addresses(draft.ipv4_text).length && !addresses(draft.ipv6_text).length) throw new Error('请至少填写一个 IPv4 或 IPv6 地址')
    if (editing.value) {
      if (patterns.length !== 1) throw new Error('编辑规则时只能填写一个域名')
      const published = await api.updateRule(editing.value.id, { ...rulePayload(patterns[0]!), updated_at_ms: editing.value.updated_at_ms })
      notify.success(`已发布版本 ${published.version}`)
    } else {
      const entries = patterns.map((pattern, index) => rulePayload(pattern, selected.value.category === 'route' ? draft.priority + index : draft.priority))
      const published = entries.length === 1 ? await api.createRule(entries[0]!) : await api.importRules((await api.previewRuleImport(entries)).rules)
      notify.success(`已发布版本 ${published.version}`)
    }
    showEditor.value = false; await load()
  } catch (e) { if ((e as ApiError).status === 409) { const editingID = editing.value?.id; await load(); if (editingID) editing.value = rules.value.find((rule) => rule.id === editingID) ?? null } notify.error(e instanceof Error ? e.message : '发布失败，已保留编辑内容') } finally { loading.value = false }
}
async function remove(rule: Rule) { if (!await confirmAction(`删除规则 ${rule.pattern} 后将立即发布新版本。`, { title: '删除规则', positiveText: '删除并发布', danger: true })) return; loading.value = true; try { const published = await api.deleteRule(rule.id); notify.success(`已发布版本 ${published.version}`); await load() } catch (e) { notify.error(e instanceof Error ? e.message : '删除失败') } finally { loading.value = false } }
async function switchRule(rule: Rule, enabled: boolean) { try { const { id, ...input } = rule; const published = await api.updateRule(id, { ...input, enabled, ...(rule.category === 'route' ? { expected_upstream_registry_version: registryVersion.value } : {}) }); notify.success(`已发布版本 ${published.version}`); await load() } catch (e) { if ((e as ApiError).status === 409) await load(); notify.error(e instanceof Error ? e.message : '更新失败') } }
async function saveEditedSubscription(source: RuleSubscription) {
  const name = sourceDraft.name.trim()
  if (!name) { notify.error('请输入订阅名称（最多 128 个字符）'); return }
  if ([...name].length > 128) { notify.error('订阅名称不能超过 128 个字符'); return }
  if (selected.value.category === 'route' && !sourceDraft.upstream_group_id) { notify.error('请选择上游组'); return }
  if (selected.value.category === 'route') {
    const conflict = routePriorityConflict(sourceDraft.priority, 0, source.id)
    if (conflict) { notify.error(`执行顺序 ${sourceDraft.priority} 已被${conflict}使用，请使用唯一值`); return }
  }
  const routeBinding = selected.value.category === 'route' ? { upstream_group_id: sourceDraft.upstream_group_id, priority: sourceDraft.priority, expected_upstream_registry_version: registryVersion.value } : {}
  loading.value = true
  try {
    let result: { subscription: RuleSubscription; version: { version: number } }
    if (source.managed_dataset === 'geosite') {
      if (!sourceDraft.dat_codes.length) { notify.error('请至少选择一个 GeoSet 分类'); return }
      result = await api.editRuleSubscription(source.id, { name, codes: sourceDraft.dat_codes, refresh_interval_seconds: sourceDraft.refresh_minutes * 60, ...routeBinding })
    } else if (source.kind === 'upload') {
      const file = uploadFiles.value[0]
      if (file && !file.name.toLowerCase().endsWith('.txt')) { notify.error('文本订阅必须选择 .txt 文件'); return }
      if (file) {
        result = await api.editRuleSubscriptionUpload(source.id, { name, refresh_interval_seconds: sourceDraft.refresh_minutes * 60, ...routeBinding }, file)
      } else {
        result = await api.editRuleSubscription(source.id, { name, refresh_interval_seconds: sourceDraft.refresh_minutes * 60, ...routeBinding })
      }
    } else {
      const url = sourceDraft.url.trim()
      if (!url) { notify.error('请输入订阅地址'); return }
      result = await api.editRuleSubscription(source.id, { name, source_url: url, refresh_interval_seconds: sourceDraft.refresh_minutes * 60, ...routeBinding })
    }
    notify.success(`已修改订阅源，版本 ${result.version.version}`)
    showSourceEditor.value = false
    editingSubscription.value = null
    await load()
  } catch (error) {
    if ((error as ApiError).status === 409) await load()
    notify.error(error instanceof Error ? error.message : '修改订阅源失败')
  } finally {
    loading.value = false
  }
}

async function createSource() {
  if (editingSubscription.value) { await saveEditedSubscription(editingSubscription.value); return }
  const format = sourceDraft.format
  if (selected.value.category === 'route' && format === 'dat') {
    const name = sourceDraft.name.trim()
    if (!name) { notify.error('请输入订阅名称（最多 128 个字符）'); return }
    if ([...name].length > 128) { notify.error('订阅名称不能超过 128 个字符'); return }
    if (!sourceDraft.dat_codes.length) { notify.error('请选择至少一个 GeoSet 分类；如果列表为空，请先到「数据库更新」页更新 GeoSet 数据库'); return }
    if (!sourceDraft.upstream_group_id) { notify.error('请选择上游组'); return }
    const conflict = routePriorityConflict(sourceDraft.priority)
    if (conflict) { notify.error(`执行顺序 ${sourceDraft.priority} 已被${conflict}使用，请使用唯一值`); return }
    loading.value = true
    try {
      const result = await api.createLocalRuleSubscription({
        name,
        codes: sourceDraft.dat_codes,
        upstream_group_id: sourceDraft.upstream_group_id,
        priority: sourceDraft.priority,
        expected_upstream_registry_version: registryVersion.value,
        refresh_interval_seconds: sourceDraft.refresh_minutes * 60,
        enabled: true,
      })
      notify.success(`已添加 GeoSet 订阅源，版本 ${result.version.version}`)
      showSourceEditor.value = false
      await load()
    } catch (error) {
      if ((error as ApiError).status === 409) await load()
      notify.error(error instanceof Error ? error.message : '添加 GeoSet 订阅源失败')
    } finally {
      loading.value = false
    }
    return
  }
  if (format === 'dat') { notify.error('V2Ray geosite.dat 仅支持路由规则订阅'); return }
  const adMode = isAdBlacklist.value
  const urls = (adMode ? sourceDraft.urls : [sourceDraft.url]).map((value) => value.trim()).filter(Boolean)
  const file = uploadFiles.value[0]
  if (file && urls.length) { notify.error('一次只能添加 URL 或文件订阅源'); return }
  if (!urls.length && !file) { notify.error(adMode ? '请选择或输入至少一个广告过滤源地址' : '请输入订阅地址或选择 TXT 文件'); return }
  if (file && !file.name.toLowerCase().endsWith('.txt')) { notify.error('文本订阅必须选择 .txt 文件'); return }
  if (selected.value.category === 'route') {
    const conflict = routePriorityConflict(sourceDraft.priority)
    if (conflict) { notify.error(`执行顺序 ${sourceDraft.priority} 已被${conflict}使用，请使用唯一值`); return }
  }
  loading.value = true
  try {
    const routeBinding = selected.value.category === 'route' ? { upstream_group_id: sourceDraft.upstream_group_id, priority: sourceDraft.priority, expected_upstream_registry_version: registryVersion.value } : {}
    const base: Omit<RuleSubscriptionInput, 'source_url'> = { category: selected.value.category, action: selected.value.category === 'route' ? 'upstream' : selected.value.action, name: '', format: 'text', refresh_interval_seconds: sourceDraft.refresh_minutes * 60, enabled: true, ...routeBinding }
    if (file) {
      const result = await api.uploadRuleSubscription({ ...base, name: file.name }, file)
      notify.success(`已添加订阅源，版本 ${result.version.version}`)
    } else if (adMode && urls.length > 1) {
      let lastVersion = 0
      for (const url of urls) {
        const result = await api.createRuleSubscription({ ...base, name: url, source_url: url })
        lastVersion = result.version.version
      }
      notify.success(`已添加 ${urls.length} 个广告过滤订阅源，最后版本 ${lastVersion}`)
    } else {
      const result = await api.createRuleSubscription({ ...base, name: urls[0]!, source_url: urls[0]! })
      notify.success(`已添加订阅源，版本 ${result.version.version}`)
    }
    showSourceEditor.value = false
    await load()
  } catch (e) { if ((e as ApiError).status === 409) await load(); notify.error(e instanceof Error ? e.message : '添加订阅源失败') } finally { loading.value = false }
}
async function updateBinding() { if (!bindingTarget.value) return; const conflict = routePriorityConflict(bindingDraft.priority, 0, bindingTarget.value.id); if (conflict) { notify.error(`执行顺序 ${bindingDraft.priority} 已被${conflict}使用，请使用唯一值`); return }; loading.value = true; try { const result = await api.updateRuleSubscriptionBinding(bindingTarget.value.id, { ...bindingDraft, expected_upstream_registry_version: registryVersion.value }); if (result.version.version) notify.success(`已发布版本 ${result.version.version}`); showBindingEditor.value = false; await load() } catch (e) { if ((e as ApiError).status === 409) await load(); notify.error(e instanceof Error ? e.message : '绑定更新失败') } finally { loading.value = false } }
async function refreshSource(id: number) { loading.value = true; try { const result = await api.refreshRuleSubscription(id); notify.success(result.version ? `已更新并发布版本 ${result.version.version}` : '订阅内容未变化'); await load() } catch (e) { notify.error(e instanceof Error ? e.message : '刷新订阅失败') } finally { loading.value = false } }
async function switchSource(id: number, enabled: boolean) { try { const result = await api.updateRuleSubscription(id, enabled); if (result.version.version) notify.success(`已发布版本 ${result.version.version}`); await load() } catch (e) { notify.error(e instanceof Error ? e.message : '更新订阅失败') } }
async function removeSource(source: RuleSubscription) { if (!await confirmAction(`删除订阅源 ${source.name} 后，其规则将从运行时移除并发布新版本。`, { title: '删除订阅源', positiveText: '删除并发布', danger: true })) return; loading.value = true; try { const version = await api.deleteRuleSubscription(source.id); notify.success(`已发布版本 ${version.version}`); await load() } catch (e) { notify.error(e instanceof Error ? e.message : '删除订阅失败') } finally { loading.value = false } }
onMounted(load)
</script>

<template>
  <section class="page">
    <header class="page-heading"><div><p class="eyebrow">动态策略</p><h1>规则管理</h1></div></header>`r`n    <NAlert type="info" class="form-alert" :show-icon="true">优先级只在同一匹配维度内比较：白名单/黑名单共享访问类别，自定义解析、不记录、路由各自独立；只有路由规则与路由订阅源需要共享唯一「执行顺序」。四类规则由 dynamic_rule_engine 同时匹配并按固定流程执行（block → 自定义解析 → 地址族/转发 → 日志标记），因此不需要跨类别全局唯一；Cloudflare/GitHub 优选 IP 属于 forward_routes 的 ip_set/black_hole hook，也不参与此优先级。</NAlert>
    <nav class="rule-tabs"><button v-for="tab in tabs" :key="tab.key" :class="{ active: active === tab.key }" @click="selectTab(tab.key)">{{ tab.label }} <small>{{ tabRuleCount(tab.category, tab.action).toLocaleString() }}</small></button></nav>
    <NAlert v-if="selected.category === 'route'" type="info" class="form-alert" :show-icon="true">
      当前没有命中任何路由规则或订阅源的域名，统一使用默认上游组 <strong>{{ groupName(defaultGroupID) }}</strong>。命中手工路由规则优先于订阅源；两者共用同一「执行顺序」，数值越小越先执行且必须唯一。缓存按上游组隔离，切换路由组不会复用其他组的缓存。
    </NAlert>
    <div class="rule-context" :class="{ 'description-only': !supportsSubscriptions }"><p class="rule-description">{{ selected.description }}</p><nav v-if="supportsSubscriptions" class="rule-view-tabs" aria-label="规则来源"><button :class="{ active: ruleView === 'manual' }" @click="ruleView = 'manual'">手工规则 <small>{{ visibleRules.length }}</small></button><button :class="{ active: ruleView === 'subscription' }" @click="ruleView = 'subscription'">订阅源 <small>{{ visibleSubscriptions.length }}</small></button></nav></div>
    <section v-if="!supportsSubscriptions || ruleView === 'manual'" class="manual-rules">
      <header class="rule-section-heading"><div><p class="eyebrow">{{ selected.label }}</p><h2>手工规则</h2></div><div class="manual-rule-actions"><input ref="ruleImportInput" type="file" accept=".json,application/json" hidden @change="importRuleFile" /><NButton size="small" title="导入当前类型的 JSON 手工规则" :disabled="loading" aria-label="导入规则" @click="chooseRuleImport"><template #icon><Upload /></template></NButton><NButton size="small" title="导出当前类型的全部手工规则" :disabled="loading" aria-label="导出规则" @click="exportRules"><template #icon><Download /></template></NButton><NButton size="small" type="primary" @click="openCreate"><template #icon><Plus /></template>添加规则</NButton></div></header>
      <div class="table-wrap"><table><thead><tr><th>ID</th><th>域名</th><th v-if="selected.category === 'route'">上游组</th><th v-if="selected.category === 'answer'">IPv4</th><th v-if="selected.category === 'answer'">IPv6</th><th v-if="selected.category === 'answer'">TTL</th><th>匹配</th><th>优先级</th><th>备注</th><th>启用</th><th></th></tr></thead><tbody><tr v-for="rule in visibleRules" :key="rule.id"><td>{{ rule.id }}</td><td class="mono">{{ rule.pattern }}</td><td v-if="selected.category === 'route'">{{ groupName(rule.upstream_group_id ?? '') }}</td><td v-if="selected.category === 'answer'" class="mono address-list">{{ rule.ipv4_addresses?.join(', ') || '-' }}</td><td v-if="selected.category === 'answer'" class="mono address-list">{{ rule.ipv6_addresses?.join(', ') || '-' }}</td><td v-if="selected.category === 'answer'">{{ rule.ttl }} s</td><td>{{ rule.match_type }}</td><td>{{ rule.priority }}</td><td>{{ rule.comment || '-' }}</td><td><NSwitch :value="rule.enabled" @update:value="switchRule(rule, $event)" /></td><td class="actions"><NButton size="small" @click="openEdit(rule)">编辑</NButton><NButton size="small" type="error" secondary @click="remove(rule)">删除</NButton></td></tr><tr v-if="!loading && !visibleRules.length"><td :colspan="selected.category === 'route' ? 8 : selected.category === 'answer' ? 10 : 7" class="empty-cell">暂无手工规则</td></tr></tbody></table></div>
    </section>
    <section v-else class="subscription-sources">
      <header class="rule-section-heading"><div><p class="eyebrow">{{ selected.label }}</p><h2>订阅源</h2></div><NButton size="small" type="primary" @click="openSources">添加订阅源</NButton></header>
      <div class="table-wrap"><table><thead><tr><th>ID / 名称</th><th>来源</th><th>规则数</th><th v-if="selected.category === 'route'">上游组</th><th v-if="selected.category === 'route'">执行顺序</th><th>最后成功</th><th>状态</th><th>启用</th><th></th></tr></thead><tbody><tr v-for="source in visibleSubscriptions" :key="source.id"><td><span class="mono">#{{ source.id }}</span> {{ source.name }}</td><td class="mono source-url" :title="source.source_url">{{ source.managed_dataset === 'geosite' ? `GeoSet 数据库 (${source.dat_code})` : source.kind === 'url' ? source.source_url : `本地 ${source.format === 'dat' ? 'DAT' : 'TXT'}` }}<span v-if="source.format === 'dat'" class="source-format">DAT{{ source.dat_code ? `(${source.dat_code})` : '' }}</span></td><td>{{ source.rule_count.toLocaleString() }}</td><td v-if="selected.category === 'route'">{{ groupName(source.binding?.upstream_group_id ?? '') }}</td><td v-if="selected.category === 'route'">{{ source.binding?.priority ?? '-' }}</td><td>{{ formatTime(source.last_success_at_ms) }}</td><td><span :class="{ 'source-error': source.last_error }">{{ source.last_error || '正常' }}</span></td><td><NSwitch :value="source.enabled" @update:value="switchSource(source.id, $event)" /></td><td class="actions"><NButton size="small" @click="openEditSubscription(source)">修改</NButton><NButton v-if="source.kind === 'url'" size="small" @click="refreshSource(source.id)">刷新</NButton><NButton size="small" type="error" secondary @click="removeSource(source)">删除</NButton></td></tr><tr v-if="!visibleSubscriptions.length"><td :colspan="selected.category === 'route' ? 9 : 7" class="empty-cell">暂无订阅源</td></tr></tbody></table></div>
    </section>
    <NModal v-model:show="showEditor" preset="card" :title="editing ? '编辑规则' : '新增规则'" class="rule-modal"><div class="form-grid rule-form"><label class="rule-domain-field">域名<NInput v-model:value="draft.pattern" :type="editing ? 'text' : 'textarea'" :autosize="editing ? false : { minRows: 5, maxRows: 12 }" placeholder="example.com&#10;example.net" /></label><label v-if="selected.category === 'route'">上游组<NSelect v-model:value="draft.upstream_group_id" :options="enabledGroupOptions" /></label><label v-if="selected.category === 'answer'" class="answer-address-field">IPv4 地址<NInput v-model:value="draft.ipv4_text" type="textarea" :autosize="{ minRows: 3, maxRows: 8 }" placeholder="192.0.2.10&#10;192.0.2.11" /></label><label v-if="selected.category === 'answer'" class="answer-address-field">IPv6 地址<NInput v-model:value="draft.ipv6_text" type="textarea" :autosize="{ minRows: 3, maxRows: 8 }" placeholder="2001:db8::10" /></label><label v-if="selected.category === 'answer'">TTL（秒）<NInputNumber v-model:value="draft.ttl" :min="1" :max="86400" /></label><label>匹配类型<NSelect v-model:value="draft.match_type" :options="[{ label: '域名后缀', value: 'domain' }, { label: '精确域名', value: 'full' }, { label: '正则表达式', value: 'regexp' }]" /></label><label>执行顺序（越小越先执行，必须唯一）<NInputNumber v-model:value="draft.priority" :min="0" :max="1000" /><p class="field-hint">路由规则与订阅源共用同一执行顺序，不能重复。</p></label><label>备注<NInput v-model:value="draft.comment" maxlength="500" /></label></div><small v-if="!editing && draftPatterns.length > 1" class="bulk-rule-count">将创建 {{ draftPatterns.length }} 条规则</small><div class="modal-actions"><NButton @click="showEditor = false">取消</NButton><NButton type="primary" :loading="loading" @click="save">保存并发布</NButton></div></NModal>
    <NModal v-model:show="showSourceEditor" preset="card" :title="`${editMode ? '修改' : '添加'}${selected.label}订阅源`" class="rule-modal"><div class="form-grid"><label>订阅格式<NSelect v-if="!editMode" v-model:value="sourceDraft.format" :options="subscriptionFormatOptions" /><NInput v-else :value="editManaged ? 'V2Ray geosite.dat（本地数据库）' : editUpload ? '本地文本文件' : '文本域名列表'" disabled /></label><label v-if="editMode || sourceDraft.format === 'dat'">订阅名称（最多 128 个字符）<NInput v-model:value="sourceDraft.name" :maxlength="128" show-count placeholder="例如：国外网站分流" /></label><template v-if="editManaged || (!editMode && sourceDraft.format === 'dat')"><label class="rule-domain-field">GeoSet 分类（来自已更新数据库，可多选）<NSelect v-model:value="sourceDraft.dat_codes" multiple filterable :options="geoCodesOptions" placeholder="选择分类；列表来自本地 geosite.dat" /></label><NAlert v-if="!geoCodes.length" type="warning" class="form-alert" :show-icon="true">GeoSet 数据库尚未更新或没有可用分类。<NButton text type="primary" @click="goGeoData">去更新数据库</NButton></NAlert></template><template v-else-if="editUpload"><label class="rule-domain-field">本地文件内容<NInput :value="uploadFiles.length ? uploadFiles[0]?.name : '未选择新文件则保留原内容'" disabled /><div class="source-upload"><NButton @click="chooseFiles">选择新 TXT（可选）</NButton></div></label></template><label v-else-if="editMode" class="rule-domain-field">订阅地址<NInput v-model:value="sourceDraft.url" placeholder="https://example.com/rules.txt" /></label><label v-else-if="isAdBlacklist" class="rule-domain-field">广告过滤源（可多选，也可输入自定义地址）<NSelect v-model:value="sourceDraft.urls" multiple filterable tag :options="adSourcePresets" placeholder="选择或输入多个过滤源 URL" /></label><label v-else class="rule-domain-field">订阅地址<NInput v-model:value="sourceDraft.url" placeholder="https://example.com/rules.txt" /></label><label>刷新间隔（分钟）<NInputNumber v-model:value="sourceDraft.refresh_minutes" :min="15" :max="43200" :step="15" /></label><label v-if="selected.category === 'route'">上游组<NSelect v-model:value="sourceDraft.upstream_group_id" :options="enabledGroupOptions" /></label><label v-if="selected.category === 'route'">执行顺序（越小越先执行，必须唯一）<NInputNumber v-model:value="sourceDraft.priority" :min="0" :max="1000" /></label></div><input v-if="!editManaged && !isAdBlacklist && (!editMode || editUpload)" ref="uploadInput" type="file" accept=".txt,text/plain" hidden @change="selectFiles" /><div v-if="!editManaged && !isAdBlacklist && !editMode" class="source-upload"><NButton @click="chooseFiles">选择 TXT</NButton><span class="muted">{{ uploadFiles.length ? uploadFiles[0]?.name : '未选择文件' }}</span></div><div class="modal-actions"><NButton @click="showSourceEditor = false">取消</NButton><NButton type="primary" :loading="loading" @click="createSource">{{ editMode ? '保存修改' : '添加并发布' }}</NButton></div></NModal>
  </section>
</template>
