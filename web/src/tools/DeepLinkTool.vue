<script setup lang="ts">
import { computed, inject, onMounted, ref } from 'vue'
import QrcodeVue from 'qrcode.vue'
import { copyText } from '../utils'
import {
  NAME_PARAM_KEYS,
  URL_PARAM_KEYS,
  buildSingBoxImportLinkSafe,
  parseDeepLinkImportParams,
} from './deeplink'

const toast = inject<(message: string, type?: 'info' | 'error' | 'success' | 'warning') => void>('toast')

const subscriptionUrl = ref('')
const profileName = ref('')
const copied = ref(false)
const copiedParamLink = ref(false)

// 链接传参直达：?url=…&name=… 或 #url=…&name=… 打开时预填，读完即从地址栏清除参数
// （含 token 的参数不留在浏览器历史/地址栏里；hash 版本来就不发送到服务器）
onMounted(() => {
  const params = parseDeepLinkImportParams({ search: window.location.search, hash: window.location.hash })
  if (!params.subscriptionUrl) return
  subscriptionUrl.value = params.subscriptionUrl
  profileName.value = params.name
  const url = new URL(window.location.href)
  for (const key of [...URL_PARAM_KEYS, ...NAME_PARAM_KEYS]) url.searchParams.delete(key)
  if (params.source === 'hash') url.hash = ''
  window.history.replaceState(null, '', url.toString())
})



const result = computed(() => buildSingBoxImportLinkSafe(subscriptionUrl.value, profileName.value))
const deeplink = computed(() => (result.value.ok ? result.value.link : ''))
const errorText = computed(() => {
  if (!subscriptionUrl.value.trim()) return ''
  return result.value.ok ? '' : result.value.error
})

// 供分享的直达链接（hash 版）：对方在任意设备打开即自动生成同一 deeplink
const paramLink = computed(() => {
  if (!result.value.ok) return ''
  const base = `${window.location.origin}${window.location.pathname}`
  const namePart = profileName.value.trim() ? `&name=${encodeURIComponent(profileName.value.trim())}` : ''
  return `${base}#url=${encodeURIComponent(subscriptionUrl.value.trim())}${namePart}`
})

async function copyParamLink() {
  if (!paramLink.value) return
  const ok = await copyText(paramLink.value)
  if (ok) {
    copiedParamLink.value = true
    window.setTimeout(() => (copiedParamLink.value = false), 1800)
  } else {
    toast?.('复制失败，请手动选择复制', 'error')
  }
}

const EXAMPLE_URL = 'https://sub.example.com/sub?token=demo-token'

function fillExample() {
  subscriptionUrl.value = EXAMPLE_URL
  if (!profileName.value) profileName.value = '示例订阅'
}

function clearAll() {
  subscriptionUrl.value = ''
  profileName.value = ''
}

async function copyDeeplink() {
  if (!deeplink.value) return
  const ok = await copyText(deeplink.value)
  if (ok) {
    copied.value = true
    window.setTimeout(() => (copied.value = false), 1800)
  } else {
    toast?.('复制失败，请手动选择复制', 'error')
  }
}
</script>

<template>
  <section class="deeplink-tool">
    <header class="tool-intro">
      <div>
        <span class="eyebrow">ONE-CLICK IMPORT</span>
        <h2>一键导入 deeplink</h2>
        <p>填入订阅链接，生成 <code>sing-box://</code> 导入链接——在装有 sing-box 官方客户端的设备上点开即可导入，或扫二维码在手机上导入。</p>
      </div>
      <div class="actions">
        <button @click="fillExample">填入示例</button>
        <button :disabled="!subscriptionUrl" @click="clearAll">清空</button>
      </div>
    </header>

    <section class="card">
      <div class="card-heading">
        <div><span class="eyebrow">INPUT</span><h3>订阅链接</h3></div>
      </div>
      <input
        v-model="subscriptionUrl"
        class="url-input"
        type="url"
        inputmode="url"
        autocomplete="off"
        spellcheck="false"
        placeholder="https://…/sub?token=…（返回完整 sing-box JSON 的订阅地址）"
      />
      <label class="name-field">配置名称（可选）
        <input
          v-model="profileName"
          type="text"
          autocomplete="off"
          placeholder="留空则由客户端自行命名"
        />
      </label>
      <p v-if="errorText" class="error">{{ errorText }}</p>
      <p class="hint">
        deeplink 只是把地址交给客户端：订阅链接本身必须返回完整 sing-box JSON 配置。
        base64 节点列表、Clash YAML 不能直接导入，请先用「节点转换」或找服务商要 sing-box 格式订阅。
      </p>
      <div class="param-usage">
        <span class="param-title">链接直达（把参数拼进本页链接，打开即自动生成 deeplink）</span>
        <code>#url=&lt;订阅链接URL编码&gt;&amp;name=&lt;名称URL编码&gt;</code>
        <code>?url=&lt;订阅链接URL编码&gt;&amp;name=&lt;名称URL编码&gt;</code>
        <span class="hint">名称可省略；url 也可写成 sub / subscription。推荐用 <code>#</code> 版：token 不发送到服务器。页面读完参数会自动清掉地址栏。</span>
        <div v-if="paramLink" class="param-row">
          <input readonly :value="paramLink" class="link-input" aria-label="直达链接" />
          <button class="btn-primary" @click="copyParamLink">{{ copiedParamLink ? '已复制' : '复制直达链接' }}</button>
        </div>
      </div>
    </section>

    <section class="card output-card" :class="{ ready: deeplink }">
      <div class="card-heading">
        <div><span class="eyebrow">OUTPUT</span><h3>导入链接</h3></div>
      </div>
      <template v-if="deeplink">
        <div class="output-row">
          <input readonly :value="deeplink" class="link-input" aria-label="sing-box 导入链接" />
          <button class="btn-primary" @click="copyDeeplink">{{ copied ? '已复制' : '复制链接' }}</button>
          <a class="btn-primary as-link" :href="deeplink">一键导入</a>
        </div>
        <div class="qr-area">
          <qrcode-vue :value="deeplink" :size="200" level="M" render-as="svg" class="qr-code" />
          <div class="qr-notes">
            <p>用 sing-box 官方 App（Android / iOS / 桌面）扫码，即可把订阅加入为远程配置。</p>
            <p>「一键导入」只在已安装 sing-box 客户端的设备上有效；桌面浏览器无对应程序时不会有反应，请改用复制或扫码。</p>
            <p class="warn">链接里含订阅 token，等同于订阅本身，不要公开分享或截图外发；泄漏请在服务商后台重置订阅。</p>
          </div>
        </div>
      </template>
      <p v-else class="empty">输入有效的 http/https 订阅链接后，这里生成 deeplink 和二维码。</p>
    </section>
  </section>
</template>

<style scoped>
.deeplink-tool { display: grid; gap: 16px; max-width: 980px; margin: 0 auto; color: var(--text-main); }
.tool-intro, .card-heading { display: flex; align-items: center; justify-content: space-between; gap: 14px; }
.eyebrow { color: var(--primary); font-size: .62rem; font-weight: 800; letter-spacing: .14em; }
.tool-intro h2 { margin: 5px 0 4px; font-size: 1.25rem; }
.tool-intro p { margin: 0; color: var(--text-muted); font-size: .74rem; max-width: 560px; }
.tool-intro code { font-family: var(--font-mono); }
.actions { display: flex; flex-wrap: wrap; gap: 6px; flex-shrink: 0; }
.actions button { border: 1px solid var(--border-glass); border-radius: 6px; padding: 6px 8px; background: transparent; color: var(--text-muted); cursor: pointer; font: inherit; font-size: .66rem; }
.actions button:hover:not(:disabled) { border-color: var(--primary); color: var(--primary); }
.actions button:disabled { opacity: .4; cursor: not-allowed; }
.card { padding: 18px; border: 1px solid var(--border-glass); border-radius: 14px; background: var(--bg-panel); }
.card-heading h3 { margin: 4px 0 14px; font-size: .9rem; }
.url-input, .name-field input, .link-input {
  width: 100%; box-sizing: border-box; border: 1px solid var(--border-glass); border-radius: 9px;
  padding: 10px 12px; outline: none; background: var(--bg-input); color: var(--text-main);
  font: .74rem/1.6 var(--font-mono);
}
.url-input:focus, .name-field input:focus, .link-input:focus { border-color: var(--primary); }
.name-field { display: block; margin-top: 12px; color: var(--text-muted); font-size: .68rem; }
.name-field input { display: block; margin-top: 6px; font-family: inherit; }
.error { margin: 10px 0 0; color: var(--accent-rose); font-size: .7rem; overflow-wrap: anywhere; }
.hint { margin: 12px 0 0; color: var(--text-dim); font-size: .68rem; line-height: 1.7; }
.param-usage { display: grid; gap: 7px; margin-top: 14px; padding-top: 12px; border-top: 1px solid var(--border-glass); }
.param-title { color: var(--text-muted); font-size: .68rem; font-weight: 700; }
.param-usage code { font: .66rem/1.6 var(--font-mono); color: var(--primary); overflow-wrap: anywhere; }
.param-usage .hint { margin: 0; }
.param-row { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; margin-top: 2px; }
.output-card { border-style: dashed; }
.output-card.ready { border-style: solid; }
.output-row { display: flex; align-items: center; gap: 8px; flex-wrap: wrap; }
.link-input { flex: 1; min-width: 220px; font-size: .68rem; }
.btn-primary {
  border: 1px solid var(--primary); border-radius: 6px; padding: 8px 12px; background: var(--primary);
  color: white; cursor: pointer; font: inherit; font-size: .7rem; font-weight: 700; text-decoration: none; white-space: nowrap;
}
.btn-primary:hover { background: var(--primary-hover); }
.qr-area { display: flex; gap: 18px; align-items: flex-start; margin-top: 16px; flex-wrap: wrap; }
.qr-code { padding: 12px; border-radius: 10px; background: white; box-shadow: 0 12px 30px rgba(2,8,23,.18); flex-shrink: 0; }
.qr-notes p { margin: 0 0 8px; color: var(--text-muted); font-size: .7rem; line-height: 1.7; max-width: 420px; }
.qr-notes .warn { color: var(--accent-amber); }
.empty { margin: 0; color: var(--text-dim); font-size: .72rem; }
@media (max-width: 600px) {
  .tool-intro { align-items: flex-start; flex-direction: column; }
  .card { padding: 14px; }
  .btn-primary.as-link { flex: 1; text-align: center; }
}
</style>
