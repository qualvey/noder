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
import AppSelect, { type AppSelectOption } from '../components/AppSelect.vue'
import { ToastKey, PopoverKey, MetricsKey } from '../injectionKeys'
import { useFuzzySearch } from '../composables'
import { useUserCopyActions } from '../composables/useUserCopyActions'
import { boundNodeCount } from '../utils'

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
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return t('users.noDownloads')
  const time = new Intl.DateTimeFormat(locale.value, { hour: '2-digit', minute: '2-digit', hour12: false }).format(d)
  const now = new Date()
  const startOfDay = (x: Date) => new Date(x.getFullYear(), x.getMonth(), x.getDate()).getTime()
  const dayDiff = Math.round((startOfDay(now) - startOfDay(d)) / 86400000)
  if (dayDiff === 0) return t('users.todayAt', { time })
  if (dayDiff === 1) return t('users.yesterdayAt', { time })
  return new Intl.DateTimeFormat(locale.value, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false }).format(d)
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

const { searchQuery, filteredItems: searchedUsers, clear: clearSearch } = useFuzzySearch(users, (u) => [
  u.name,
  u.remark,
  u.token,
  ...(u.endpoints || []).flatMap((ep) => [ep.uuid || '', ep.password || '']),
  ...(u.endpoints || []).map((ep) => ep.tag || ep.node?.node_name || lookupNodeName(ep.node_id)),
  ...(u.node_ids || []).map((id) => lookupNodeName(id)),
])

// 绑定筛选 + 排序：最终设计（.stitch 设计稿 final）以已绑定/未绑定替代已作废的用户级状态口径
type BindingFilter = 'all' | 'bound' | 'unbound'
type UserSort = 'recent' | 'downloads' | 'name'
const bindingFilter = ref<BindingFilter>('all')
const sortBy = ref<UserSort>('recent')
const sortOptions = computed<AppSelectOption<UserSort>[]>(() => [
  { value: 'recent', label: t('users.sortRecent'), icon: 'clock' },
  { value: 'downloads', label: t('users.sortDownloads'), icon: 'download' },
  { value: 'name', label: t('users.sortName'), icon: 'sort-name' },
])
const bindingChips = computed<{ value: BindingFilter; label: string }[]>(() => [
  { value: 'all', label: t('users.filterAll') },
  { value: 'bound', label: t('users.filterBound') },
  { value: 'unbound', label: t('users.filterUnbound') },
])

const visibleUsers = computed<User[]>(() => {
  const filtered = searchedUsers.value.filter((u) => {
    if (bindingFilter.value === 'bound') return boundNodeCount(u) > 0
    if (bindingFilter.value === 'unbound') return boundNodeCount(u) === 0
    return true
  })
  const sorted = [...filtered]
  if (sortBy.value === 'name') {
    sorted.sort((a, b) => a.name.localeCompare(b.name, locale.value))
  } else if (sortBy.value === 'downloads') {
    sorted.sort((a, b) => (b.download_count || 0) - (a.download_count || 0)
      || (b.last_download_at || '').localeCompare(a.last_download_at || ''))
  } else {
    sorted.sort((a, b) => (b.last_download_at || '').localeCompare(a.last_download_at || ''))
  }
  return sorted
})

// 统计卡口径基于全量用户（非筛选结果）：总数 = 已绑定 + 未绑定；绑定关系 = 各用户绑定节点数之和
const userStats = computed(() => {
  const bound = users.value.filter((u) => boundNodeCount(u) > 0).length
  const bindings = users.value.reduce((sum, u) => sum + boundNodeCount(u), 0)
  return {
    total: users.value.length,
    bound,
    unbound: users.value.length - bound,
    bindings,
    bindingsAvg: users.value.length ? (bindings / users.value.length).toFixed(1) : '0.0',
  }
})

function clearFilters() {
  clearSearch()
  bindingFilter.value = 'all'
}

function clearSelection() {
  selected.value = new Set()
}

const isAllFilteredSelected = computed(() => {
  if (!visibleUsers.value.length) return false
  return visibleUsers.value.every((u) => selected.value.has(u.id))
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
    for (const u of visibleUsers.value) {
      s.delete(u.id)
    }
  } else {
    for (const u of visibleUsers.value) {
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
    <div class="flex flex-col gap-4">
      <!-- 页头：标题 + 说明，右侧仅新增 CTA -->
      <div class="flex items-start justify-between gap-3 flex-wrap">
        <div>
          <h1 class="text-xl font-semibold tracking-tight text-main">{{ t('users.headerTitle') }}</h1>
          <p class="text-sm text-muted mt-1">{{ t('users.subtitle') }}</p>
        </div>
        <button
          type="button"
          class="bg-primary hover:bg-primary-hover text-white font-semibold rounded-lg px-4 h-9 inline-flex items-center gap-1.5 text-sm transition-colors"
          @click="openCreate"
        >
          <span class="text-base leading-none">+</span> {{ t('users.addUser') }}
        </button>
      </div>

      <!-- 统计行：由全量用户数据派生（总数 = 已绑定 + 未绑定；含绑定关系总量） -->
      <div class="grid grid-cols-2 lg:grid-cols-4 gap-4">
        <div class="bg-card border border-glass rounded-2xl p-4">
          <div class="text-sm text-muted">{{ t('users.statTotal') }}</div>
          <div class="text-2xl font-semibold tracking-tight text-main mt-2">{{ userStats.total }}</div>
          <div class="font-mono text-[11px] text-dim mt-1">{{ t('users.statTotalHint') }}</div>
        </div>
        <div class="bg-card border border-glass rounded-2xl p-4">
          <div class="text-sm text-muted">{{ t('users.statBound') }}</div>
          <div class="text-2xl font-semibold tracking-tight text-main mt-2">{{ userStats.bound }}</div>
          <div class="font-mono text-[11px] text-dim mt-1">{{ t('users.statBoundHint') }}</div>
        </div>
        <div class="bg-card border border-glass rounded-2xl p-4">
          <div class="text-sm text-muted">{{ t('users.statUnbound') }}</div>
          <div class="text-2xl font-semibold tracking-tight text-main mt-2">{{ userStats.unbound }}</div>
          <div class="font-mono text-[11px] text-dim mt-1">{{ t('users.statUnboundHint') }}</div>
        </div>
        <div class="bg-card border border-glass rounded-2xl p-4">
          <div class="text-sm text-muted">{{ t('users.statBindings') }}</div>
          <div class="text-2xl font-semibold tracking-tight text-main mt-2">{{ userStats.bindings }}</div>
          <div class="font-mono text-[11px] text-dim mt-1">{{ t('users.statBindingsHint', { avg: userStats.bindingsAvg }) }}</div>
        </div>
      </div>

      <!-- 工具栏：模糊搜索 + 绑定筛选 + 排序 -->
      <div class="bg-card border border-glass rounded-2xl p-3 flex flex-wrap items-center gap-3">
        <SearchInput
          v-model="searchQuery"
          class="flex-1 min-w-[220px] max-w-md"
          :placeholder="t('users.searchPlaceholder')"
          :total-count="users.length"
          :filtered-count="visibleUsers.length"
          :disabled="!users.length"
        />
        <div class="bg-input border border-glass rounded-full p-0.5 flex items-center gap-1 mx-auto">
          <button
            v-for="chip in bindingChips"
            :key="chip.value"
            type="button"
            :aria-pressed="bindingFilter === chip.value"
            class="px-3 h-7 rounded-full text-[13px] border border-transparent transition-colors"
            :class="bindingFilter === chip.value ? 'bg-primary/15 text-primary border-primary/30 font-medium' : 'text-muted hover:text-main'"
            @click="bindingFilter = chip.value"
          >
            {{ chip.label }}
          </button>
        </div>
        <div class="flex flex-wrap items-center gap-3 ml-auto">
          <AppSelect
            v-model="sortBy"
            :options="sortOptions"
            :prefix="t('users.sortLabel')"
            :aria-label="t('users.sortLabel')"
            menu-min-width="220px"
          />
          <span class="text-sm text-dim whitespace-nowrap">{{ t('users.showingCount', { shown: visibleUsers.length, total: users.length }) }}</span>
        </div>
      </div>

      <!-- 批量操作条：有选中项时出现在工具栏与表格之间 -->
      <div v-if="selected.size" class="bg-elevated border border-glass rounded-2xl px-4 py-2.5 flex items-center justify-between gap-3 shadow-lg">
        <div class="flex items-center gap-2 text-sm font-medium text-main">
          <span class="w-2 h-2 rounded-full bg-primary shrink-0" />
          {{ t('users.selectedCount', { count: selected.size }) }}
        </div>
        <div class="flex items-center gap-2.5">
          <button
            type="button"
            class="px-3 h-8 rounded-lg border border-rose/40 bg-rose/10 text-rose hover:bg-rose/20 text-[13px] font-medium inline-flex items-center gap-1.5 transition-colors"
            @click="bulkDelete"
          >
            <svg xmlns="http://www.w3.org/2000/svg" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><polyline points="3 6 5 6 21 6"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/><line x1="10" y1="11" x2="10" y2="17"/><line x1="14" y1="11" x2="14" y2="17"/></svg>
            {{ t('users.bulkDelete', { count: selected.size }) }}
          </button>
          <button type="button" class="px-3 h-8 rounded-lg text-muted hover:text-main hover:bg-soft text-[13px] transition-colors" @click="clearSelection">
            {{ t('users.clearSelection') }}
          </button>
        </div>
      </div>

    <UserTable
      :users="visibleUsers"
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
      @clear-search="clearFilters"
    />
    </div>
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
