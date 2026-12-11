<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { NButton } from 'naive-ui'
import { api } from '@/lib/api'
import { notify } from '@/lib/notify'
import { confirmAction } from '@/lib/dialog'

const status = ref<Awaited<ReturnType<typeof api.systemStatus>> | null>(null)
const loading = ref(false)
function bytes(value: number) { return value < 1024 * 1024 ? `${value} B` : `${(value / 1024 / 1024).toFixed(1)} MiB` }
async function load() {
  loading.value = true
  try {
    status.value = await api.systemStatus()
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '无法读取系统状态')
  } finally {
    loading.value = false
  }
}
async function flush() {
  if (!await confirmAction('将清空本地和远程 DNS 缓存，后续查询需要重新解析。', { title: '清空 DNS 缓存', positiveText: '确认清空', danger: true })) return
  loading.value = true
  try {
    await api.flushCaches()
    notify.success('本地和远程缓存已请求清空')
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '清空缓存失败')
  } finally {
    loading.value = false
  }
}
onMounted(load)
</script>

<template>
  <section class="page">
    <header class="page-heading">
      <div><p class="eyebrow">运行维护</p><h1>系统状态</h1></div>
      <div class="inline-controls"><NButton @click="load" :loading="loading">刷新</NButton><NButton type="warning" @click="flush" :loading="loading">清空缓存</NButton></div>
    </header>
    <div v-if="status" class="summary-grid">
      <section><h2>Controller</h2><dl class="status-list"><dt>版本</dt><dd>{{ status.controller.version }}</dd><dt>数据库</dt><dd>{{ bytes(status.database.bytes) }}</dd><dt>WAL</dt><dd>{{ bytes(status.database.wal_bytes) }}</dd><dt>Ingest 队列</dt><dd>{{ status.ingest_queue_depth }}</dd></dl></section>
      <section><h2>mosdns</h2><dl v-if="status.mosdns" class="status-list"><dt>状态</dt><dd>{{ status.mosdns.state }}</dd><dt>规则版本</dt><dd>{{ status.mosdns.snapshot_version }}</dd><dt>校验和</dt><dd class="mono">{{ status.mosdns.checksum }}</dd></dl><p v-else class="muted">{{ status.mosdns_error || '运行时状态未知' }}</p></section>
      <section><h2>维护记录</h2><dl class="status-list"><dt>最近 ingest</dt><dd>{{ status.last_successful_ingest_at || '-' }}</dd><dt>最近清理</dt><dd>{{ status.last_retention_at || '-' }}</dd></dl></section>
    </div>
  </section>
</template>
