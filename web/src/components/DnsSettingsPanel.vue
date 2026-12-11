<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { NAlert, NButton, NCard, NFormItem, NInputNumber, NSelect, NSwitch } from 'naive-ui'
import { api, type Settings, type UpstreamGroup } from '@/lib/api'
import { notify } from '@/lib/notify'
import { confirmAction } from '@/lib/dialog'

const settings = ref<Settings>({ cache_enabled: true, cache_ttl: 0, negative_cache_enabled: true, negative_cache_ttl: 60, query_retention_days: 7, database_max_size_gib: 2, address_family_mode: 'dual_stack', default_upstream_group_id: 'default_dns', upstream_registry_version: 0, global_max_in_flight: 2048, default_group_max_in_flight: 512, default_group_query_timeout_ms: 3000, overload_action: 'servfail', dns_listen_port: 53, dns_redirect_enabled: false })
const groups = ref<UpstreamGroup[]>([])
const loading = ref(false)
const saving = ref(false)
const restarting = ref(false)
const previousListenPort = ref(53)
const defaultGroupQueryTimeoutSeconds = computed({
  get: () => Math.max(1, Math.min(30, Math.round(settings.value.default_group_query_timeout_ms / 1000))),
  set: (value: number | null) => { if (value !== null) settings.value.default_group_query_timeout_ms = Math.max(1, Math.min(30, Math.round(value))) * 1000 },
})
const enabledGroupOptions = computed(() => groups.value.filter((group) => group.enabled).map((group) => ({ label: `${group.name} (${group.id})`, value: group.id })))

async function load() {
  loading.value = true
  try {
    const [nextSettings, registry] = await Promise.all([api.settings(), api.upstreamGroups()])
    settings.value = nextSettings
    previousListenPort.value = nextSettings.dns_listen_port
    groups.value = registry.groups
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '无法读取 DNS 设置')
  } finally {
    loading.value = false
  }
}

async function save() {
  settings.value.global_max_in_flight = Math.max(1, Math.min(65535, Math.round(settings.value.global_max_in_flight)))
  settings.value.default_group_max_in_flight = Math.max(1, Math.min(settings.value.global_max_in_flight, Math.round(settings.value.default_group_max_in_flight)))
  settings.value.default_group_query_timeout_ms = defaultGroupQueryTimeoutSeconds.value * 1000
  settings.value.dns_listen_port = Math.max(1, Math.min(65535, Math.round(settings.value.dns_listen_port)))
  saving.value = true
  try {
    const portChanged = settings.value.dns_listen_port !== previousListenPort.value
    settings.value = await api.updateSettings(settings.value)
    previousListenPort.value = settings.value.dns_listen_port
    if (portChanged) notify.warning('DNS 监听端口已写入 mosdns 配置，需要重启 mosdns 服务后生效', '需要重启 mosdns')
    else notify.success('DNS 设置已保存')
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '保存 DNS 设置失败')
  } finally {
    saving.value = false
  }
}

async function restartMosdns() {
  if (!await confirmAction('将执行 systemctl restart mosdns，重启期间 DNS 服务会短暂中断。继续？', { title: '重启 mosdns', positiveText: '确认重启' })) return
  restarting.value = true
  try {
    await api.restartMosdns()
    notify.success('mosdns 重启命令已执行，稍后刷新状态')
    window.setTimeout(() => { void load() }, 3000)
  } catch (error) {
    notify.error(error instanceof Error ? error.message : '重启 mosdns 失败')
  } finally {
    restarting.value = false
  }
}

onMounted(load)
defineExpose({ load })
</script>

<template>
  <div class="dns-settings-panel">
    <div class="dns-settings-heading">
      <div><h2>DNS 解析与运行参数</h2><p class="field-hint">这些设置由 controller 管理动态规则/上游注册表，保存后热更新，不需要重启 mosdns（监听端口除外）。</p></div>
      <div class="inline-controls">
        <NButton :loading="loading" @click="load">刷新</NButton>
        <NButton :loading="saving" :disabled="loading" type="primary" @click="save">保存 DNS 设置</NButton>
        <NButton :loading="restarting" :disabled="loading" @click="restartMosdns">重启 mosdns</NButton>
      </div>
    </div>

    <div class="settings-grid">
      <NCard title="DNS 监听与重定向" size="small" class="settings-card"><div class="settings-fields">
        <div class="setting-field"><NFormItem label="mosdns 监听端口" :show-feedback="false"><NInputNumber v-model:value="settings.dns_listen_port" :min="1" :max="65535" /></NFormItem><p class="field-hint">UDP/TCP 共用的 DNS 监听端口。修改后会写入 mosdns 配置，但<strong>必须重启 mosdns 服务</strong>才能生效（监听变更不支持热重载）。</p></div>
        <div class="setting-field"><NFormItem label="53 端口重定向" :show-feedback="false"><NSwitch v-model:value="settings.dns_redirect_enabled" :disabled="settings.dns_listen_port === 53" /></NFormItem><p class="field-hint">当 53 端口被 Clash/systemd-resolved 等占用时，用主机 nftables 把 53/UDP+TCP 重定向到上面的 mosdns 监听端口；需要 controller 具备 CAP_NET_ADMIN 且主机安装 nftables。监听端口为 53 时无需重定向。</p></div>
        <NAlert v-if="settings.dns_redirect_enabled && settings.dns_listen_port !== 53" type="info" :show-icon="false">已启用重定向：53 → {{ settings.dns_listen_port }}（UDP/TCP）。若重启后 DNS 仍不生效，请检查主机 nftables 规则与防火墙。</NAlert>
      </div></NCard>

      <NCard title="DNS 解析" size="small" class="settings-card"><div class="settings-fields">
        <div class="setting-field"><NFormItem label="默认上游组" :show-feedback="false"><NSelect v-model:value="settings.default_upstream_group_id" :options="enabledGroupOptions" /></NFormItem><p class="field-hint">查询未命中手工路由或订阅绑定时，使用该上游组完成解析。</p></div>
        <div class="setting-field"><NFormItem label="启用缓存" :show-feedback="false"><NSwitch v-model:value="settings.cache_enabled" /></NFormItem><p class="field-hint">统一控制所有上游组是否复用已取得的 DNS 响应；关闭后每次查询都会访问上游。</p></div>
        <div class="setting-field"><NFormItem label="缓存 TTL（秒）" :show-feedback="false"><NInputNumber v-model:value="settings.cache_ttl" :min="0" :max="604800" /></NFormItem><p class="field-hint">0 表示不保留过期响应，完全遵循上游 TTL；大于 0 时可在刷新期间短暂复用过期响应。</p></div>
        <div class="setting-field"><NFormItem label="否定缓存" :show-feedback="false"><NSwitch v-model:value="settings.negative_cache_enabled" /></NFormItem><p class="field-hint">缓存上游返回的“域名不存在”或“无对应记录”结果；不会缓存超时、SERVFAIL 或黑名单拦截。</p></div>
        <div class="setting-field"><NFormItem label="否定响应缓存上限（秒）" :show-feedback="false"><NInputNumber v-model:value="settings.negative_cache_ttl" :min="1" :max="86400" :disabled="!settings.negative_cache_enabled" /></NFormItem><p class="field-hint">存在 SOA 时取该值与权威 TTL 的较小值；响应没有 SOA 时使用该值。</p></div>
        <div class="setting-field"><NFormItem label="地址族策略" :show-feedback="false"><NSelect v-model:value="settings.address_family_mode" :options="[{ label: '双栈', value: 'dual_stack' }, { label: '优先 IPv4', value: 'prefer_ipv4' }, { label: '优先 IPv6', value: 'prefer_ipv6' }, { label: '仅 IPv4', value: 'ipv4_only' }, { label: '仅 IPv6', value: 'ipv6_only' }]" /></NFormItem><p class="field-hint">优先模式会在首选地址存在时隐藏另一种地址；仅限模式会直接返回被禁用地址族的空响应。</p></div>
        <NAlert v-if="settings.address_family_mode === 'prefer_ipv4' || settings.address_family_mode === 'prefer_ipv6'" type="warning" :show-icon="false">优先模式会为非首选地址查询补发首选地址查询；缓存未命中时，上游查询 QPS 最高可能接近原来的两倍。</NAlert>
      </div></NCard>

      <NCard title="DNS 并发保护" size="small" class="settings-card"><div class="settings-fields">
        <div class="setting-field"><NFormItem label="全局并发上限" :show-feedback="false"><NInputNumber v-model:value="settings.global_max_in_flight" :min="1" :max="65535" /></NFormItem><p class="field-hint">限制所有上游组正在处理的查询总数，避免突发流量耗尽连接与内存。</p></div>
        <div class="setting-field"><NFormItem label="默认组并发上限" :show-feedback="false"><NInputNumber v-model:value="settings.default_group_max_in_flight" :min="1" :max="settings.global_max_in_flight" /></NFormItem><p class="field-hint">未单独覆盖的上游组继承此值，且不能超过全局并发上限。</p></div>
        <div class="setting-field"><NFormItem label="默认组总超时（秒）" :show-feedback="false"><NInputNumber v-model:value="defaultGroupQueryTimeoutSeconds" :min="1" :max="30" :precision="0" /></NFormItem><p class="field-hint">限制一次查询在组内重试和等待的总时长；接口按毫秒保存。</p></div>
        <div class="setting-field"><NFormItem label="过载响应" :show-feedback="false"><NSelect v-model:value="settings.overload_action" :options="[{ label: 'SERVFAIL', value: 'servfail' }, { label: 'REFUSED', value: 'refused' }, { label: '直接丢弃', value: 'drop' }]" /></NFormItem><p class="field-hint">达到并发上限时立即返回所选 DNS 状态，或不发送响应。</p></div>
      </div></NCard>
    </div>
  </div>
</template>
