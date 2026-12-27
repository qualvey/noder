<script setup lang="ts">
import { inject, onMounted, ref, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import { ToastKey } from '../injectionKeys'

const { t } = useI18n()
const toast = inject(ToastKey)

type Source = 'db' | 'env' | ''
interface EffectiveItem { value: string; source: Source }

const loading = ref(false)
const saving = ref(false)
const showSecret = ref(false)

const mallUrl = ref('')
const webhookSecret = ref('')
const alertUrl = ref('')
const allowMultiAgent = ref(false)
const sources = ref<Record<string, Source>>({})

const configured = computed(() => mallUrl.value.trim() !== '' && webhookSecret.value.trim() !== '')

async function fetchEffective() {
  loading.value = true
  try {
    const res = await api.settings.effective()
    mallUrl.value = res['mall_webhook_url']?.value ?? ''
    webhookSecret.value = res['noder_webhook_secret']?.value ?? ''
    alertUrl.value = res['admin_alert_webhook_url']?.value ?? ''
    allowMultiAgent.value = ['true', '1', 'yes', 'on'].includes((res['endpoint_allow_multi_agent']?.value ?? '').trim().toLowerCase())
    sources.value = {
      mall_webhook_url: res['mall_webhook_url']?.source ?? '',
      noder_webhook_secret: res['noder_webhook_secret']?.source ?? '',
      admin_alert_webhook_url: res['admin_alert_webhook_url']?.source ?? '',
      endpoint_allow_multi_agent: res['endpoint_allow_multi_agent']?.source ?? '',
    }
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    loading.value = false
  }
}

function sourceBadge(key: string) {
  const s = sources.value[key] ?? ''
  if (s === 'db') return t('settings.sourceDb')
  if (s === 'env') return t('settings.sourceEnv')
  return t('settings.sourceNone')
}

async function save() {
  if (!mallUrl.value.trim() || !webhookSecret.value.trim()) {
    // 允许只配 alert：但主链两项缺一仍会触发 503 门禁，这里只提示不拦截
  }
  saving.value = true
  try {
    await api.settings.update({
      mall_webhook_url: mallUrl.value.trim(),
      noder_webhook_secret: webhookSecret.value.trim(),
      admin_alert_webhook_url: alertUrl.value.trim(),
      endpoint_allow_multi_agent: allowMultiAgent.value ? 'true' : 'false',
    })
    toast?.(t('common.success'), 'info')
    await fetchEffective()
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    saving.value = false
  }
}

async function clearToEnv() {
  saving.value = true
  try {
    // 空字符串 = 删除 DB 覆盖，回落到环境变量
    await api.settings.update({ mall_webhook_url: '', noder_webhook_secret: '', admin_alert_webhook_url: '', endpoint_allow_multi_agent: '' })
    toast?.(t('common.success'), 'info')
    await fetchEffective()
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    saving.value = false
  }
}

onMounted(fetchEffective)
</script>

<template>
  <section class="block">
    <div class="flex flex-wrap items-center gap-3 mb-4">
      <h2 class="text-lg font-semibold">{{ t('settings.title') }}</h2>
      <span
        class="text-xs px-2 py-0.5 rounded-full border"
        :class="configured ? 'text-emerald-400 border-emerald-500/40' : 'text-amber-300 border-amber-500/40'"
      >
        {{ configured ? t('settings.configured') : t('settings.notConfigured') }}
      </span>
      <div class="flex-1"></div>
      <button class="btn btn-secondary btn-sm" :disabled="loading" @click="fetchEffective">{{ t('common.refresh') }}</button>
    </div>

    <p class="text-sm opacity-70 mb-4">{{ t('settings.subtitle') }}</p>

    <div v-if="loading" class="text-sm opacity-70 py-8 text-center">{{ t('common.loading') }}</div>

    <div v-else class="grid gap-4 max-w-3xl">
      <div class="rounded-xl border border-glass bg-[var(--bg-card)] p-4">
        <label class="block text-sm font-medium mb-1">{{ t('settings.mallUrl') }}</label>
        <input
          v-model="mallUrl"
          type="url"
          placeholder="https://mall.example.com/api/v1/internal/noder/webhook"
          class="w-full rounded-lg bg-[var(--bg-input)] border border-glass px-3 py-2 text-sm outline-none max-md:min-h-11 focus:border-[var(--primary)]"
        />
        <div class="flex items-center gap-2 mt-2 text-xs opacity-70">
          <span class="px-2 py-0.5 rounded-full border border-glass">{{ sourceBadge('mall_webhook_url') }}</span>
          <code>MALL_WEBHOOK_URL</code>
        </div>
      </div>

      <div class="rounded-xl border border-glass bg-[var(--bg-card)] p-4">
        <label class="block text-sm font-medium mb-1">{{ t('settings.secret') }}</label>
        <div class="flex gap-2">
          <input
            v-model="webhookSecret"
            :type="showSecret ? 'text' : 'password'"
            autocomplete="new-password"
            placeholder="HMAC secret"
            class="flex-1 rounded-lg bg-[var(--bg-input)] border border-glass px-3 py-2 text-sm outline-none max-md:min-h-11 focus:border-[var(--primary)] font-mono"
          />
          <button class="btn btn-secondary btn-sm shrink-0" @click="showSecret = !showSecret">
            {{ showSecret ? t('settings.hide') : t('settings.show') }}
          </button>
        </div>
        <div class="flex items-center gap-2 mt-2 text-xs opacity-70">
          <span class="px-2 py-0.5 rounded-full border border-glass">{{ sourceBadge('noder_webhook_secret') }}</span>
          <code>NODER_WEBHOOK_SECRET</code>
        </div>
      </div>

      <div class="rounded-xl border border-glass bg-[var(--bg-card)] p-4">
        <label class="block text-sm font-medium mb-1">{{ t('settings.alertUrl') }} <span class="opacity-60">({{ t('settings.optional') }})</span></label>
        <input
          v-model="alertUrl"
          type="url"
          placeholder="https://alert.example.com/hook"
          class="w-full rounded-lg bg-[var(--bg-input)] border border-glass px-3 py-2 text-sm outline-none max-md:min-h-11 focus:border-[var(--primary)]"
        />
        <div class="flex items-center gap-2 mt-2 text-xs opacity-70">
          <span class="px-2 py-0.5 rounded-full border border-glass">{{ sourceBadge('admin_alert_webhook_url') }}</span>
          <code>ADMIN_ALERT_WEBHOOK_URL</code>
        </div>
      </div>

      <div class="rounded-xl border border-glass bg-[var(--bg-card)] p-4">
        <label class="flex items-center gap-2 text-sm font-medium cursor-pointer">
          <input v-model="allowMultiAgent" type="checkbox" class="h-4 w-4 accent-[var(--primary)]" />
          {{ t('settings.multiAgent') }}
        </label>
        <p class="mt-1 text-xs opacity-70">{{ t('settings.multiAgentDesc') }}</p>
        <div class="flex items-center gap-2 mt-2 text-xs opacity-70">
          <span class="px-2 py-0.5 rounded-full border border-glass">{{ sourceBadge('endpoint_allow_multi_agent') }}</span>
          <code>ENDPOINT_ALLOW_MULTI_AGENT</code>
        </div>
      </div>

      <div class="rounded-xl border border-amber-500/20 bg-amber-500/5 p-4 text-xs leading-5 opacity-90">
        <div>{{ t('settings.helpGate') }}</div>
        <div class="mt-1 font-mono">X-Noder-Timestamp / X-Noder-Signature: sha256=HMAC-SHA256(secret, timestamp + "." + rawBody)</div>
        <div class="mt-1">{{ t('settings.helpFallback') }}</div>
      </div>

      <!-- 移动端吸附底部保存条（审计 P2-1：保存钮在折叠线下 ~255px）；桌面维持原位 -->
      <div class="flex gap-2 max-md:sticky max-md:bottom-0 max-md:z-30 max-md:bg-[var(--bg-card)] max-md:border-t max-md:border-glass max-md:rounded-t-xl max-md:px-3 max-md:pt-3 max-md:[padding-bottom:calc(0.75rem+env(safe-area-inset-bottom))]">
        <button class="btn btn-primary max-md:flex-1" :disabled="saving" @click="save">
          {{ saving ? t('common.submitting') : t('common.save') }}
        </button>
        <button class="btn btn-secondary max-md:flex-1" :disabled="saving" @click="clearToEnv">{{ t('settings.clearToEnv') }}</button>
      </div>
    </div>
  </section>
</template>
