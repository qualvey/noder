<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import type { Node, User } from '../types'
import IconButton from './IconButton.vue'
import LoadingSpinner from './LoadingSpinner.vue'
import EmptyState from './EmptyState.vue'

defineProps<{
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
  <div class="table-container" tabindex="0" role="region" :aria-label="t('users.headerTitle')">
    <table class="data-table">
      <thead>
        <tr>
          <th class="w-10">
            <input type="checkbox" :checked="allSelected" @change="emit('toggle-select-all')" />
          </th>
          <th>{{ t('users.colName') }}</th>
          <th>{{ t('users.colCredentials') }}</th>
          <th>{{ t('users.colBoundNodes') }}</th>
          <th>{{ t('users.colStatus') }}</th>
          <th>{{ t('users.colDownloads') }}</th>
          <th>{{ t('users.colActions') }}</th>
        </tr>
      </thead>
      <tbody v-if="loading && !totalCount">
        <tr>
          <td :colspan="7" class="text-center">
            <LoadingSpinner :text="t('users.loadingData')" />
          </td>
        </tr>
      </tbody>
      <tbody v-else-if="!totalCount">
        <tr>
          <td colspan="7" class="text-center">
            <EmptyState icon="search" :title="t('users.emptyText')" />
          </td>
        </tr>
      </tbody>
      <tbody v-else-if="!users.length">
        <tr>
          <td colspan="7" class="text-center">
            <EmptyState icon="search" :title="t('users.noMatchingUsers')" :action-label="t('common.clearFilter')" @action="emit('clear-search')" />
          </td>
        </tr>
      </tbody>
      <TransitionGroup v-else tag="tbody" name="user-row" @before-leave="onBeforeLeave">
        <tr v-for="user in users" :key="user.id" @contextmenu.prevent="emit('row-contextmenu', $event, user)">
          <td class="text-center">
            <input type="checkbox" :checked="selectedIds.has(user.id)" @change="emit('toggle-select', user.id)" />
          </td>
          <td>
            <div class="font-medium">{{ user.name }}</div>
            <div v-if="user.remark" class="text-xs text-muted mt-0.5">{{ user.remark }}</div>
          </td>
          <td>
            <div
              v-if="firstEndpointUuid(user)"
              class="cursor-pointer py-px flex items-center gap-1.5 select-none whitespace-nowrap group/copy"
              :title="t('users.copyUuidTitle')"
              @click.stop="emit('copy-value', firstEndpointUuid(user), 'UUID')"
            >
              <span class="text-[0.7rem] font-bold text-muted w-8 shrink-0">UUID</span>
              <code class="clickable-code font-mono text-[0.76rem] whitespace-nowrap max-w-[136px] truncate px-[6px] py-0.5 rounded bg-[var(--bg-soft)] border border-glass text-[var(--text-main)] transition-all duration-150 group-hover/copy:text-primary group-hover/copy:border-primary group-hover/copy:bg-[var(--bg-hover)]">{{ firstEndpointUuid(user) }}</code>
            </div>
            <div v-else class="py-px flex items-center gap-1.5 select-none whitespace-nowrap opacity-60">
              <span class="text-[0.7rem] font-bold text-muted w-8 shrink-0">UUID</span><code class="font-mono text-[0.76rem]">-</code>
            </div>

            <div
              v-if="firstEndpointPassword(user)"
              class="cursor-pointer py-px flex items-center gap-1.5 select-none whitespace-nowrap mt-0.5 group/copy"
              :title="t('users.copyPwdTitle')"
              @click.stop="emit('copy-value', firstEndpointPassword(user), 'PWD')"
            >
              <span class="text-[0.7rem] font-bold text-muted w-8 shrink-0">PWD</span>
              <code class="clickable-code font-mono text-[0.76rem] whitespace-nowrap max-w-[136px] truncate px-[6px] py-0.5 rounded bg-[var(--bg-soft)] border border-glass text-[var(--text-main)] transition-all duration-150 group-hover/copy:text-primary group-hover/copy:border-primary group-hover/copy:bg-[var(--bg-hover)]">{{ firstEndpointPassword(user) }}</code>
            </div>
            <div v-else class="py-px flex items-center gap-1.5 select-none whitespace-nowrap opacity-60 mt-0.5">
              <span class="text-[0.7rem] font-bold text-muted w-8 shrink-0">PWD</span><code class="font-mono text-[0.76rem]">-</code>
            </div>
          </td>
          <td class="text-center">
            <div v-if="(user.endpoints && user.endpoints.length) || user.node_ids.length" class="group/nodes relative inline-block">
              <span class="inline-flex items-center bg-primary/15 text-primary border border-primary/30 cursor-pointer px-2 py-[3px] rounded-xl text-xs font-medium transition-all duration-200 select-none group-hover/nodes:bg-primary/25 group-hover/nodes:border-primary/50">
                {{ t('users.boundNodesCount', { count: (user.endpoints && user.endpoints.length) || user.node_ids.length }) }} ▾
              </span>
              <div class="hidden group-hover/nodes:block absolute top-[calc(100%+4px)] left-1/2 -translate-x-1/2 bg-elevated border border-glass rounded-[10px] shadow-lg p-2.5 min-w-[190px] max-w-[280px] z-[1000] text-left backdrop-blur-xl">
                <div class="text-xs text-muted font-semibold mb-1.5 pb-1 border-b border-glass">{{ t('users.colBoundNodes') }} ({{ (user.endpoints && user.endpoints.length) || user.node_ids.length }})</div>
                <div class="flex flex-col gap-1 max-h-[180px] overflow-y-auto">
                  <template v-if="user.endpoints && user.endpoints.length">
                    <div v-for="(ep, eIdx) in user.endpoints" :key="ep.id || eIdx" class="nodes-popover-item flex items-center justify-between gap-2 text-xs px-1.5 py-1 rounded bg-[var(--bg-soft)]">
                      <span v-if="eIdx === 0" class="text-amber-400 text-[0.8rem] leading-none" :title="t('users.form.primaryNodeBadge')">★</span>
                      <span class="flex-1 overflow-hidden text-ellipsis whitespace-nowrap text-[var(--text-main)]">{{ ep.tag || ep.node?.node_name || getNodeName(nodes, ep.node_id) }}</span>
                      <span v-if="ep.node?.protocol || getNodeProtocol(nodes, ep.node_id)" class="text-[0.65rem] px-[5px] py-px rounded bg-blue-500/20 text-blue-300 font-mono font-semibold shrink-0">
                        {{ (ep.node?.protocol || getNodeProtocol(nodes, ep.node_id)).toUpperCase() }}
                      </span>
                    </div>
                  </template>
                  <template v-else>
                    <div v-for="(nid, nIdx) in user.node_ids" :key="nid" class="nodes-popover-item flex items-center justify-between gap-2 text-xs px-1.5 py-1 rounded bg-[var(--bg-soft)]">
                      <span v-if="nIdx === 0" class="text-amber-400 text-[0.8rem] leading-none" :title="t('users.form.primaryNodeBadge')">★</span>
                      <span class="flex-1 overflow-hidden text-ellipsis whitespace-nowrap text-[var(--text-main)]">{{ getNodeName(nodes, nid) }}</span>
                      <span v-if="getNodeProtocol(nodes, nid)" class="text-[0.65rem] px-[5px] py-px rounded bg-blue-500/20 text-blue-300 font-mono font-semibold shrink-0">{{ getNodeProtocol(nodes, nid).toUpperCase() }}</span>
                    </div>
                  </template>
                </div>
              </div>
            </div>
            <span v-else class="text-muted text-sm">{{ t('users.unbound') }}</span>
          </td>
          <td class="text-center">
            <span class="status-badge" :class="user.is_active ? 'active' : 'inactive'">
              <span class="status-dot"></span>
              {{ user.is_active ? t('common.enabled') : t('common.disabled') }}
            </span>
          </td>
          <td class="text-center whitespace-nowrap">
            <button class="inline-flex flex-col items-center gap-0.5 border-0 bg-transparent text-[var(--text-main)] cursor-pointer font-[inherit] text-[0.78rem] hover:text-primary" :title="t('users.viewDownloadHistory')" @click.stop="emit('show-downloads', user)">
              <span>{{ formatDownloadTime(user.last_download_at) }}</span>
              <span class="text-muted text-[0.7rem]">{{ t('users.downloadCount', { count: user.download_count || 0 }) }}</span>
            </button>
          </td>
          <td class="text-center">
            <div class="flex gap-1.5 justify-center flex-nowrap">
              <IconButton icon="edit" :tip="t('common.edit')" variant="secondary" @click="emit('edit', user)" />
              <IconButton :tip="t('users.credentials.actionTip')" variant="secondary" @click="emit('credentials', user)">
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
                :tip="t('users.colActions')"
                variant="secondary"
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
</template>

<style scoped>
/* 桌面端紧凑列内边距，确保 1280px 视口完整展示 Actions 操作列 */
.data-table th,
.data-table td {
  padding-left: 10px;
  padding-right: 10px;
}

/* 主题相关的浅色覆盖：Tailwind 工具类难以表达 data-theme 选择器，按 AGENTS.md 步骤 4 保留 */
[data-theme='light'] .clickable-code {
  background: rgba(0, 0, 0, 0.04);
  border-color: rgba(0, 0, 0, 0.08);
}
[data-theme='light'] .nodes-popover-item {
  background: rgba(0, 0, 0, 0.03);
}
</style>
