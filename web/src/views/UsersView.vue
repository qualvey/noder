<script setup lang="ts">
// 用户管理：表格 / 全选批量删除 / 右键复制订阅链接 + 下载配置包（新增/编辑表单在 UserFormModal 组件）
import { computed, inject, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { Node, User, UserDownload } from '../types'
import UserFormModal from '../components/UserFormModal.vue'
import UserCredentialsModal from '../components/UserCredentialsModal.vue'
import TemplateBranchModal from '../components/TemplateBranchModal.vue'
import ContextMenu from '../components/ContextMenu.vue'
import UserDownloadHistoryModal from '../components/UserDownloadHistoryModal.vue'
import UserTable from '../components/UserTable.vue'
import { ToastKey, PopoverKey, MetricsKey } from '../injectionKeys'
import { useFuzzySearch } from '../composables'
import { useUserCopyActions } from '../composables/useUserCopyActions'

const { t, locale } = useI18n()
const toast = inject(ToastKey)
const popover = inject(PopoverKey)
const updateMetrics = inject(MetricsKey)

const users = ref<User[]>([])
const nodes = ref<Node[]>([])
const selected = ref<Set<number>>(new Set())
const showModal = ref(false)
const editingUser = ref<User | null>(null)
const ctxMenu = ref<{ x: number; y: number; user: User } | null>(null)
const downloading = ref<string | null>(null) // waiting 页文案；null=不显示
const loading = ref(true)
const downloadHistoryUser = ref<User | null>(null)
const downloadHistory = ref<UserDownload[]>([])
const loadingDownloadHistory = ref(false)
const showTemplateBranchModal = ref(false)
const credentialsUser = ref<User | null>(null)

// 右键菜单 / 移动端操作按钮：复制订阅链接
function onRowContextMenu(e: MouseEvent, user: User) {
  e.preventDefault()
  e.stopPropagation() // 避免被 ContextMenu 的文档级 contextmenu 监听立即关闭
  let x = e.clientX
  let y = e.clientY
  if (!x && !y && e.currentTarget instanceof Element) {
    const rect = e.currentTarget.getBoundingClientRect()
    x = rect.right
    y = rect.bottom
  }
  ctxMenu.value = { x, y, user }
}

function closeCtxMenu() {
  ctxMenu.value = null
}

const { copyValue, ctxMenuItems } = useUserCopyActions(
  ctxMenu,
  closeCtxMenu,
  openTemplateBranchModal,
)

function requestDeleteUser(user: User, el: Element) {
  popover?.show(el, t('users.deleteConfirm'), () => removeUser(user.id))
}

function formatDownloadTime(value?: string | null) {
  if (!value) return t('users.noDownloads')
  return new Intl.DateTimeFormat(locale.value, { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(value))
}

async function showDownloadHistory(user: User) {
  downloadHistoryUser.value = user
  downloadHistory.value = []
  loadingDownloadHistory.value = true
  try {
    downloadHistory.value = await api.users.downloads(user.id)
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    loadingDownloadHistory.value = false
  }
}

function openTemplateBranchModal() {
  closeCtxMenu()
  showTemplateBranchModal.value = true
}

async function fetchData(silent = false) {
  if (!silent && !users.value.length) {
    loading.value = true
  }
  try {
    const [u, n] = await Promise.all([api.users.list(), api.nodes.list()])
    users.value = u
    nodes.value = n
    updateMetrics?.(n.length, u.length)
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    loading.value = false
  }
}

function openCreate() {
  editingUser.value = null
  showModal.value = true
}

function openEdit(u: User) {
  editingUser.value = u
  showModal.value = true
}

function openCredentials(u: User) {
  credentialsUser.value = u
}

async function removeUser(id: number) {
  const prevUsers = [...users.value]
  // 乐观更新：直接从视图列表中剔除，触发 FLIP 平滑过渡与位移动画
  users.value = users.value.filter((u) => u.id !== id)
  if (selected.value.has(id)) {
    const s = new Set(selected.value)
    s.delete(id)
    selected.value = s
  }
  updateMetrics?.(nodes.value.length, users.value.length)

  try {
    await api.users.remove(id)
    toast?.(t('users.deleted'))
    // 静默对齐后端最新数据，不触发全屏 loading 闪烁
    await fetchData(true)
  } catch (e) {
    // 异常时优雅回滚
    users.value = prevUsers
    updateMetrics?.(nodes.value.length, prevUsers.length)
    toast?.((e as Error).message, 'error')
  }
}

function lookupNodeName(id: number) {
  const node = nodes.value.find((n) => n.id === id)
  return node?.node_name || node?.tag || `#${id}`
}

const { searchQuery, filteredItems: filteredUsers, clear: clearSearch } = useFuzzySearch(users, (u) => [
  u.name,
  u.remark,
  u.token,
  ...(u.endpoints || []).flatMap((ep) => [ep.uuid || '', ep.password || '']),
  u.is_active ? t('common.enabled') : t('common.disabled'),
  ...(u.endpoints || []).map((ep) => ep.tag || ep.node?.node_name || lookupNodeName(ep.node_id)),
  ...(u.node_ids || []).map((id) => lookupNodeName(id)),
])

const isAllFilteredSelected = computed(() => {
  if (!filteredUsers.value.length) return false
  return filteredUsers.value.every((u) => selected.value.has(u.id))
})

function toggleSelect(id: number) {
  const s = new Set(selected.value)
  if (s.has(id)) s.delete(id)
  else s.add(id)
  selected.value = s
}

function toggleSelectAll() {
  const s = new Set(selected.value)
  if (isAllFilteredSelected.value) {
    for (const u of filteredUsers.value) {
      s.delete(u.id)
    }
  } else {
    for (const u of filteredUsers.value) {
      s.add(u.id)
    }
  }
  selected.value = s
}

function bulkDelete(e: MouseEvent) {
  const count = selected.value.size
  if (!count) return
  popover?.show(e.currentTarget as Element, t('users.bulkDeleteConfirm', { count }), async () => {
    const idsToDelete = Array.from(selected.value)
    const prevUsers = [...users.value]

    // 乐观更新：批量从视图平滑移除
    users.value = users.value.filter((u) => !selected.value.has(u.id))
    selected.value = new Set()
    updateMetrics?.(nodes.value.length, users.value.length)

    try {
      for (const id of idsToDelete) {
        try {
          await api.users.remove(id)
        } catch {
          /* 继续 */
        }
      }
      toast?.(t('users.bulkDeleteSuccess', { count }))
      await fetchData(true)
    } catch {
      users.value = prevUsers
      updateMetrics?.(nodes.value.length, prevUsers.length)
    }
  })
}

onMounted(() => fetchData())
</script>

<template>
  <section class="tab-content users-tab">
    <div class="section-header">
      <div class="section-title">{{ t('users.headerTitle') }}</div>
      <div class="flex gap-3 items-center flex-wrap">
        <SearchInput
          v-model="searchQuery"
          :placeholder="t('users.searchPlaceholder')"
          :total-count="users.length"
          :filtered-count="filteredUsers.length"
          :disabled="!users.length"
        />
        <button v-if="selected.size" class="btn btn-danger btn-sm inline-flex items-center gap-1" @click="bulkDelete">
          <svg xmlns="http://www.w3.org/2000/svg" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="3 6 5 6 21 6"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/><line x1="10" y1="11" x2="10" y2="17"/><line x1="14" y1="11" x2="14" y2="17"/></svg>
          {{ t('users.bulkDelete', { count: selected.size }) }}
        </button>
        <button class="btn btn-primary" @click="openCreate">
          <span class="text-[1.1rem] leading-none">+</span> {{ t('users.addUser') }}
        </button>
      </div>
    </div>

    <UserTable
      :users="filteredUsers"
      :total-count="users.length"
      :loading="loading"
      :all-selected="isAllFilteredSelected"
      :selected-ids="selected"
      :nodes="nodes"
      :format-download-time="formatDownloadTime"
      @toggle-select="toggleSelect"
      @toggle-select-all="toggleSelectAll"
      @copy-value="copyValue"
      @show-downloads="showDownloadHistory"
      @edit="openEdit"
      @credentials="openCredentials"
      @delete-request="requestDeleteUser"
      @row-contextmenu="onRowContextMenu"
      @clear-search="clearSearch"
    />
  </section>

  <UserFormModal :open="showModal" :editing="editingUser" :nodes="nodes" @close="showModal = false"
    @saved="() => fetchData(true)" />

  <UserCredentialsModal :open="!!credentialsUser" :user="credentialsUser" :nodes="nodes"
    @close="credentialsUser = null" @updated="() => fetchData(true)" />

  <TemplateBranchModal :open="showTemplateBranchModal" @close="showTemplateBranchModal = false" />

  <ContextMenu v-if="ctxMenu" :x="ctxMenu.x" :y="ctxMenu.y" :title="ctxMenu.user.name" :items="ctxMenuItems()"
    @close="closeCtxMenu" />

  <UserDownloadHistoryModal
    :user="downloadHistoryUser"
    :history="downloadHistory"
    :loading="loadingDownloadHistory"
    :format-time="formatDownloadTime"
    @close="downloadHistoryUser = null"
  />

  <!-- ZIP 生成等待页 -->
  <div v-if="downloading" class="download-waiting">
    <div class="waiting-box">
      <div class="waiting-spinner"></div>
      <div class="waiting-text">{{ downloading }}</div>
      <div class="text-xs text-muted">配置渲染需要一点时间，请稍候</div>
    </div>
  </div>
</template>
