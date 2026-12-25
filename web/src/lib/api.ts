import { appUrl } from './base'

export interface ApiError extends Error { code?: string; status?: number }
interface Envelope<T> { data: T }

export interface Rule { id: number; category: string; action: string; upstream_group_id?: string; match_type: string; pattern: string; priority: number; source: string; comment: string; enabled: boolean; updated_at_ms: number; ipv4_addresses?: string[]; ipv6_addresses?: string[]; ttl?: number }
export type RuleInput = Omit<Rule, 'id' | 'updated_at_ms'> & { expected_upstream_registry_version?: number }
export type RuleUpdateInput = RuleInput & { updated_at_ms: number }
export interface Version { version: number; checksum: string; status: string; rule_count: number; created_at_ms: number; error_code?: string }
export type QueryResultClass = 'success' | 'negative_answer' | 'policy_block' | 'processing_error'
export interface QueryEvent { id: number; event_id: string; timestamp_unix_ms: number; client_ip: string; device_name: string; protocol: string; qname: string; qtype: number; qclass: number; rcode: number; route: string; route_source: string; upstream_group: string; upstream_tag: string; cache_hit: boolean; snapshot_version: number; access_rule_id: number; route_rule_id: number; answer_rule_id: number; subscription_source_id: number; subscription_binding_id: number; subscription_source_name: string; subscription_categories: string[]; answer_count: number; answer_min_ttl_seconds: number | null; latency_us: number; error_code: string; error_text: string; result_class: QueryResultClass }
export interface AnswerDiagnostics { answer_ips: string[]; answer_records: string[] }
export type QueryParams = Record<string, string | number | boolean | undefined>
export interface Device { id: number; ip: string; mac: string; hostname: string; display_name: string; note: string; source: string; first_seen_at_ms: number; last_seen_at_ms: number; query_count_24h: number }
export interface Upstream { tag: string; addr: string; priority: number; weight: number; timeout_ms: number; enable_pipeline?: boolean; enable_http3?: boolean }
export interface UpstreamProtection { global_max_in_flight: number; default_group_max_in_flight: number; default_group_query_timeout_ms: number; overload_action: 'servfail' | 'refused' | 'drop' }
export interface RuntimeConcurrency { in_flight: number; limit: number }
export interface UpstreamGroupRuntime extends RuntimeConcurrency { id: string; name: string; enabled: boolean }
export interface UpstreamRuntimeStatus { registry_version: number; global: RuntimeConcurrency; groups: UpstreamGroupRuntime[] }
export type UpstreamHealthStatus = 'healthy' | 'unhealthy' | 'idle' | 'disabled' | 'removed'
export interface UpstreamNodeStat {
  tag: string
  addr: string
  priority: number
  weight: number
  timeout_ms: number
  enable_pipeline: boolean
  enable_http3?: boolean
  status: UpstreamHealthStatus
  query_count: number
  query_share: number
  avg_latency_us: number
  max_latency_us: number
  error_count: number
  error_rate: number
  recent_query_count: number
  recent_error_count: number
  last_seen_at_ms: number
  last_success_at_ms: number
  last_error_at_ms: number
}
export interface UpstreamGroupStat {
  id: string
  name: string
  enabled: boolean
  mode: string
  configured: boolean
  in_flight: number
  limit: number
  query_count: number
  query_share: number
  upstreams: UpstreamNodeStat[]
}
export interface UpstreamRemovedStat extends UpstreamNodeStat { group_id: string }
export interface UpstreamStats {
  window_hours: number
  updated_at_ms: number
  total_forwarded: number
  groups: UpstreamGroupStat[]
  unconfigured: UpstreamRemovedStat[]
  registry_error?: string
}
export interface UpstreamGroup { id: string; name: string; enabled: boolean; mode: 'race' | 'weighted' | 'failover'; concurrent: number; max_in_flight?: number | null; query_timeout_ms?: number | null; socks5?: string; bootstrap?: string; bootstrap_version: 46 | 4 | 6; upstreams: Upstream[]; ecs: { mode: 'off' | 'client_subnet' | 'fixed_subnet'; mask4: number; mask6: number; preset4?: string; preset6?: string }; cache: { enabled: boolean; size: number } }
export interface UpstreamRegistry { schema_version: 2; version: number; expected_current_version: number; default_group_id: string; groups: UpstreamGroup[]; cache: { enabled: boolean; lazy_ttl: number; negative: { enabled: boolean; ttl: number } }; protection: UpstreamProtection }
export interface Settings extends UpstreamProtection { cache_enabled: boolean; cache_ttl: number; negative_cache_enabled: boolean; negative_cache_ttl: number; query_retention_days: number; database_max_size_gib: number; address_family_mode: 'dual_stack' | 'prefer_ipv4' | 'prefer_ipv6' | 'ipv4_only' | 'ipv6_only'; default_upstream_group_id: string; upstream_registry_version: number; dns_listen_port: number; dns_redirect_enabled: boolean }
export interface UpstreamGroupWrite { expected_current_version: number; group: UpstreamGroup }
export interface VersionPrecondition { expected_current_version: number }
export interface SubscriptionBinding { id: number; upstream_group_id: string; priority: number }
export interface RuleSubscription { id: number; category: string; action: string; kind: 'url' | 'upload'; format?: 'text' | 'dat'; dat_code?: string; managed_dataset?: string; name: string; source_url: string; refresh_interval_seconds: number; enabled: boolean; rule_count: number; last_checked_at_ms: number; last_success_at_ms: number; last_error: string; created_at_ms: number; updated_at_ms: number; binding?: SubscriptionBinding }
export interface RuleSubscriptionInput { category: string; action: string; name: string; source_url: string; format?: 'text' | 'dat'; dat_code?: string; refresh_interval_seconds: number; enabled: boolean; upstream_group_id?: string; priority?: number; expected_upstream_registry_version?: number }
export interface SubscriptionBindingInput { upstream_group_id: string; priority: number; expected_upstream_registry_version: number }
export interface DashboardSummary { query_count: number; last_hour_query_count: number; recent_qps: number; average_latency_us: number; p95_latency_us: number; p95_sample_count: number; max_latency_us: number; error_count: number; processing_error_count: number; success_count: number; negative_answer_count: number; policy_block_count: number; cache_hit_count: number }
export interface LatencyPoint { hour_start_ms: number; query_count: number; average_latency_us: number; max_latency_us: number; policy_block_count: number; cache_hit_count: number }
export interface SystemStatus { controller: Record<string, string>; controller_memory_rss_bytes: number; database: { bytes: number; wal_bytes: number }; mosdns?: { state: string; snapshot_version: number; checksum: string; memory_rss_bytes: number }; mosdns_error?: string; audit?: { queue_depth: number; queue_capacity: number; dropped_events: number }; audit_error?: string; ingest_queue_depth: number; last_successful_ingest_at?: string; last_retention_at?: string }

// CSRF token 只保留在当前浏览器会话，刷新后仍可继续操作已有服务端 session。
let csrfToken = sessionStorage.getItem('mosdns_csrf') ?? ''
export function setCSRF(token: string) { csrfToken = token; sessionStorage.setItem('mosdns_csrf', token) }
export function clearCSRF() { csrfToken = ''; sessionStorage.removeItem('mosdns_csrf') }
let csrfRefresh: Promise<void> | undefined

export function refreshCSRF() {
  if (!csrfRefresh) {
    csrfRefresh = request<{ csrf_token: string }>('/auth/csrf').then((result) => setCSRF(result.csrf_token)).finally(() => { csrfRefresh = undefined })
  }
  return csrfRefresh
}

async function request<T>(path: string, init: RequestInit = {}, retryCSRF = true): Promise<T> {
  const headers = new Headers(init.headers)
  headers.set('Accept', 'application/json')
  if (init.body && !(init.body instanceof FormData)) headers.set('Content-Type', 'application/json')
  if (csrfToken && !['GET', 'HEAD'].includes(init.method ?? 'GET')) headers.set('X-CSRF-Token', csrfToken)
  const response = await fetch(appUrl(`api/v1${path}`), { ...init, headers, credentials: 'same-origin' })
  const body = await response.json().catch(() => ({})) as { data?: T; error?: { code?: string; message?: string } }
  if (!response.ok) {
    const error = new Error(body.error?.message ?? '请求失败') as ApiError
    error.code = body.error?.code
    error.status = response.status
    if (retryCSRF && response.status === 403 && error.code === 'FORBIDDEN' && !['GET', 'HEAD'].includes(init.method ?? 'GET')) {
      await refreshCSRF()
      return request<T>(path, init, false)
    }
    throw error
  }
  return body.data as T
}

export interface SchemaField { name: string; yaml: string; type: string; kind?: string; fields?: SchemaField[]; items?: SchemaField; additional_properties?: SchemaField; enum?: string[] }
export interface PluginSchema { type: string; fields: SchemaField[] }
export interface MosdnsConfigSchema { top_level: SchemaField[]; plugin_types: PluginSchema[] }
export interface MosdnsConfigStatus { generation: number; plugin_count: number; server_count: number; config_file: string; config_sha256?: string; config_readable: boolean; last_reload_duration_ms?: number; last_reload_generation?: number; last_reload_error?: string }
export interface MosdnsConfigFile { config_file: string; config_sha256: string; content: string }
export interface MosdnsConfigVersion { id: number; config_sha256: string; status: 'active' | 'superseded' | 'failed'; created_by?: number; created_at_ms: number; applied_at_ms?: number; error_message?: string }
export interface MosdnsConfigSnapshot { status: MosdnsConfigStatus; current: MosdnsConfigFile; active_version?: MosdnsConfigVersion }
export interface MosdnsConfigValidation { valid: boolean; plugin_count: number; warnings: string[]; config_sha256: string; server_config_count: number }
export interface MosdnsConfigReload { applied: boolean; generation: number; plugin_count: number; config_file: string; config_sha256: string; duration_ms: number }
export interface MosdnsConfigApplyResult { version: MosdnsConfigVersion; validation: MosdnsConfigValidation; reload: MosdnsConfigReload }

export interface IPPrefKindConfig {
  enabled: boolean; interval_seconds: number; domains: string[]; cidr_urls?: string[]; doh_endpoints?: string[]; hosts_url?: string;
  port: number; concurrent: number; attempts: number; tcp_timeout_ms: number; tls_timeout_ms: number; download_timeout_ms: number;
  test_url?: string; test_host?: string; test_path?: string; download_bytes: number; download_count: number; top_n: number; max_latency_ms: number; ttl: number; priority: number; apply: boolean
}
export interface IPPrefConfig { cloudflare: IPPrefKindConfig; github: IPPrefKindConfig }
export interface IPPrefResult { rank: number; domain?: string; ip: string; family: number; latency_ms: number; loss: number; download_mbps?: number; tls_ok: boolean; error?: string }
export interface IPPrefRun { id: number; kind: 'cloudflare' | 'github'; status: 'running' | 'succeeded' | 'failed'; started_at_ms: number; finished_at_ms?: number; total: number; probed: number; succeeded: number; error?: string; config: IPPrefKindConfig; results?: IPPrefResult[] }
export interface IPPrefApplyOutcome { kind: string; applied: boolean; config_version: number; config_sha256: string; reload_ms: number; plugin_count: number; rule_count: number; message?: string }
export interface IPPrefAppliedState { run_id: number; applied_at_ms: number }

export interface GeodataCategory { code: string; count: number }
export interface GeodataDatasetStatus { name: string; source_url: string; content_sha256: string; size_bytes: number; updated_at_ms: number; categories: GeodataCategory[]; error?: string }
export interface GeodataSettings { enabled: boolean; update_hour: number; geoip_type: 'full' | 'lite'; github_proxy: string; geosite_url: string; geoip_url: string; refresh_ad_sources: boolean }
export interface GeodataStatus { settings: GeodataSettings; datasets: Record<string, GeodataDatasetStatus>; updating: boolean; progress?: string; last_error?: string }
export interface SubscriptionEditInput { name: string; source_url?: string; codes?: string[]; refresh_interval_seconds?: number; enabled?: boolean; upstream_group_id?: string; priority?: number; expected_upstream_registry_version?: number }
export interface LocalSubscriptionInput { name?: string; codes: string[]; upstream_group_id: string; priority: number; expected_upstream_registry_version: number; refresh_interval_seconds?: number; enabled?: boolean }

export const api = {
  login: (username: string, password: string) => request<{ csrf_token: string }>('/auth/login', { method: 'POST', body: JSON.stringify({ username, password }) }),
  bootstrapStatus: () => request<{ required: boolean }>('/auth/bootstrap'),
  bootstrap: (username: string, password: string) => request<{ csrf_token: string }>('/auth/bootstrap', { method: 'POST', body: JSON.stringify({ username, password }) }),
  me: () => request<{ id: number; username: string }>('/auth/me'),
  csrf: () => refreshCSRF(),
  logout: () => request<{ logged_out: boolean }>('/auth/logout', { method: 'POST' }),
  changePassword: (currentPassword: string, newPassword: string) => request<{ changed: boolean }>('/auth/change-password', { method: 'POST', body: JSON.stringify({ current_password: currentPassword, new_password: newPassword }) }),
  summary: () => request<DashboardSummary>('/stats/summary'),
  statistic: (kind: 'domains' | 'blocked_domains' | 'clients' | 'routes' | 'rcode' | 'upstream_groups') => request<{ items: Array<{ value: string | number; query_count: number }> }>(kind === 'domains' ? '/stats/top-domains' : kind === 'blocked_domains' ? '/stats/top-blocked-domains' : kind === 'clients' ? '/stats/top-clients' : kind === 'upstream_groups' ? '/stats/upstream-groups' : `/stats/${kind}`),
  latency: () => request<{ items: LatencyPoint[] }>('/stats/latency'),
  upstreamRuntimeStatus: () => request<UpstreamRuntimeStatus>('/stats/upstream-runtime'),
  upstreamStats: () => request<UpstreamStats>('/stats/upstreams'),
  queries: (params: QueryParams) => request<{ items: QueryEvent[]; next_cursor?: string }>(`/queries?${new URLSearchParams(Object.entries(params).filter(([, value]) => value !== undefined && value !== '') as Array<[string, string]>).toString()}`),
  answerDiagnostics: (eventID: string) => request<AnswerDiagnostics>(`/queries/${encodeURIComponent(eventID)}/answer-ips`),
  rules: () => request<{ items: Rule[] }>('/rules'),
  createRule: (rule: RuleInput) => request<Version>('/rules', { method: 'POST', body: JSON.stringify(rule) }),
  updateRule: (id: number, rule: RuleUpdateInput) => request<Version>(`/rules/${id}`, { method: 'PATCH', body: JSON.stringify(rule) }),
  deleteRule: (id: number) => request<Version>(`/rules/${id}`, { method: 'DELETE' }),
  previewRuleImport: (rules: RuleInput[]) => request<{ rules: RuleInput[]; count: number }>('/rules/import/preview', { method: 'POST', body: JSON.stringify({ rules }) }),
  importRules: (rules: RuleInput[]) => request<Version>('/rules/import/apply', { method: 'POST', body: JSON.stringify({ rules }) }),
  ruleTest: (qname: string) => request<unknown>('/rules/test', { method: 'POST', body: JSON.stringify({ qname }) }),
  ruleSubscriptions: (category?: string, action?: string) => request<{ items: RuleSubscription[] }>(`/rule-subscriptions?${new URLSearchParams(Object.entries({ category, action }).filter(([, value]) => value) as Array<[string, string]>).toString()}`),
  createRuleSubscription: (input: RuleSubscriptionInput) => request<{ subscription: RuleSubscription; version: Version }>('/rule-subscriptions', { method: 'POST', body: JSON.stringify(input) }),
  uploadRuleSubscription: (input: Omit<RuleSubscriptionInput, 'source_url'>, file: File) => { const body = new FormData(); body.append('category', input.category); body.append('action', input.action); body.append('name', input.name); body.append('format', input.format ?? 'text'); if (input.dat_code) body.append('dat_code', input.dat_code); body.append('refresh_interval_seconds', String(input.refresh_interval_seconds)); body.append('enabled', String(input.enabled)); if (input.upstream_group_id) body.append('upstream_group_id', input.upstream_group_id); if (input.priority !== undefined) body.append('priority', String(input.priority)); if (input.expected_upstream_registry_version !== undefined) body.append('expected_upstream_registry_version', String(input.expected_upstream_registry_version)); body.append('file', file); return request<{ subscription: RuleSubscription; version: Version }>('/rule-subscriptions/upload', { method: 'POST', body }) },
  updateRuleSubscription: (id: number, enabled: boolean) => request<{ subscription: RuleSubscription; version: Version }>(`/rule-subscriptions/${id}`, { method: 'PATCH', body: JSON.stringify({ enabled }) }),
  editRuleSubscription: (id: number, input: SubscriptionEditInput) => request<{ subscription: RuleSubscription; version: Version }>(`/rule-subscriptions/${id}`, { method: 'PUT', body: JSON.stringify(input) }),
  editRuleSubscriptionUpload: (id: number, input: SubscriptionEditInput, file: File) => {
    const body = new FormData()
    body.append('name', input.name)
    if (input.source_url) body.append('source_url', input.source_url)
    if (input.codes?.length) body.append('codes', input.codes.join(','))
    if (input.refresh_interval_seconds) body.append('refresh_interval_seconds', String(input.refresh_interval_seconds))
    if (input.upstream_group_id) body.append('upstream_group_id', input.upstream_group_id)
    if (input.priority !== undefined) body.append('priority', String(input.priority))
    if (input.expected_upstream_registry_version !== undefined) body.append('expected_upstream_registry_version', String(input.expected_upstream_registry_version))
    if (input.enabled !== undefined) body.append('enabled', String(input.enabled))
    body.append('file', file)
    return request<{ subscription: RuleSubscription; version: Version }>(`/rule-subscriptions/${id}`, { method: 'PUT', body })
  },
  updateRuleSubscriptionBinding: (id: number, input: SubscriptionBindingInput) => request<{ subscription: RuleSubscription; version: Version }>(`/rule-subscriptions/${id}/binding`, { method: 'PUT', body: JSON.stringify(input) }),
  refreshRuleSubscription: (id: number) => request<{ subscription: RuleSubscription; version?: Version }>(`/rule-subscriptions/${id}/refresh`, { method: 'POST', body: '{}' }),
  deleteRuleSubscription: (id: number) => request<Version>(`/rule-subscriptions/${id}`, { method: 'DELETE' }),
  versions: () => request<{ items: Version[] }>('/rule-versions'),
  rollback: (version: number, expectedUpstreamRegistryVersion: number) => request<Version>(`/rule-versions/${version}/rollback`, { method: 'POST', body: JSON.stringify({ expected_upstream_registry_version: expectedUpstreamRegistryVersion }) }),
  reconcile: () => request<{ state: string }>('/rule-versions/reconcile', { method: 'POST', body: '{}' }),
  restartMosdns: () => request<{ restarted: boolean; unit: string }>('/system/restart-mosdns', { method: 'POST', body: '{}' }),
  probeUpstreamPipeline: (addr: string) => request<{ supported: boolean; protocol: string; detail: string; rtt_ms?: number }>('/upstreams/probe-pipeline', { method: 'POST', body: JSON.stringify({ addr }) }),
  probeUpstreamHTTP3: (input: { addr: string; bootstrap?: string; bootstrap_version?: number }) => request<{ supported: boolean; protocol: string; detail: string; rtt_ms?: number }>('/upstreams/probe-http3', { method: 'POST', body: JSON.stringify(input) }),
  geodataStatus: () => request<GeodataStatus>('/geodata/status'),
  updateGeodataSettings: (settings: GeodataSettings) => request<GeodataSettings>('/geodata/settings', { method: 'PUT', body: JSON.stringify(settings) }),
  startGeodataUpdate: () => request<{ started: boolean }>('/geodata/update', { method: 'POST', body: '{}' }),
  geodataCategories: () => request<{ geosite: GeodataCategory[]; geoip: GeodataCategory[] }>('/geodata/categories'),
  createLocalRuleSubscription: (input: LocalSubscriptionInput) => request<{ subscription: RuleSubscription; version: Version }>('/rule-subscriptions/local', { method: 'POST', body: JSON.stringify(input) }),
  devices: () => request<{ items: Device[] }>('/devices'),
  updateDevice: (id: number, patch: { display_name?: string; note?: string }) => request<Device>(`/devices/${id}`, { method: 'PATCH', body: JSON.stringify(patch) }),
  systemStatus: () => request<SystemStatus>('/system/status'),
  flushCaches: () => request<{ flushed: boolean }>('/system/cache/flush', { method: 'POST', body: '{}' }),
  upstreamGroups: () => request<UpstreamRegistry>('/upstream-groups'),
  createUpstreamGroup: (input: UpstreamGroupWrite) => request<UpstreamRegistry>('/upstream-groups', { method: 'POST', body: JSON.stringify(input) }),
  updateUpstreamGroup: (input: UpstreamGroupWrite) => request<UpstreamRegistry>(`/upstream-groups/${encodeURIComponent(input.group.id)}`, { method: 'PUT', body: JSON.stringify(input) }),
  deleteUpstreamGroup: (id: string, input: VersionPrecondition) => request<UpstreamRegistry>(`/upstream-groups/${encodeURIComponent(id)}`, { method: 'DELETE', body: JSON.stringify(input) }),
  flushUpstreamGroup: (id: string, input: VersionPrecondition) => request<{ flushed: boolean }>(`/upstream-groups/${encodeURIComponent(id)}/cache/flush`, { method: 'POST', body: JSON.stringify(input) }),
  settings: () => request<Settings>('/settings'),
  updateSettings: (settings: Settings) => request<Settings>('/settings', { method: 'PUT', body: JSON.stringify(settings) }),
  clearQueryHistory: () => request<{ cleared: boolean }>('/settings/query-history/clear', { method: 'POST', body: '{}' }),
  mosdnsConfig: () => request<MosdnsConfigSnapshot>('/mosdns-config'),
  mosdnsConfigSchema: () => request<MosdnsConfigSchema>('/mosdns-config/schema'),
  mosdnsConfigVersions: (limit = 50) => request<{ items: MosdnsConfigVersion[] }>(`/mosdns-config/versions?limit=${limit}`),
  validateMosdnsConfig: (content: string) => request<MosdnsConfigValidation>('/mosdns-config/validate', { method: 'POST', body: JSON.stringify({ content }) }),
  applyMosdnsConfig: (content: string, expectedSHA256?: string) => request<MosdnsConfigApplyResult>('/mosdns-config', { method: 'PUT', body: JSON.stringify({ content, expected_sha256: expectedSHA256 }) }),
  rollbackMosdnsConfig: (id: number) => request<MosdnsConfigApplyResult>(`/mosdns-config/versions/${id}/rollback`, { method: 'POST', body: '{}' }),
  ipPrefConfig: () => request<IPPrefConfig>('/ip-pref/config'),
  updateIPPrefConfig: (config: IPPrefConfig) => request<IPPrefConfig>('/ip-pref/config', { method: 'PUT', body: JSON.stringify(config) }),
  startIPPrefRun: (kind: 'cloudflare' | 'github') => request<IPPrefRun>('/ip-pref/runs', { method: 'POST', body: JSON.stringify({ kind }) }),
  ipPrefRuns: (limit = 20) => request<{ items: IPPrefRun[] }>(`/ip-pref/runs?limit=${limit}`),
  ipPrefRun: (id: number) => request<IPPrefRun>(`/ip-pref/runs/${id}`),
  applyIPPrefRun: (id: number) => request<IPPrefApplyOutcome>(`/ip-pref/runs/${id}/apply`, { method: 'POST', body: '{}' }),
  ipPrefApplied: () => request<Record<string, IPPrefAppliedState>>('/ip-pref/applied'),
  clearIPPrefApplied: (kind: 'cloudflare' | 'github') => request<IPPrefApplyOutcome>(`/ip-pref/applied/${kind}/clear`, { method: 'POST', body: '{}' }),
  async downloadIPPrefExport(id: number, format: 'csv' | 'hosts' | 'json'): Promise<Blob> {
    const response = await fetch(appUrl(`api/v1/ip-pref/runs/${id}/export?format=${format}`), { credentials: 'include' })
    if (!response.ok) {
      let message = `导出失败（HTTP ${response.status}）`
      try { const payload = await response.json() as { error?: { message?: string } }; if (payload.error?.message) message = payload.error.message } catch { /* ignore */ }
      throw new Error(message)
    }
    return response.blob()
  },
}

export function eventStream(params: QueryParams = {}) { const query = new URLSearchParams(Object.entries(params).filter(([, value]) => value !== undefined && value !== '') as Array<[string, string]>); return new EventSource(appUrl(`api/v1/queries/stream?${query.toString()}`), { withCredentials: true }) }
