<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { NAlert, NButton, NCard, NFormItem, NInputNumber, NModal } from 'naive-ui'
import { api, type Settings } from '@/lib/api'
import { notify } from '@/lib/notify'

const settings = ref<Settings>({ cache_enabled: true, cache_ttl: 0, negative_cache_enabled: true, negative_cache_ttl: 60, query_retention_days: 7, database_max_size_gib: 2, address_family_mode: 'dual_stack', default_upstream_group_id: 'default_dns', upstream_registry_version: 0, global_max_in_flight: 2048, default_group_max_in_flight: 512, default_group_query_timeout_ms: 3000, overload_action: 'servfail', dns_listen_port: 53, dns_redirect_enabled: false })
const loading = ref(false)
const saving = ref(false)
const clearing = ref(false)
const showClearConfirmation = ref(false)

async function load() {
  loading.value = true
  try {
    settings.value = await api.settings()
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '无法读取设置')
  } finally {
    loading.value = false
  }
}

async function save() {
  saving.value = true
  try {
    settings.value = await api.updateSettings(settings.value)
    notify.success('设置已保存')
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '保存设置失败')
  } finally {
    saving.value = false
  }
}

async function clearQueryHistory() {
  clearing.value = true
  try {
    await api.clearQueryHistory()
    showClearConfirmation.value = false
    notify.success('查询日志和统计已清空')
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '清空查询日志失败')
  } finally {
    clearing.value = false
  }
}

onMounted(load)
</script>

<template>
  <section class="page">
    <header class="page-heading">
      <div><p class="eyebrow">系统配置</p><h1>系统维护</h1></div>
      <div class="inline-controls"><NButton :loading="loading" :disabled="saving" @click="load">刷新</NButton><NButton type="primary" :loading="saving" :disabled="loading" @click="save">保存设置</NButton></div>
    </header>
    <NAlert type="info" class="form-alert" :show-icon="true">DNS 解析、缓存、并发保护、监听端口和 53 重定向已移动到「mosdns 配置」页统一管理；本页只保留查询日志和数据库维护。</NAlert>
    <div class="settings-grid">
      <NCard title="查询日志与数据库" size="small" class="settings-card"><div class="settings-fields">
        <div class="setting-field"><NFormItem label="保留天数" :show-feedback="false"><NInputNumber v-model:value="settings.query_retention_days" :min="1" :max="365" /></NFormItem><p class="field-hint">超过该天数的查询明细会滚动删除，相关查询统计也不再包含这些记录。</p></div>
        <div class="setting-field"><NFormItem label="数据库上限（GiB）" :show-feedback="false"><NInputNumber v-model:value="settings.database_max_size_gib" :min="1" :max="128" /></NFormItem><p class="field-hint">主文件与 WAL 合计达到上限的 90% 时优先清理最旧查询；管理员审计、规则和设备资料不会被自动清除。</p></div>
        <div class="settings-save-action"><NButton type="error" secondary :loading="clearing" @click="showClearConfirmation = true">清空日志</NButton></div>
      </div></NCard>
    </div>
    <NModal v-model:show="showClearConfirmation" preset="card" title="清空查询日志" class="rule-modal"><NAlert type="warning">此操作会删除全部 DNS 查询明细和统计聚合，无法恢复。管理员审计、规则和设备资料不会删除；新的查询仍会继续写入。</NAlert><div class="modal-actions"><NButton :disabled="clearing" @click="showClearConfirmation = false">取消</NButton><NButton type="error" :loading="clearing" @click="clearQueryHistory">确认清空</NButton></div></NModal>
  </section>
</template>
