<script setup lang="ts">
import { inject, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { SingboxRelease } from '../types'
import { formatFileSize } from '../utils'
import { ToastKey, PopoverKey } from '../injectionKeys'
import EmptyState from './EmptyState.vue'
import AppSelect, { type AppSelectOption } from './AppSelect.vue'
import UploadProgressBar from './UploadProgressBar.vue'

const { t } = useI18n()
const toast = inject(ToastKey)
const popover = inject(PopoverKey)

const releases = ref<SingboxRelease[]>([])
const loading = ref(false)
const showUpload = ref(false)

const uploadVersion = ref('')
const uploadChannel = ref<'stable' | 'beta'>('stable')
const channelOptions: AppSelectOption<'stable' | 'beta'>[] = [
  { value: 'stable', label: 'stable' },
  { value: 'beta', label: 'beta' },
]
const uploadRemark = ref('')
const uploadForce = ref(false)
const uploadFile = ref<File | null>(null)
const uploading = ref(false)
// 真实进度：0-99 = 浏览器上传字节进度；100 = 等服务端落盘/校验（processing=true）
const uploadProgress = ref(0)
const uploadedBytes = ref(0)
const totalBytes = ref(0)
const processing = ref(false)
let abortFn: (() => void) | null = null

async function fetchData() {
  loading.value = true
  try {
    releases.value = await api.singbox.list()
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    loading.value = false
  }
}

function onFileChange(e: Event) {
  const input = e.target as HTMLInputElement
  uploadFile.value = input.files?.[0] ?? null
  // 版本号兜底：从文件名 sing-box-1.12.0.exe 推导
  if (uploadFile.value && !uploadVersion.value.trim()) {
    const m = uploadFile.value.name.match(/(\d+\.\d+(?:\.\d+)?)/)
    if (m) uploadVersion.value = m[1]
  }
}

function cancelUpload() {
  abortFn?.()
}

async function submitUpload() {
  if (!uploadFile.value) {
    toast?.(t('files.modal.selectFileFirst'), 'error')
    return
  }
  if (!uploadFile.value.name.toLowerCase().endsWith('.exe')) {
    toast?.('仅支持 .exe 内核文件', 'error')
    return
  }
  if (!uploadVersion.value.trim()) {
    toast?.('请填写版本号（例如 1.12.0）', 'error')
    return
  }
  uploading.value = true
  processing.value = false
  uploadProgress.value = 0
  uploadedBytes.value = 0
  totalBytes.value = uploadFile.value.size
  try {
    const fd = new FormData()
    fd.append('file', uploadFile.value)
    fd.append('version', uploadVersion.value.trim())
    fd.append('channel', uploadChannel.value)
    fd.append('remark', uploadRemark.value.trim())
    if (uploadForce.value) fd.append('force', 'true')
    const p = api.singbox.uploadWithProgress(fd, (pct, loaded, total) => {
      uploadProgress.value = pct
      uploadedBytes.value = loaded
      totalBytes.value = total
      if (pct >= 99) processing.value = true
    })
    abortFn = () => p.abort()
    await p
    uploadProgress.value = 100
    toast?.(t('files.successUploaded'), 'info')
    showUpload.value = false
    uploadVersion.value = ''
    uploadRemark.value = ''
    uploadForce.value = false
    uploadFile.value = null
    await fetchData()
  } catch (e) {
    const msg = (e as Error).message
    toast?.(msg === '上传已取消' ? msg : msg, msg === '上传已取消' ? 'info' : 'error')
  } finally {
    uploading.value = false
    processing.value = false
    abortFn = null
  }
}

async function toggleActive(r: SingboxRelease) {
  try {
    await api.singbox.update(r.id, { is_active: !r.is_active })
    await fetchData()
  } catch (e) {
    toast?.((e as Error).message, 'error')
  }
}

async function removeRelease(r: SingboxRelease) {
  try {
    await api.singbox.remove(r.id)
    toast?.(t('common.deleted'), 'info')
    await fetchData()
  } catch (e) {
    toast?.((e as Error).message, 'error')
  }
}

function confirmDelete(el: Element, r: SingboxRelease) {
  popover?.show(el, t('files.deleteConfirm'), () => removeRelease(r))
}

function shortSha(s: string) {
  return s ? s.slice(0, 12) : '-'
}

onMounted(fetchData)
</script>

<template>
  <section class="kernel-panel">
    <div class="section-header">
      <div class="section-title">sing-box 内核管理 <span class="muted-text">windows/amd64 · stable/beta</span></div>
      <div class="section-actions">
        <button class="btn btn-secondary btn-sm" :disabled="loading" @click="fetchData">{{ t('common.refresh') }}</button>
        <button class="btn btn-primary btn-sm" @click="showUpload = !showUpload"><span>+</span> 上传内核</button>
      </div>
    </div>

    <div v-if="showUpload" class="upload-box">
      <div class="upload-grid">
        <div class="form-group">
          <label>内核文件 (.exe)</label>
          <input type="file" accept=".exe" class="form-control" :disabled="uploading" @change="onFileChange" />
        </div>
        <div class="form-group">
          <label>版本（如 1.12.0）</label>
          <input v-model="uploadVersion" class="form-control" :disabled="uploading" placeholder="1.12.0" />
        </div>
        <div class="form-group">
          <label>通道</label>
          <AppSelect
            v-model="uploadChannel"
            :options="channelOptions"
            :disabled="uploading"
            aria-label="通道"
            class="w-full"
          />
        </div>
        <div class="form-group">
          <label>{{ t('files.modal.remarks') }}</label>
          <input v-model="uploadRemark" class="form-control" :disabled="uploading" :placeholder="t('files.modal.remarksPlaceholder')" />
        </div>
      </div>
      <UploadProgressBar
        v-if="uploading"
        :percent="uploadProgress"
        :uploaded-bytes="uploadedBytes"
        :total-bytes="totalBytes"
      />
      <div v-if="processing && uploading" class="processing-hint">服务端校验入库中…请稍候</div>
      <div class="upload-foot">
        <label class="force-check"><input type="checkbox" v-model="uploadForce" :disabled="uploading" /> 同版本覆盖上传</label>
        <div class="foot-actions">
          <button v-if="uploading" class="btn btn-secondary btn-sm" @click="cancelUpload">{{ t('common.cancel') }}</button>
          <button class="btn btn-primary btn-sm" :disabled="uploading" @click="submitUpload">
            {{ uploading ? t('files.modal.distributingBtn', { pct: uploadProgress }) : t('files.modal.distributeBtn') }}
          </button>
        </div>
      </div>
      <div class="input-hint">自编译 exe 手动上传；同版本+通道重复上传需勾选覆盖。客户端按 channel 经 /api/singbox/manifest 匿名拉取。</div>
    </div>

    <div class="table-container">
      <table class="data-table desktop-table max-md:hidden">
        <thead>
          <tr>
            <th>ID</th>
            <th>版本</th>
            <th>通道</th>
            <th>SHA256</th>
            <th>大小</th>
            <th>状态</th>
            <th>备注</th>
            <th>{{ t('common.actions') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!releases.length">
            <td colspan="8" class="empty-cell">
              <EmptyState icon="search" title="暂无内核版本，请上传自编译 sing-box.exe" />
            </td>
          </tr>
          <tr v-for="r in releases" :key="r.id">
            <td>{{ r.id }}</td>
            <td><code>v{{ r.version }}</code> <span class="muted-text">{{ r.arch }}/{{ r.platform }}</span></td>
            <td>
              <span class="badge" :class="r.channel === 'stable' ? 'badge-tuic' : 'badge-vless'">{{ r.channel }}</span>
            </td>
            <td><code :title="r.sha256">{{ shortSha(r.sha256) }}</code></td>
            <td>{{ formatFileSize(r.size) }}</td>
            <td>
              <span v-if="r.is_active" class="text-[var(--accent-emerald)]">{{ t('files.statusActive') }}</span>
              <span v-else class="text-[var(--accent-rose)]">{{ t('files.statusInactive') }}</span>
            </td>
            <td>{{ r.remark || '-' }}</td>
            <td>
              <div class="row-actions">
                <button class="btn btn-secondary btn-sm" @click="toggleActive(r)">{{ r.is_active ? t('files.toggleInactive') : t('files.toggleActive') }}</button>
                <button class="btn btn-danger btn-sm" @click="confirmDelete($event.currentTarget as Element, r)">{{ t('common.delete') }}</button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
      <!-- 移动端卡片 (<768px) -->
      <div class="md:hidden p-3 flex flex-col gap-3">
        <EmptyState v-if="!releases.length" icon="search" title="暂无内核版本，请上传自编译 sing-box.exe" />
        <div v-for="r in releases" :key="'card-' + r.id" class="rounded-xl border border-glass bg-card p-3.5 flex flex-col gap-2">
          <div class="flex items-center justify-between gap-2">
            <span class="flex items-center gap-2 min-w-0"><code class="text-sm font-semibold">v{{ r.version }}</code><span class="text-muted text-xs">{{ r.arch }}/{{ r.platform }}</span><span class="badge" :class="r.channel === 'stable' ? 'badge-tuic' : 'badge-vless'">{{ r.channel }}</span></span>
            <span class="text-xs text-muted shrink-0">#{{ r.id }}</span>
          </div>
          <div class="flex flex-col gap-1 text-sm">
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">SHA256</span><code class="text-xs break-all text-right min-w-0" :title="r.sha256">{{ shortSha(r.sha256) }}</code></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">大小</span><span>{{ formatFileSize(r.size) }}</span></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">状态</span><span v-if="r.is_active" class="text-[var(--accent-emerald)]">{{ t('files.statusActive') }}</span><span v-else class="text-[var(--accent-rose)]">{{ t('files.statusInactive') }}</span></div>
            <div class="flex justify-between gap-2"><span class="text-muted text-xs shrink-0">备注</span><span class="break-all text-right min-w-0">{{ r.remark || '-' }}</span></div>
          </div>
          <div class="border-t border-glass pt-2.5 flex gap-2 flex-wrap">
            <button class="btn btn-secondary btn-sm" @click="toggleActive(r)">{{ r.is_active ? t('files.toggleInactive') : t('files.toggleActive') }}</button>
            <button class="btn btn-danger btn-sm" @click="confirmDelete($event.currentTarget as Element, r)">{{ t('common.delete') }}</button>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.kernel-panel {
  margin-top: 22px;
  border-top: 1px dashed var(--border-glass);
  padding-top: 18px;
}
.section-header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 10px;
  margin-bottom: 12px;
}
.section-title {
  font-size: 1rem;
  font-weight: 700;
}
.section-actions {
  display: flex;
  gap: 8px;
}
.upload-box {
  background: var(--bg-panel);
  border: 1px solid var(--border-glass);
  border-radius: var(--radius-lg);
  padding: 16px 18px;
  margin-bottom: 14px;
}
.upload-grid {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  gap: 12px;
}
.upload-foot {
  display: flex;
  justify-content: space-between;
  align-items: center;
  margin-top: 12px;
}
.foot-actions {
  display: flex;
  gap: 8px;
}
.force-check {
  font-size: 0.8rem;
  color: var(--text-muted);
  display: flex;
  align-items: center;
  gap: 6px;
}
.processing-hint {
  font-size: 0.78rem;
  color: var(--primary);
  margin-top: 8px;
}
.table-container {
  overflow: auto;
  border: 1px solid var(--border-glass);
  border-radius: var(--radius-md);
}
.input-hint {
  font-size: 0.72rem;
  color: var(--text-dim);
  margin-top: 8px;
}
@media (max-width: 900px) {
  .upload-grid {
    grid-template-columns: 1fr 1fr;
  }
}
@media (max-width: 580px) {
  .upload-grid {
    grid-template-columns: 1fr;
  }
}
</style>
