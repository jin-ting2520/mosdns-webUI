<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { NButton, NSpin } from 'naive-ui'
import { api, type DashboardSummary, type LatencyPoint } from '@/lib/api'
import { formatLatencyMs } from '@/lib/format'
import { notify } from '@/lib/notify'

type StatItem = { value: string | number; query_count: number }

const loading = ref(true)
const summary = ref<DashboardSummary>({ query_count: 0, last_hour_query_count: 0, recent_qps: 0, average_latency_us: 0, p95_latency_us: 0, p95_sample_count: 0, max_latency_us: 0, error_count: 0, processing_error_count: 0, success_count: 0, negative_answer_count: 0, policy_block_count: 0, cache_hit_count: 0 })
const domains = ref<StatItem[]>([])
const blockedDomains = ref<StatItem[]>([])
const clients = ref<StatItem[]>([])
const latency = ref<LatencyPoint[]>([])
let refreshTimer: ReturnType<typeof setInterval> | undefined

const averageLatency = computed(() => formatLatencyMs(summary.value.average_latency_us))
const blockPercent = computed(() => percent(summary.value.policy_block_count))
const cachePercent = computed(() => percent(summary.value.cache_hit_count))
const querySpark = computed(() => sparkPath(latency.value.map((item) => item.query_count)))
const blockSpark = computed(() => sparkPath(latency.value.map((item) => item.policy_block_count ?? 0)))
const cacheSpark = computed(() => sparkPath(latency.value.map((item) => item.cache_hit_count ?? 0)))
const latencySpark = computed(() => sparkPath(latency.value.map((item) => item.average_latency_us / 1000)))

function percent(value: number, total = summary.value.query_count) { return total ? `${((value / total) * 100).toFixed(2)}%` : '0.00%' }
function number(value: number) { return value.toLocaleString() }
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
    const [nextSummary, nextDomains, nextBlocked, nextClients, nextLatency] = await Promise.all([
      api.summary(),
      api.statistic('domains'),
      api.statistic('blocked_domains'),
      api.statistic('clients'),
      api.latency(),
    ])
    summary.value = nextSummary
    domains.value = (nextDomains.items ?? []).slice(0, 10)
    blockedDomains.value = (nextBlocked.items ?? []).slice(0, 10)
    clients.value = (nextClients.items ?? []).slice(0, 10)
    latency.value = nextLatency.items ?? []
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '无法加载运行概览')
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  void load()
  refreshTimer = setInterval(() => { if (!document.hidden) void load() }, 30000)
})
onBeforeUnmount(() => { if (refreshTimer) clearInterval(refreshTimer) })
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
