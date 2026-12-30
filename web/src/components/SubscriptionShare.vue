<script setup lang="ts">
import { computed, ref } from 'vue'
import QrcodeVue from 'qrcode.vue'
import { copyText } from '../utils'
import { buildSingBoxImportLinkSafe } from '../tools/deeplink'

const props = defineProps<{ content: string; disabled?: boolean }>()
const ttl = ref(0)
const ttlOptions = ref<number[]>([])
const loading = ref(false)
const url = ref('')
const expiresAt = ref('')
const error = ref('')
const copied = ref(false)
const copiedLink = ref(false)

const canCreate = computed(() => Boolean(props.content) && !props.disabled && !loading.value)

// 生成的订阅链接即 sing-box JSON 地址，可直接包装成官方一键导入 deeplink（名称留空由客户端命名）
const deeplink = computed(() => {
  if (!url.value) return ''
  const result = buildSingBoxImportLinkSafe(url.value)
  return result.ok ? result.link : ''
})

function formatTtl(seconds: number) {
  if (seconds % (24 * 60 * 60) === 0) return `${seconds / (24 * 60 * 60)} 天`
  if (seconds % (60 * 60) === 0) return `${seconds / (60 * 60)} 小时`
  return `${Math.round(seconds / 60)} 分钟`
}

async function loadTtlOptions() {
  try {
    const response = await fetch('./api/subscriptions')
    if (!response.ok) throw new Error('无法读取订阅配置')
    const result = (await response.json()) as { ttl_options?: number[]; default_ttl?: number }
    ttlOptions.value = result.ttl_options || []
    ttl.value = result.default_ttl && ttlOptions.value.includes(result.default_ttl)
      ? result.default_ttl
      : (ttlOptions.value[0] || 0)
  } catch (cause) {
    error.value = cause instanceof Error ? cause.message : '无法读取订阅配置'
  }
}

loadTtlOptions()

async function createSubscription() {
  if (!canCreate.value) return
  loading.value = true
  error.value = ''
  url.value = ''
  try {
    const response = await fetch('./api/subscriptions', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ content: props.content, ttl: ttl.value }),
    })
    const result = (await response.json()) as { url?: string; expires_at?: string; error?: string }
    if (!response.ok || !result.url) throw new Error(result.error || `创建失败 (${response.status})`)
    url.value = result.url
    expiresAt.value = result.expires_at || ''
  } catch (cause) {
    error.value = cause instanceof Error ? cause.message : '创建短期订阅失败'
  } finally {
    loading.value = false
  }
}

async function copyUrl() {
  copied.value = await copyText(url.value)
  window.setTimeout(() => (copied.value = false), 1800)
}

async function copyDeeplink() {
  if (!deeplink.value) return
  copiedLink.value = await copyText(deeplink.value)
  window.setTimeout(() => (copiedLink.value = false), 1800)
}
</script>

<template>
  <section class="subscription-share">
    <div class="subscription-heading">
      <div>
        <span class="card-kicker">OPTIONAL</span>
        <h3>生成短期订阅链接</h3>
        <p>配置会临时保存到 Cloudflare KV，过期后自动删除。</p>
      </div>
      <div class="subscription-controls">
        <label>有效期
          <select v-model.number="ttl" :disabled="!ttlOptions.length">
            <option v-for="option in ttlOptions" :key="option" :value="option">{{ formatTtl(option) }}</option>
          </select>
        </label>
        <button :disabled="!canCreate" @click="createSubscription">
          {{ loading ? '生成中…' : '生成链接' }}
        </button>
      </div>
    </div>
    <div v-if="url" class="subscription-result">
      <input readonly :value="url" aria-label="短期订阅链接" />
      <button @click="copyUrl">{{ copied ? '已复制' : '复制链接' }}</button>
      <small>过期时间：{{ new Date(expiresAt).toLocaleString() }}</small>
    </div>
    <div v-if="deeplink" class="deeplink-result">
      <div class="deeplink-texts">
        <span class="card-kicker">ONE-CLICK IMPORT</span>
        <h4>用 sing-box 导入</h4>
        <p>同一订阅的官方 deeplink：在手机浏览器打开本页点「导入」，或用 sing-box App 扫码。</p>
        <div class="deeplink-row">
          <input readonly :value="deeplink" aria-label="sing-box 一键导入链接" />
          <button @click="copyDeeplink">{{ copiedLink ? '已复制' : '复制导入链接' }}</button>
          <a class="import-link" :href="deeplink">导入到 sing-box</a>
        </div>
      </div>
      <qrcode-vue :value="deeplink" :size="128" level="M" render-as="svg" class="deeplink-qr" />
    </div>
    <p v-if="error" class="subscription-error">{{ error }}</p>
  </section>
</template>

<style scoped>
.subscription-share { padding: 18px; border: 1px solid var(--border-glass); border-radius: 14px; background: var(--bg-panel); }
.subscription-heading { display: flex; align-items: center; justify-content: space-between; gap: 16px; }
.subscription-heading h3 { margin: 4px 0; font-size: .9rem; }
.subscription-heading p, .subscription-result small { margin: 0; color: var(--text-muted); font-size: .68rem; }
.card-kicker { color: var(--primary); font-size: .62rem; font-weight: 800; letter-spacing: .13em; }
.subscription-controls, .subscription-result { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.subscription-controls label { color: var(--text-muted); font-size: .68rem; }
select, .subscription-result input { border: 1px solid var(--border-glass); border-radius: 6px; padding: 7px 8px; background: var(--bg-input); color: var(--text-main); font: inherit; font-size: .68rem; }
.subscription-controls button, .subscription-result button { border: 1px solid var(--primary); border-radius: 6px; padding: 7px 10px; background: var(--primary); color: white; cursor: pointer; font: inherit; font-size: .68rem; font-weight: 700; }
.subscription-controls button:disabled { cursor: not-allowed; opacity: .45; }
.subscription-result { margin-top: 14px; }
.subscription-result input { flex: 1; min-width: 180px; font-family: var(--font-mono); }
.subscription-result small { flex-basis: 100%; }
.deeplink-result { display: flex; align-items: flex-start; gap: 16px; margin-top: 18px; padding-top: 16px; border-top: 1px solid var(--border-glass); flex-wrap: wrap; }
.deeplink-texts { flex: 1; min-width: 260px; }
.deeplink-texts h4 { margin: 4px 0; font-size: .85rem; }
.deeplink-texts p { margin: 0 0 10px; color: var(--text-muted); font-size: .68rem; }
.deeplink-row { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.deeplink-row input { flex: 1; min-width: 180px; border: 1px solid var(--border-glass); border-radius: 6px; padding: 7px 8px; background: var(--bg-input); color: var(--text-main); font: .68rem var(--font-mono); }
.deeplink-row button, .deeplink-row .import-link { border: 1px solid var(--primary); border-radius: 6px; padding: 7px 10px; background: var(--bg-panel); color: var(--primary); cursor: pointer; font: inherit; font-size: .68rem; font-weight: 700; text-decoration: none; white-space: nowrap; }
.deeplink-row button:hover, .deeplink-row .import-link:hover { background: var(--primary); color: white; }
.deeplink-qr { padding: 8px; border-radius: 8px; background: white; box-shadow: 0 8px 20px rgba(2,8,23,.15); flex-shrink: 0; }
.subscription-error { margin: 12px 0 0; color: var(--accent-rose); font-size: .7rem; }
@media (max-width: 600px) { .subscription-heading { align-items: flex-start; flex-direction: column; } }
</style>
