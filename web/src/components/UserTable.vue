<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Node, User } from '../types'
import IconButton from './IconButton.vue'
import LoadingSpinner from './LoadingSpinner.vue'
import EmptyState from './EmptyState.vue'
import AppIcon from './AppIcon.vue'
import { boundNodeCount } from '../utils'

const props = defineProps<{
  users: User[]
  totalCount: number
  loading: boolean
  allSelected: boolean
  selectedIds: Set<number>
  nodes: Node[]
  formatDownloadTime: (value?: string | null) => string
}>()

const emit = defineEmits<{
  (event: 'toggle-select', id: number): void
  (event: 'toggle-select-all'): void
  (event: 'copy-value', val: string, label: string): void
  (event: 'show-downloads', user: User): void
  (event: 'edit', user: User): void
  (event: 'credentials', user: User): void
  (event: 'delete-request', user: User, el: Element): void
  (event: 'row-contextmenu', e: MouseEvent, user: User): void
  (event: 'clear-search'): void
}>()

const { t } = useI18n()

function getNodeName(nodes: Node[], id: number) {
  const node = nodes.find((n) => n.id === id)
  return node?.node_name || node?.tag || `#${id}`
}

function getNodeProtocol(nodes: Node[], id: number) {
  const node = nodes.find((n) => n.id === id)
  return node?.protocol || ''
}

// 用户级没有单一 uuid/password（已收口到 Credential）：列表页只展示首个
// 授权投影实例的凭证材料供快速复制，全量以凭证弹窗为准。UUID 与密码必须
// 取自同一实例（同一凭证），否则多凭证用户会看到不配对的材料。
function firstEndpointUuid(user: User) {
  return user.endpoints?.find((ep) => ep.uuid)?.uuid || ''
}

function firstEndpointPassword(user: User) {
  const ep = user.endpoints?.find((e) => e.uuid)
  return ep?.password || ''
}

function avatarInitials(name: string) {
  const initials = name.trim().slice(0, 2).toUpperCase()
  return initials || '?'
}

interface BoundNodeItem {
  key: string
  name: string
  protocol: string
  primary: boolean
}

// 绑定节点浮层数据：优先 endpoints 投影，无投影时回落 node_ids；首项为主节点（星标）
function boundNodeItems(user: User): BoundNodeItem[] {
  if (user.endpoints && user.endpoints.length) {
    return user.endpoints.map((ep, idx) => ({
      key: `ep-${ep.id || idx}`,
      name: ep.tag || ep.node?.node_name || getNodeName(props.nodes, ep.node_id),
      protocol: (ep.node?.protocol || getNodeProtocol(props.nodes, ep.node_id) || '').toUpperCase(),
      primary: idx === 0,
    }))
  }
  return (user.node_ids || []).map((nid, idx) => ({
    key: `node-${nid}`,
    name: getNodeName(props.nodes, nid),
    protocol: getNodeProtocol(props.nodes, nid).toUpperCase(),
    primary: idx === 0,
  }))
}

// 绑定节点浮层：点击 pill 开关（同一时间只开一个），浮层右缘对齐 pill 中心向左展开
// 浮层 Teleport 到 body 并 fixed 定位，避免被表格容器的 overflow 裁剪；靠近视口底部时向上翻转
const openNodesUserId = ref<number | null>(null)
const nodesPopoverStyle = ref<Record<string, string>>({})

function toggleNodesPopover(id: number, event: MouseEvent) {
  if (openNodesUserId.value === id) {
    closeNodesPopover()
    return
  }
  openNodesUserId.value = id
  const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
  const width = 256
  const left = Math.max(8, Math.min(rect.left + rect.width / 2 - width, window.innerWidth - width - 8))
  nodesPopoverStyle.value =
    rect.bottom + 260 > window.innerHeight
      ? { left: `${left}px`, bottom: `${window.innerHeight - rect.top + 6}px` }
      : { left: `${left}px`, top: `${rect.bottom + 6}px` }
}

function closeNodesPopover() {
  openNodesUserId.value = null
  nodesPopoverStyle.value = {}
}

function onNodesPopoverScroll(e: Event) {
  if (e.target instanceof Element && e.target.closest('[data-nodes-popover]')) return
  closeNodesPopover()
}

function onDocumentPointerDown(e: MouseEvent) {
  if (openNodesUserId.value == null) return
  const target = e.target
  if (!(target instanceof Element) || !target.closest('[data-nodes-popover]')) closeNodesPopover()
}

function onDocumentKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape') closeNodesPopover()
}

onMounted(() => {
  document.addEventListener('mousedown', onDocumentPointerDown)
  document.addEventListener('keydown', onDocumentKeydown)
  window.addEventListener('scroll', onNodesPopoverScroll, true)
  window.addEventListener('resize', closeNodesPopover)
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocumentPointerDown)
  document.removeEventListener('keydown', onDocumentKeydown)
  window.removeEventListener('scroll', onNodesPopoverScroll, true)
  window.removeEventListener('resize', closeNodesPopover)
})

watch(
  () => props.users,
  (list) => {
    if (openNodesUserId.value != null && !list.some((u) => u.id === openNodesUserId.value)) {
      closeNodesPopover()
    }
  },
)

const someSelected = computed(() => props.users.some((u) => props.selectedIds.has(u.id)))

// 离开动画钩子：记录元素离开瞬间的几何尺寸与相对容器位移，保证表格其余行平滑滑向新位置 (FLIP)
function onBeforeLeave(el: Element) {
  const htmlEl = el as HTMLElement
  const rect = htmlEl.getBoundingClientRect()
  const parentRect = htmlEl.parentElement?.getBoundingClientRect()
  if (parentRect) {
    htmlEl.style.left = `${rect.left - parentRect.left}px`
    htmlEl.style.top = `${rect.top - parentRect.top}px`
    htmlEl.style.width = `${rect.width}px`
    htmlEl.style.height = `${rect.height}px`
  }
}
</script>

<template>
  <div class="bg-card border border-glass rounded-2xl overflow-hidden shadow-md">
    <div class="overflow-x-auto max-md:hidden" tabindex="0" role="region" :aria-label="t('users.headerTitle')">
      <table class="data-table">
        <thead>
          <tr>
            <th class="w-10">
              <input
                type="checkbox"
                :checked="allSelected"
                :indeterminate.prop="someSelected && !allSelected"
                :aria-label="t('users.selectAll')"
                @change="emit('toggle-select-all')"
              />
            </th>
            <th>{{ t('users.colName') }}</th>
            <th class="w-[240px]">{{ t('users.colCredentials') }}</th>
            <th class="w-[150px] text-center">{{ t('users.colBoundNodes') }}</th>
            <th class="w-[190px] text-center whitespace-nowrap">{{ t('users.colDownloads') }}</th>
            <th class="w-[148px] text-right">{{ t('users.colActions') }}</th>
          </tr>
        </thead>
        <tbody v-if="loading && !totalCount">
          <tr>
            <td :colspan="6" class="text-center">
              <LoadingSpinner :text="t('users.loadingData')" />
            </td>
          </tr>
        </tbody>
        <tbody v-else-if="!totalCount">
          <tr>
            <td colspan="6" class="text-center">
              <EmptyState icon="search" :title="t('users.emptyText')" />
            </td>
          </tr>
        </tbody>
        <tbody v-else-if="!users.length">
          <tr>
            <td colspan="6" class="text-center">
              <EmptyState icon="search" :title="t('users.noMatchingUsers')" :action-label="t('common.clearFilter')" @action="emit('clear-search')" />
            </td>
          </tr>
        </tbody>
        <TransitionGroup v-else tag="tbody" name="user-row" @before-leave="onBeforeLeave">
          <tr
            v-for="user in users"
            :key="user.id"
            :class="selectedIds.has(user.id) ? 'bg-primary/5 shadow-[inset_2px_0_0_0_var(--primary)]' : ''"
            @contextmenu.prevent="emit('row-contextmenu', $event, user)"
          >
            <td class="text-center">
              <input
                type="checkbox"
                :checked="selectedIds.has(user.id)"
                :aria-label="user.name"
                @change="emit('toggle-select', user.id)"
              />
            </td>
            <td>
              <div class="flex items-center gap-3">
                <div
                  class="w-8 h-8 rounded-full bg-soft border border-glass flex items-center justify-center font-mono text-[11px] shrink-0 transition-colors"
                  :class="selectedIds.has(user.id) ? 'text-primary border-primary/40 bg-primary/10' : 'text-muted'"
                >
                  {{ avatarInitials(user.name) }}
                </div>
                <div class="min-w-0">
                  <div class="font-medium text-main truncate max-w-[220px]" :title="user.name">{{ user.name }}</div>
                  <div v-if="user.remark" class="text-xs text-muted truncate max-w-[220px]" :title="user.remark">{{ user.remark }}</div>
                </div>
              </div>
            </td>
            <td>
              <template v-if="firstEndpointUuid(user)">
                <div class="flex flex-col gap-1 items-start">
                  <button
                    type="button"
                    class="group/chip inline-flex items-center gap-1.5 px-2 py-0.5 rounded bg-input border border-glass font-mono text-[11px] text-muted cursor-pointer transition-colors hover:border-primary hover:text-primary"
                    :title="t('users.copyUuidTitle')"
                    @click.stop="emit('copy-value', firstEndpointUuid(user), 'UUID')"
                  >
                    <span class="text-dim shrink-0">UUID</span>
                    <span class="truncate max-w-[150px]">{{ firstEndpointUuid(user) }}</span>
                    <AppIcon name="copy" :size="11" class="shrink-0 opacity-0 group-hover/chip:opacity-100 transition-opacity" />
                  </button>
                  <button
                    v-if="firstEndpointPassword(user)"
                    type="button"
                    class="group/chip inline-flex items-center gap-1.5 px-2 py-0.5 rounded bg-input border border-glass font-mono text-[11px] text-muted cursor-pointer transition-colors hover:border-primary hover:text-primary"
                    :title="t('users.copyPwdTitle')"
                    @click.stop="emit('copy-value', firstEndpointPassword(user), 'PWD')"
                  >
                    <span class="text-dim shrink-0">PWD</span>
                    <span class="truncate max-w-[150px]">{{ firstEndpointPassword(user) }}</span>
                    <AppIcon name="copy" :size="11" class="shrink-0 opacity-0 group-hover/chip:opacity-100 transition-opacity" />
                  </button>
                  <span v-else class="inline-flex items-center gap-1.5 px-2 py-0.5 rounded bg-input border border-glass font-mono text-[11px] text-dim">
                    <span class="shrink-0">PWD</span><span>-</span>
                  </span>
                </div>
              </template>
              <span v-else class="font-mono text-[11px] text-dim">—</span>
            </td>
            <td class="text-center">
              <div v-if="boundNodeCount(user) > 0" class="relative inline-block" data-nodes-popover>
                <button
                  type="button"
                  class="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-soft border border-glass text-main text-[13px] whitespace-nowrap cursor-pointer transition-colors hover:border-primary/50"
                  :class="openNodesUserId === user.id ? 'border-primary/50 bg-primary/10' : ''"
                  :aria-expanded="openNodesUserId === user.id"
                  aria-haspopup="dialog"
                  @click.stop="toggleNodesPopover(user.id, $event)"
                >
                  <span>{{ t('users.boundNodesCount', { count: boundNodeCount(user) }) }}</span>
                  <span class="text-muted text-[10px] leading-none transition-transform" :class="openNodesUserId === user.id ? 'rotate-180' : ''">▾</span>
                </button>
                <Teleport to="body">
                <div
                  v-if="openNodesUserId === user.id"
                  data-nodes-popover
                  role="dialog"
                  :aria-label="t('users.boundNodesTitle', { count: boundNodeCount(user) })"
                  class="fixed w-64 bg-elevated border border-glass rounded-xl shadow-lg p-2 z-[100] text-left"
                  :style="nodesPopoverStyle"
                >
                  <div class="px-2 py-1 mb-1 border-b border-glass flex items-center justify-between gap-2 font-mono text-[11px] text-dim">
                    <span class="whitespace-nowrap">{{ t('users.boundNodesTitle', { count: boundNodeCount(user) }) }}</span>
                    <span class="whitespace-nowrap shrink-0">{{ t('users.primaryFirst') }}</span>
                  </div>
                  <div class="flex flex-col gap-0.5 max-h-[180px] overflow-y-auto">
                    <div
                      v-for="item in boundNodeItems(user)"
                      :key="item.key"
                      class="flex items-center gap-1.5 px-2 py-1.5 rounded text-[13px]"
                      :class="item.primary ? 'bg-soft' : 'hover:bg-soft'"
                    >
                      <span v-if="item.primary" class="w-3.5 shrink-0 text-center text-amber leading-none" :title="t('users.form.primaryNodeBadge')">★</span>
                      <span v-else class="w-3.5 shrink-0" />
                      <span class="flex-1 min-w-0 overflow-hidden text-ellipsis whitespace-nowrap text-main" :title="item.name">{{ item.name }}</span>
                      <span v-if="item.protocol" class="font-mono text-[11px] font-medium text-accent-cyan shrink-0">{{ item.protocol }}</span>
                    </div>
                  </div>
                </div>
                </Teleport>
              </div>
              <span v-else class="text-dim text-[13px]">{{ t('users.unbound') }}</span>
            </td>
            <td class="text-center whitespace-nowrap">
              <button
                type="button"
                class="inline-flex flex-col items-center gap-0.5 border-0 bg-transparent text-main cursor-pointer text-[13px] transition-colors hover:text-primary"
                :title="t('users.viewDownloadHistory')"
                @click.stop="emit('show-downloads', user)"
              >
                <span>{{ formatDownloadTime(user.last_download_at) }}</span>
                <span class="text-dim font-mono text-[11px]">{{ t('users.downloadCount', { count: user.download_count || 0 }) }}</span>
              </button>
            </td>
            <td class="text-right">
              <div class="flex gap-1 justify-end flex-nowrap">
                <IconButton icon="edit" :tip="t('users.basicInfoTip')" variant="ghost" @click="emit('edit', user)" />
                <IconButton :tip="t('users.credentials.actionTip')" variant="ghost" @click="emit('credentials', user)">
                  <svg
                    xmlns="http://www.w3.org/2000/svg"
                    width="14"
                    height="14"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    stroke-width="2"
                    stroke-linecap="round"
                    stroke-linejoin="round"
                  >
                    <circle cx="8" cy="15" r="4"></circle>
                    <path d="m10.85 12.15 8.5-8.5"></path>
                    <path d="m18 5 2 2"></path>
                    <path d="m15 8 2 2"></path>
                  </svg>
                </IconButton>
                <IconButton
                  :tip="t('users.moreActions')"
                  variant="ghost"
                  @click.stop="emit('row-contextmenu', $event, user)"
                >
                  <svg xmlns="http://www.w3.org/2000/svg" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
                    <circle cx="12" cy="5" r="1.5" />
                    <circle cx="12" cy="12" r="1.5" />
                    <circle cx="12" cy="19" r="1.5" />
                  </svg>
                </IconButton>
                <IconButton
                  icon="delete"
                  :tip="t('common.delete')"
                  variant="danger"
                  @click="emit('delete-request', user, $event.currentTarget as Element)"
                />
              </div>
            </td>
          </tr>
        </TransitionGroup>
      </table>
    </div>
    <!-- 移动端卡片 (<768px)：绑定节点改为卡内内联列表，不复刻桌面 Popover（Teleport 双渲染） -->
    <div class="md:hidden p-3 flex flex-col gap-3">
      <LoadingSpinner v-if="loading && !totalCount" :text="t('users.loadingData')" />
      <EmptyState v-else-if="!totalCount" icon="search" :title="t('users.emptyText')" />
      <EmptyState v-else-if="!users.length" icon="search" :title="t('users.noMatchingUsers')" :action-label="t('common.clearFilter')" @action="emit('clear-search')" />
      <template v-else>
        <label class="flex items-center gap-2.5 px-1 py-1 text-sm text-muted cursor-pointer">
          <input
            type="checkbox"
            :checked="allSelected"
            :indeterminate.prop="someSelected && !allSelected"
            :aria-label="t('users.selectAll')"
            @change="emit('toggle-select-all')"
          />
          <span>{{ t('users.selectAll') }}</span>
        </label>
        <div
          v-for="user in users"
          :key="'card-' + user.id"
          class="rounded-xl border border-glass bg-soft/60 p-3 flex flex-col gap-2.5"
          :class="selectedIds.has(user.id) ? 'border-primary/50 bg-primary/5' : ''"
          @contextmenu.prevent="emit('row-contextmenu', $event, user)"
        >
          <label class="flex items-center gap-2.5 cursor-pointer min-h-11">
            <input
              type="checkbox"
              :checked="selectedIds.has(user.id)"
              :aria-label="user.name"
              @change="emit('toggle-select', user.id)"
            />
            <span class="w-8 h-8 rounded-full bg-soft border border-glass flex items-center justify-center font-mono text-[11px] shrink-0" :class="selectedIds.has(user.id) ? 'text-primary border-primary/40 bg-primary/10' : 'text-muted'">{{ avatarInitials(user.name) }}</span>
            <span class="flex-1 min-w-0">
              <span class="block font-medium text-main text-sm truncate" :title="user.name">{{ user.name }}</span>
              <span v-if="user.remark" class="block text-xs text-muted truncate" :title="user.remark">{{ user.remark }}</span>
            </span>
          </label>
          <div v-if="firstEndpointUuid(user)" class="flex flex-col gap-1 items-start">
            <button type="button" class="inline-flex items-center gap-1.5 px-2 py-1 rounded bg-input border border-glass font-mono text-[11px] text-muted" :title="t('users.copyUuidTitle')" @click.stop="emit('copy-value', firstEndpointUuid(user), 'UUID')">
              <span class="text-dim shrink-0">UUID</span><span class="truncate max-w-[190px]">{{ firstEndpointUuid(user) }}</span>
            </button>
            <button v-if="firstEndpointPassword(user)" type="button" class="inline-flex items-center gap-1.5 px-2 py-1 rounded bg-input border border-glass font-mono text-[11px] text-muted" :title="t('users.copyPwdTitle')" @click.stop="emit('copy-value', firstEndpointPassword(user), 'PWD')">
              <span class="text-dim shrink-0">PWD</span><span class="truncate max-w-[190px]">{{ firstEndpointPassword(user) }}</span>
            </button>
          </div>
          <div>
            <div class="text-muted text-xs mb-1">{{ t('users.colBoundNodes') }}</div>
            <div v-if="boundNodeItems(user).length" class="flex flex-wrap gap-1.5">
              <span v-for="item in boundNodeItems(user)" :key="item.key" class="inline-flex items-center gap-1 px-2 py-0.5 rounded-full bg-elevated border border-glass text-xs" :class="item.primary ? 'border-primary/40' : ''">
                <span v-if="item.primary" class="text-amber leading-none" :title="t('users.form.primaryNodeBadge')">★</span>
                <span class="max-w-[180px] truncate" :title="item.name">{{ item.name }}</span>
                <span v-if="item.protocol" class="font-mono text-[11px] text-accent-cyan">{{ item.protocol }}</span>
              </span>
            </div>
            <span v-else class="text-dim text-sm">{{ t('users.unbound') }}</span>
          </div>
          <button type="button" class="self-start inline-flex flex-col items-start gap-0.5 bg-transparent border-0 text-main text-sm p-0" :title="t('users.viewDownloadHistory')" @click.stop="emit('show-downloads', user)">
            <span>{{ formatDownloadTime(user.last_download_at) }}</span>
            <span class="text-dim font-mono text-[11px]">{{ t('users.downloadCount', { count: user.download_count || 0 }) }}</span>
          </button>
          <div class="flex gap-1 flex-wrap justify-end border-t border-glass pt-2">
            <IconButton icon="edit" :tip="t('users.basicInfoTip')" variant="ghost" @click="emit('edit', user)" />
            <IconButton :tip="t('users.credentials.actionTip')" variant="ghost" @click="emit('credentials', user)">
              <svg xmlns="http://www.w3.org/2000/svg" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="8" cy="15" r="4"></circle><path d="m10.85 12.15 8.5-8.5"></path><path d="m18 5 2 2"></path><path d="m15 8 2 2"></path></svg>
            </IconButton>
            <IconButton :tip="t('users.moreActions')" variant="ghost" @click.stop="emit('row-contextmenu', $event, user)">
              <svg xmlns="http://www.w3.org/2000/svg" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="5" r="1.5" /><circle cx="12" cy="12" r="1.5" /><circle cx="12" cy="19" r="1.5" /></svg>
            </IconButton>
            <IconButton icon="delete" :tip="t('common.delete')" variant="danger" @click="emit('delete-request', user, $event.currentTarget as Element)" />
          </div>
        </div>
      </template>
    </div>
    <div class="px-4 py-3 border-t border-glass flex flex-wrap items-center justify-between gap-2 text-xs text-dim">
      <span>{{ t('users.footerSummary', { total: totalCount, shown: users.length }) }}</span>
      <span>{{ t('users.footerHint') }}</span>
    </div>
  </div>
</template>

<style scoped>
/* 固定列宽对齐设计定义（checkbox 40 / credentials 240 / bound 150 / downloads 190 / actions 148，用户列吃剩余宽度）；
   窄屏保留 auto 布局 + 全局 min-width 横向滚动，避免用户列被挤压重叠 */
@media (min-width: 1024px) {
  .data-table {
    table-layout: fixed;
  }
}

/* 桌面端紧凑列内边距，确保 1280px 视口完整展示 Actions 操作列 */
.data-table th,
.data-table td {
  padding-left: 10px;
  padding-right: 10px;
}
</style>
