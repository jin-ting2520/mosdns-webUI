<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import * as echarts from 'echarts'
import { NButton, NSpin } from 'naive-ui'
import { api, type DashboardSummary, type LatencyPoint, type SystemStatus, type UpstreamGroupStat, type UpstreamNodeStat, type UpstreamStats } from '@/lib/api'
import { formatLatencyMs } from '@/lib/format'
import { notify } from '@/lib/notify'

type StatItem = { value: string | number; query_count: number }

const loading = ref(true)
const summary = ref<DashboardSummary>({ query_count: 0, last_hour_query_count: 0, recent_qps: 0, average_latency_us: 0, p95_latency_us: 0, p95_sample_count: 0, max_latency_us: 0, error_count: 0, processing_error_count: 0, success_count: 0, negative_answer_count: 0, policy_block_count: 0, cache_hit_count: 0 })
const domains = ref<StatItem[]>([])
const blockedDomains = ref<StatItem[]>([])
const clients = ref<StatItem[]>([])
const upstreamGroups = ref<StatItem[]>([])
const latency = ref<LatencyPoint[]>([])
const status = ref<SystemStatus | null>(null)
const upstreamStats = ref<UpstreamStats | null>(null)
const trendElement = ref<HTMLElement | null>(null)
const distributionElement = ref<HTMLElement | null>(null)
let trendChart: echarts.ECharts | undefined
let distributionChart: echarts.ECharts | undefined
let refreshTimer: ReturnType<typeof setInterval> | undefined

const averageLatency = computed(() => formatLatencyMs(summary.value.average_latency_us))
const blockPercent = computed(() => percent(summary.value.policy_block_count))
const cachePercent = computed(() => percent(summary.value.cache_hit_count))
const querySpark = computed(() => sparkPath(latency.value.map((item) => item.query_count)))
const blockSpark = computed(() => sparkPath(latency.value.map((item) => item.policy_block_count ?? 0)))
const cacheSpark = computed(() => sparkPath(latency.value.map((item) => item.cache_hit_count ?? 0)))
const latencySpark = computed(() => sparkPath(latency.value.map((item) => item.average_latency_us / 1000)))
const errorRate = computed(() => percent(summary.value.processing_error_count))
const webuiReady = computed(() => Boolean(status.value))
const mosdnsReady = computed(() => status.value?.mosdns?.state === 'ready')
type UpstreamDisplayNode = UpstreamNodeStat & { group_id?: string }
type UpstreamDisplayGroup = Omit<UpstreamGroupStat, 'upstreams'> & { upstreams: UpstreamDisplayNode[]; removed?: boolean }
const upstreamDisplayGroups = computed<UpstreamDisplayGroup[]>(() => {
  const groups: UpstreamDisplayGroup[] = (upstreamStats.value?.groups ?? []).map((group) => ({ ...group }))
  const removed = upstreamStats.value?.unconfigured ?? []
  if (removed.length) {
    groups.push({
      id: '__removed__',
      name: '历史 / 已移除配置的上游',
      enabled: false,
      mode: '',
      configured: false,
      in_flight: 0,
      limit: 0,
      query_count: removed.reduce((sum, node) => sum + node.query_count, 0),
      query_share: removed.reduce((sum, node) => sum + node.query_share, 0),
      upstreams: removed.map((node) => ({ ...node })),
      removed: true,
    })
  }
  return groups
})
const upstreamNodeCount = computed(() => upstreamDisplayGroups.value.reduce((sum, group) => sum + group.upstreams.length, 0))

function percent(value: number, total = summary.value.query_count) { return total ? `${((value / total) * 100).toFixed(2)}%` : '0.00%' }
function number(value: number) { return value.toLocaleString() }
function memory(bytes?: number) { return bytes && bytes > 0 ? `${(bytes / 1024 / 1024).toFixed(1)} MiB` : '-' }
function chartLabel(timestamp: number) { return new Date(timestamp).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }) }
function upstreamModeLabel(mode: string) { return ({ race: '竞速', weighted: '加权', failover: '主备' } as Record<string, string>)[mode] ?? mode }
function upstreamStatusLabel(node: UpstreamNodeStat) {
  switch (node.status) {
    case 'healthy': return '正常'
    case 'unhealthy': return '异常'
    case 'disabled': return '已禁用'
    case 'removed': return '已移除'
    case 'idle': return node.query_count > 0 ? '空闲' : '无流量'
    default: return '未知'
  }
}
function percentShare(value: number) { return `${(Math.max(0, value) * 100).toFixed(1)}%` }
function shareWidth(value: number) { return `${Math.max(0, Math.min(100, value * 100)).toFixed(1)}%` }
function upstreamLastSeen(timestamp: number) {
  if (!timestamp) return '-'
  const delta = Math.max(0, Date.now() - timestamp)
  if (delta < 60_000) return '刚刚'
  if (delta < 3_600_000) return `${Math.floor(delta / 60_000)} 分钟前`
  if (delta < 86_400_000) return `${Math.floor(delta / 3_600_000)} 小时前`
  return new Date(timestamp).toLocaleString()
}
function renderCharts() {
  if (!trendElement.value || !distributionElement.value) return
  trendChart ??= echarts.init(trendElement.value)
  distributionChart ??= echarts.init(distributionElement.value)
  const labels = latency.value.map((item) => chartLabel(item.hour_start_ms))
  trendChart.setOption({
    animationDuration: 250,
    color: ['#4f6fad', '#e7793c'],
    grid: { top: 30, right: 18, bottom: 30, left: 46 },
    tooltip: { trigger: 'axis' },
    legend: { data: ['查询数', '平均延迟'], left: 'center', top: 0, textStyle: { fontSize: 12 } },
    xAxis: { type: 'category', data: labels, axisTick: { show: false }, axisLabel: { color: '#718084', fontSize: 11 } },
    yAxis: [{ type: 'value', name: '请求', minInterval: 1, splitLine: { lineStyle: { color: '#edf1f1' } }, axisLabel: { color: '#718084' } }, { type: 'value', name: 'ms', splitLine: { show: false }, axisLabel: { color: '#718084' } }],
    series: [
      { name: '查询数', type: 'bar', data: latency.value.map((item) => item.query_count), barMaxWidth: 18, itemStyle: { color: '#8aa6dd', borderRadius: [3, 3, 0, 0] } },
      { name: '平均延迟', type: 'line', yAxisIndex: 1, data: latency.value.map((item) => Number((item.average_latency_us / 1000).toFixed(2))), smooth: true, symbol: 'none', lineStyle: { width: 2, color: '#e7793c' } },
    ],
  }, true)
  distributionChart.setOption({
    animationDuration: 250,
    color: ['#4f6fad', '#1f9d55', '#e7793c', '#d15252', '#7c8db5'],
    tooltip: { trigger: 'item', formatter: '{b}: {c} ({d}%)' },
    legend: { bottom: 0, icon: 'circle', textStyle: { fontSize: 12 } },
    series: [{ type: 'pie', radius: ['48%', '72%'], center: ['50%', '45%'], label: { show: false }, data: upstreamGroups.value.map((item) => ({ name: String(item.value), value: item.query_count })) }],
  }, true)
}
function resizeCharts() { trendChart?.resize(); distributionChart?.resize() }
function formatValue(value: string | number) { return typeof value === 'number' ? value.toLocaleString() : String(value) }
function maxCount(items: StatItem[]) { return items.reduce((max, item) => Math.max(max, item.query_count), 1) }
function barWidth(item: StatItem, items: StatItem[]) { return `${Math.max(3, (item.query_count / maxCount(items)) * 100)}%` }
function sparkPath(values: number[]) {
  if (!values.length) return ''
  const max = Math.max(...values, 1)
  const width = 240
  const height = 46
  return values.map((value, index) => {
    const x = values.length === 1 ? 0 : (index / (values.length - 1)) * width
    const y = height - (value / max) * (height - 6) - 3
    return `${index === 0 ? 'M' : 'L'}${x.toFixed(1)},${y.toFixed(1)}`
  }).join(' ')
}

async function load() {
  try {
    const [nextSummary, nextDomains, nextBlocked, nextClients, nextUpstreamGroups, nextLatency, nextStatus, nextUpstreamStats] = await Promise.all([
      api.summary(),
      api.statistic('domains'),
      api.statistic('blocked_domains'),
      api.statistic('clients'),
      api.statistic('upstream_groups'),
      api.latency(),
      api.systemStatus(),
      api.upstreamStats().catch(() => null),
    ])
    summary.value = nextSummary
    domains.value = (nextDomains.items ?? []).slice(0, 10)
    blockedDomains.value = (nextBlocked.items ?? []).slice(0, 10)
    clients.value = (nextClients.items ?? []).slice(0, 10)
    upstreamGroups.value = nextUpstreamGroups.items ?? []
    latency.value = nextLatency.items ?? []
    status.value = nextStatus
    upstreamStats.value = nextUpstreamStats
    await nextTick()
    renderCharts()
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '无法加载运行概览')
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  window.addEventListener('resize', resizeCharts)
  void load()
  refreshTimer = setInterval(() => { if (!document.hidden) void load() }, 30000)
})
onBeforeUnmount(() => {
  window.removeEventListener('resize', resizeCharts)
  if (refreshTimer) clearInterval(refreshTimer)
  trendChart?.dispose()
  distributionChart?.dispose()
})
</script>

<template>
  <section class="page">
    <header class="page-heading">
      <div><p class="eyebrow">运行概览</p><h1>MosDNS - 统计数据</h1></div>
      <NButton :loading="loading" @click="load">刷新</NButton>
    </header>

    <NSpin :show="loading">
      <div class="overview-cards">
        <article class="overview-card query-card">
          <div class="overview-card-head"><span>DNS 查询总数</span><span class="overview-badge green">● 实时 {{ summary.recent_qps.toFixed(1) }} QPS</span></div>
          <strong class="overview-value">{{ number(summary.query_count) }}</strong>
          <svg class="overview-spark" viewBox="0 0 240 46" preserveAspectRatio="none"><path :d="querySpark" fill="none" stroke="#4f6fad" stroke-width="2" /></svg>
          <p class="overview-foot">平均处理：{{ averageLatency }}</p>
        </article>

        <article class="overview-card block-card">
          <div class="overview-card-head"><span>拦截总数</span><span class="overview-badge red">{{ blockPercent }}</span></div>
          <strong class="overview-value red-text">{{ number(summary.policy_block_count) }}</strong>
          <svg class="overview-spark" viewBox="0 0 240 46" preserveAspectRatio="none"><path :d="blockSpark" fill="none" stroke="#d15252" stroke-width="2" /></svg>
          <p class="overview-foot">黑名单/广告过滤命中</p>
        </article>

        <article class="overview-card cache-card">
          <div class="overview-card-head"><span>缓存命中</span><span class="overview-badge green">{{ cachePercent }}</span></div>
          <strong class="overview-value green-text">{{ number(summary.cache_hit_count) }}</strong>
          <svg class="overview-spark" viewBox="0 0 240 46" preserveAspectRatio="none"><path :d="cacheSpark" fill="none" stroke="#1f9d55" stroke-width="2" /></svg>
          <p class="overview-foot">命中率：{{ cachePercent }}</p>
        </article>

        <article class="overview-card latency-card">
          <div class="overview-card-head"><span>平均延迟</span><span class="overview-badge blue">平均</span></div>
          <strong class="overview-value blue-text">{{ averageLatency }}</strong>
          <svg class="overview-spark" viewBox="0 0 240 46" preserveAspectRatio="none"><path :d="latencySpark" fill="none" stroke="#4f6fad" stroke-width="2" /></svg>
          <p class="overview-foot">24 小时单次查询平均耗时</p>
        </article>
      </div>

      <div class="overview-health">
        <article class="overview-health-card">
          <div class="overview-health-head"><span class="health-dot" :class="webuiReady ? 'healthy' : 'unhealthy'" /><span>WebUI 状态</span></div>
          <strong>{{ webuiReady ? '运行中' : '状态未知' }}</strong>
          <small>{{ status?.controller.version || '版本未知' }}</small>
        </article>
        <article class="overview-health-card">
          <div class="overview-health-head"><span class="health-dot" :class="mosdnsReady ? 'healthy' : 'unhealthy'" /><span>mosdns 状态</span></div>
          <strong>{{ status?.mosdns?.state ?? status?.mosdns_error ?? '未知' }}</strong>
          <small>规则版本 {{ status?.mosdns?.snapshot_version ?? '-' }}</small>
        </article>
        <article class="overview-health-card">
          <div class="overview-health-head"><span>内存占用</span></div>
          <strong>{{ memory(status?.controller_memory_rss_bytes) }} / {{ memory(status?.mosdns?.memory_rss_bytes) }}</strong>
          <small>WebUI / mosdns · 数据库 {{ memory(status?.database.bytes) }}</small>
        </article>
        <article class="overview-health-card">
          <div class="overview-health-head"><span>错误率</span><span class="overview-badge red">{{ errorRate }}</span></div>
          <strong>{{ number(summary.processing_error_count) }}</strong>
          <small>处理错误次数 · 负向应答不计错误</small>
        </article>
      </div>

      <div class="overview-charts">
        <section class="overview-chart-card wide">
          <header><h2>查询与延迟趋势</h2><span>最近 24 小时 · 按小时聚合</span></header>
          <div ref="trendElement" class="overview-chart-canvas" />
        </section>
        <section class="overview-chart-card">
          <header><h2>路由分布</h2><span>最近 24 小时上游组查询占比</span></header>
          <div ref="distributionElement" class="overview-chart-canvas" />
        </section>
      </div>

      <section class="overview-upstreams">
        <header class="overview-upstreams-head">
          <div>
            <h2>上游 DNS 状态</h2>
            <p>最近 {{ upstreamStats?.window_hours ?? 24 }} 小时实际转发 {{ number(upstreamStats?.total_forwarded ?? 0) }} 次（不含缓存命中）· 每 30 秒更新</p>
          </div>
          <span class="overview-count-badge blue">{{ upstreamNodeCount }} 个节点</span>
        </header>
        <p class="overview-upstream-legend">
          健康状态按最近 1 小时实际转发结果判断：错误率 ≥ 50% 或全部失败为「异常」；无近期查询为「空闲」，24 小时无查询为「无流量」；上游组未启用为「已禁用」。错误仅统计处理错误（如 SERVFAIL/REFUSED），负向应答不计为错误；平均延时为单次查询耗时。
        </p>
        <NAlert v-if="upstreamStats?.registry_error" type="warning" :show-icon="false" class="form-alert">
          上游注册表暂时不可用，以下仅按最近查询日志统计展示。
        </NAlert>
        <p v-if="!upstreamDisplayGroups.length" class="empty-cell">暂无上游 DNS 统计数据</p>
        <div v-for="group in upstreamDisplayGroups" :key="group.id" class="upstream-group-card" :class="{ 'upstream-group-disabled': !group.enabled }">
          <header class="upstream-group-head">
            <div class="upstream-group-title">
              <strong>{{ group.name }}</strong>
              <span class="mono">{{ group.id }}</span>
              <span v-if="group.mode" class="upstream-group-meta">
                {{ upstreamModeLabel(group.mode) }}
                <template v-if="group.limit"> · 在途 {{ group.in_flight }} / {{ group.limit }}</template>
                <template v-else> · 在途 {{ group.in_flight }}</template>
              </span>
              <span v-if="group.removed" class="upstream-group-meta">配置中已不存在</span>
              <span v-else-if="!group.configured" class="upstream-group-meta">仅日志统计</span>
              <span v-else-if="!group.enabled" class="overview-badge red">已禁用</span>
            </div>
            <div class="upstream-group-total">
              <span>{{ number(group.query_count) }} 次</span>
              <span class="overview-badge blue">占比 {{ percentShare(group.query_share) }}</span>
            </div>
          </header>
          <div class="table-wrap">
            <table class="upstream-table">
              <thead>
                <tr><th>健康状态</th><th>上游 DNS</th><th>查询数</th><th>查询占比</th><th>平均延时</th><th>错误 / 错误率</th><th>最近成功</th></tr>
              </thead>
              <tbody>
                <tr v-for="node in group.upstreams" :key="node.tag">
                  <td>
                    <span class="upstream-status" :class="`upstream-status-${node.status}`">
                      <i class="health-dot" :class="node.status === 'healthy' ? 'healthy' : node.status === 'unhealthy' ? 'unhealthy' : ''" />{{ upstreamStatusLabel(node) }}
                    </span>
                  </td>
                  <td>
                    <div class="upstream-name mono">{{ node.tag }}</div>
                    <div class="upstream-addr mono">{{ node.addr || '—' }}</div>
                    <div class="upstream-config">优先级 {{ node.priority }} · 权重 {{ node.weight }} · 超时 {{ node.timeout_ms }} ms<template v-if="node.enable_pipeline"> · 管线复用</template><template v-if="node.enable_http3"> · HTTP/3</template></div>
                  </td>
                  <td>{{ number(node.query_count) }}</td>
                  <td>
                    <div class="upstream-share">
                      <span class="overview-bar"><i :style="{ width: shareWidth(node.query_share) }" /></span>
                      <span>{{ percentShare(node.query_share) }}</span>
                    </div>
                  </td>
                  <td>
                    {{ node.query_count ? formatLatencyMs(node.avg_latency_us) : '-' }}
                    <small v-if="node.query_count" class="upstream-sub">峰值 {{ formatLatencyMs(node.max_latency_us) }}</small>
                  </td>
                  <td>
                    <span :class="{ 'upstream-error-text': node.error_count > 0 }">{{ number(node.error_count) }}</span>
                    <small class="upstream-sub">{{ node.query_count ? percentShare(node.error_rate) : '-' }}</small>
                  </td>
                  <td>
                    <span :title="node.error_count ? `最近错误：${upstreamLastSeen(node.last_error_at_ms)}` : '无错误记录'">{{ upstreamLastSeen(node.last_success_at_ms) }}</span>
                    <small v-if="node.last_seen_at_ms" class="upstream-sub">最近请求 {{ upstreamLastSeen(node.last_seen_at_ms) }}</small>
                    <small v-if="node.error_count" class="upstream-sub">最近错误 {{ upstreamLastSeen(node.last_error_at_ms) }}</small>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <div class="overview-tables">
        <article class="overview-table-card">
          <header><h2>查询域名 <span class="muted">(Top 10)</span></h2><span class="overview-count-badge blue">{{ domains.length }}</span></header>
          <div v-for="(item, index) in domains" :key="`domain-${item.value}`" class="overview-row">
            <span class="overview-rank">{{ index + 1 }}</span>
            <span class="overview-name" :title="String(item.value)">{{ item.value }}</span>
            <span class="overview-bar"><i :style="{ width: barWidth(item, domains) }" /></span>
            <span class="overview-num">{{ number(item.query_count) }}</span>
          </div>
          <p v-if="!domains.length" class="empty-cell">暂无查询数据</p>
        </article>

        <article class="overview-table-card">
          <header><h2>拦截域名 <span class="muted">(Top 10)</span></h2><span class="overview-count-badge red">{{ blockedDomains.length }}</span></header>
          <div v-for="(item, index) in blockedDomains" :key="`blocked-${item.value}`" class="overview-row blocked-row">
            <span class="overview-rank">{{ index + 1 }}</span>
            <span class="overview-name" :title="String(item.value)">{{ item.value }}</span>
            <span class="overview-bar red"><i :style="{ width: barWidth(item, blockedDomains) }" /></span>
            <span class="overview-num">{{ number(item.query_count) }}</span>
          </div>
          <p v-if="!blockedDomains.length" class="empty-cell">暂无拦截数据</p>
        </article>

        <article class="overview-table-card">
          <header><h2>活跃客户端 <span class="muted">(Top 10)</span></h2><span class="overview-count-badge green">{{ clients.length }}</span></header>
          <div v-for="(item, index) in clients" :key="`client-${item.value}`" class="overview-row client-row">
            <span class="overview-rank">{{ index + 1 }}</span>
            <span class="overview-name" :title="formatValue(item.value)">{{ item.value }}</span>
            <span class="overview-bar green"><i :style="{ width: barWidth(item, clients) }" /></span>
            <span class="overview-num">{{ number(item.query_count) }}</span>
          </div>
          <p v-if="!clients.length" class="empty-cell">暂无客户端数据</p>
        </article>
      </div>
    </NSpin>
  </section>
</template>
