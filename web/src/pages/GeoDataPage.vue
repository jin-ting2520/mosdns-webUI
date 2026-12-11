<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { NAlert, NButton, NCard, NFormItem, NInput, NInputNumber, NSelect, NSwitch } from 'naive-ui'
import { api, type GeodataSettings, type GeodataStatus } from '@/lib/api'
import { notify } from '@/lib/notify'

const loading = ref(true)
const saving = ref(false)
const updating = ref(false)
const status = ref<GeodataStatus | null>(null)
const settings = ref<GeodataSettings>({ enabled: false, update_hour: 4, geoip_type: 'full', github_proxy: '', geosite_url: '', geoip_url: '', refresh_ad_sources: true })
let pollTimer: ReturnType<typeof setInterval> | undefined
let pollStartedAt = 0
const MAX_POLL_MS = 10 * 60 * 1000

const hourOptions = Array.from({ length: 24 }, (_, hour) => ({ label: `${hour}:00`, value: hour }))
const geoIPTypeOptions = [
  { label: '全量（所有国家 + 私有 IP）', value: 'full' },
  { label: '轻量（中国大陆 + 私有 IP）', value: 'lite' },
]
const proxyOptions = [
  { label: '未指定（直连 GitHub）', value: '' },
  { label: 'https://gh-proxy.com/', value: 'https://gh-proxy.com' },
  { label: 'https://ghproxy.net/', value: 'https://ghproxy.net' },
  { label: 'https://mirror.ghproxy.com/', value: 'https://mirror.ghproxy.com' },
]
const geoSiteDataset = computed(() => status.value?.datasets.geosite)
const geoIPDataset = computed(() => status.value?.datasets.geoip)

function size(bytes?: number) { return bytes && bytes > 0 ? `${(bytes / 1024 / 1024).toFixed(2)} MiB` : '-' }
function time(ms?: number) { return ms ? new Date(ms).toLocaleString() : '尚未更新' }

async function load() {
  loading.value = true
  try {
    const next = await api.geodataStatus()
    status.value = next
    settings.value = next.settings
    updating.value = next.updating
    if (next.updating) startPolling()
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '无法读取数据库状态')
  } finally {
    loading.value = false
  }
}

async function save() {
  saving.value = true
  try {
    settings.value = await api.updateGeodataSettings(settings.value)
    notify.success('数据库更新设置已保存')
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '保存设置失败')
  } finally {
    saving.value = false
  }
}

async function updateNow() {
  updating.value = true
  try {
    await api.startGeodataUpdate()
    notify.success('已开始检查并更新 GeoIP / GeoSet 数据库与广告规则')
    startPolling()
  } catch (error) {
    updating.value = false
    notify.error(error instanceof Error ? error.message : '启动数据库更新失败')
  }
}

function startPolling() {
  if (pollTimer) clearInterval(pollTimer)
  pollTimer = setInterval(async () => {
    try {
      const next = await api.geodataStatus()
      status.value = next
      settings.value = next.settings
      updating.value = next.updating
      if (!next.updating) {
        stopPolling()
        if (next.last_error) notify.error(next.last_error, '数据库更新失败')
        else notify.success('GeoIP / GeoSet 数据库与广告规则已更新')
      }
    } catch { /* keep polling */ }
  }, 2000)
}
function stopPolling() { if (pollTimer) clearInterval(pollTimer); pollTimer = undefined }

onMounted(load)
onBeforeUnmount(stopPolling)
</script>

<template>
  <section class="page">
    <header class="page-heading">
      <div><p class="eyebrow">GeoData</p><h1>更新广告规则、GeoIP &amp; GeoSet 数据库</h1></div>
      <div class="inline-controls">
        <NButton :loading="loading || updating" @click="load">刷新状态</NButton>
        <NButton :type="updating ? 'default' : 'primary'" :disabled="loading || updating" @click="updateNow">{{ updating ? '正在更新…' : '检查并更新' }}</NButton>
      </div>
    </header>
    <p class="field-hint">通过定时任务自动更新 GeoIP 和 GeoSet 数据库以及广告过滤规则；同时会刷新文本域名订阅链接。GeoSite 分类可直接用于路由规则订阅。</p>

    <div class="geodata-status-grid">
      <NCard size="small" :title="`GeoSet 数据库${geoSiteDataset?.updated_at_ms ? '' : '（未更新）'}`">
        <dl class="status-list">
          <dt>文件大小</dt><dd>{{ size(geoSiteDataset?.size_bytes) }}</dd>
          <dt>分类数量</dt><dd>{{ geoSiteDataset?.categories?.length ?? 0 }}</dd>
          <dt>更新时间</dt><dd>{{ time(geoSiteDataset?.updated_at_ms) }}</dd>
          <dt>来源</dt><dd class="mono geodata-source">{{ geoSiteDataset?.source_url || '-' }}</dd>
        </dl>
        <NAlert v-if="geoSiteDataset?.error" type="error" :show-icon="false">{{ geoSiteDataset.error }}</NAlert>
      </NCard>
      <NCard size="small" :title="`GeoIP 数据库${geoIPDataset?.updated_at_ms ? '' : '（未更新）'}`">
        <dl class="status-list">
          <dt>文件大小</dt><dd>{{ size(geoIPDataset?.size_bytes) }}</dd>
          <dt>分类数量</dt><dd>{{ geoIPDataset?.categories?.length ?? 0 }}</dd>
          <dt>更新时间</dt><dd>{{ time(geoIPDataset?.updated_at_ms) }}</dd>
          <dt>来源</dt><dd class="mono geodata-source">{{ geoIPDataset?.source_url || '-' }}</dd>
        </dl>
        <NAlert v-if="geoIPDataset?.error" type="error" :show-icon="false">{{ geoIPDataset.error }}</NAlert>
      </NCard>
    </div>

    <NAlert v-if="updating" type="info" class="form-alert" :show-icon="true">正在更新数据库：{{ status?.progress || '准备下载 GeoSet/GeoIP 数据库…' }}。GeoSet 约 11 MB、GeoIP 约 16 MB，超时或镜像较慢时可能需要 1–3 分钟。</NAlert><NAlert v-if="status?.last_error && !updating" type="error" class="form-alert" :show-icon="true">最近一次更新失败：{{ status.last_error }}</NAlert>

    <NCard size="small" title="自动更新设置" class="geodata-settings-card">
      <div class="geodata-form">
        <NFormItem label="启用自动更新"><NSwitch v-model:value="settings.enabled" /></NFormItem>
        <NFormItem label="更新周期"><NSelect :value="'daily'" :options="[{ label: '每天', value: 'daily' }]" disabled /></NFormItem>
        <NFormItem label="更新时间"><NSelect v-model:value="settings.update_hour" :options="hourOptions" /></NFormItem>
        <NFormItem label="GeoIP 类型">
          <NSelect v-model:value="settings.geoip_type" :options="geoIPTypeOptions" />
          <p class="field-hint">轻量：仅包含中国大陆和私有 IP；全量：包含所有国家和私有 IP。</p>
        </NFormItem>
        <NFormItem label="GitHub 代理">
          <NSelect v-model:value="settings.github_proxy" :options="proxyOptions" />
          <p class="field-hint">无法直连 GitHub 时选择代理；留空则直连下载。</p>
        </NFormItem>
        <NFormItem label="自动刷新广告规则">
          <NSwitch v-model:value="settings.refresh_ad_sources" />
          <p class="field-hint">数据库更新后立即刷新文本域名列表里的黑名单/广告订阅链接。</p>
        </NFormItem>
        <NFormItem label="GeoSet 下载地址"><NInput v-model:value="settings.geosite_url" placeholder="https://.../geosite.dat" /></NFormItem>
        <NFormItem label="GeoIP 下载地址（可选）"><NInput v-model:value="settings.geoip_url" placeholder="留空按 GeoIP 类型选择默认地址" /></NFormItem>
      </div>
      <div class="modal-actions">
        <NButton type="primary" :loading="saving" @click="save">保存设置</NButton>
      </div>
    </NCard>
  </section>
</template>
