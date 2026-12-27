<script setup lang="ts">
// 节点管理：卡片列表 / 全选批量删除（新增/编辑表单在 NodeFormModal 组件）
import { computed, inject, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { Node } from '../types'
import NodeFormModal from '../components/NodeFormModal.vue'
import LoadingSpinner from '../components/LoadingSpinner.vue'
import EmptyState from '../components/EmptyState.vue'
import { useFuzzySearch } from '../composables'
import { ToastKey, PopoverKey, MetricsKey } from '../injectionKeys'

const { t } = useI18n()
const toast = inject(ToastKey)
const popover = inject(PopoverKey)
const updateMetrics = inject(MetricsKey)

const nodes = ref<Node[]>([])
const selected = ref<Set<number>>(new Set())
const showModal = ref(false)
const editingNode = ref<Node | null>(null)
const loading = ref(true)

const { searchQuery, filteredItems: filteredNodes, clear: clearSearch } = useFuzzySearch(nodes, (node) => [
  node.tag,
  node.node_name,
  node.protocol,
  node.server_address,
  node.server_port,
  node.security,
  node.sni,
  node.transport_type,
  node.path,
  node.congestion_control,
  node.remark,
])

const isAllFilteredSelected = computed(() => {
  if (!filteredNodes.value.length) return false
  return filteredNodes.value.every((n) => selected.value.has(n.id))
})

async function fetchNodes(silent = false) {
  if (!silent && !nodes.value.length) {
    loading.value = true
  }
  try {
    nodes.value = await api.nodes.list()
    updateMetrics?.(nodes.value.length, nodes.value.length) // users 由 UsersView 覆盖
  } catch (e) {
    toast?.((e as Error).message, 'error')
  } finally {
    loading.value = false
  }
}

function openCreate() {
  editingNode.value = null
  showModal.value = true
}

function openEdit(n: Node) {
  editingNode.value = n
  showModal.value = true
}

async function removeNode(id: number) {
  const prevNodes = [...nodes.value]
  // 乐观更新：直接剔除节点，触发 FLIP 平滑过渡与移位
  nodes.value = nodes.value.filter((n) => n.id !== id)
  if (selected.value.has(id)) {
    const s = new Set(selected.value)
    s.delete(id)
    selected.value = s
  }
  updateMetrics?.(nodes.value.length, nodes.value.length)

  try {
    await api.nodes.remove(id)
    toast?.(t('nodes.deleted'))
    // 静默对齐后端最新数据，不触发全屏加载与重绘跳动
    await fetchNodes(true)
  } catch (e) {
    // 异常时优雅回滚
    nodes.value = prevNodes
    updateMetrics?.(prevNodes.length, prevNodes.length)
    toast?.((e as Error).message, 'error')
  }
}

function toggleSelect(id: number) {
  const s = new Set(selected.value)
  if (s.has(id)) s.delete(id)
  else s.add(id)
  selected.value = s
}

function toggleSelectAll() {
  const s = new Set(selected.value)
  if (isAllFilteredSelected.value) {
    for (const n of filteredNodes.value) {
      s.delete(n.id)
    }
  } else {
    for (const n of filteredNodes.value) {
      s.add(n.id)
    }
  }
  selected.value = s
}

function bulkDelete(e: MouseEvent) {
  const count = selected.value.size
  if (!count) return
  popover?.show(e.currentTarget as Element, t('nodes.bulkDeleteConfirm', { count }), async () => {
    const idsToDelete = Array.from(selected.value)
    const prevNodes = [...nodes.value]

    // 乐观更新：批量从视图移除
    nodes.value = nodes.value.filter((n) => !selected.value.has(n.id))
    selected.value = new Set()
    updateMetrics?.(nodes.value.length, nodes.value.length)

    try {
      for (const id of idsToDelete) {
        try {
          await api.nodes.remove(id)
        } catch {
          /* 继续删下一个 */
        }
      }
      toast?.(t('nodes.bulkDeleteSuccess', { count }))
      await fetchNodes(true)
    } catch {
      nodes.value = prevNodes
      updateMetrics?.(prevNodes.length, prevNodes.length)
    }
  })
}

function verificationLabel(node: Node): string {
  const s = node.verification_status || 'verified'
  if (s === 'pending') return '待验证'
  if (s === 'legacy') return 'legacy'
  if (s === 'rejected') return '验证失败'
  if (s === 'verified' || s === 'active') return '已验证'
  return s
}
function verificationBadgeClass(node: Node): string {
  const s = node.verification_status || 'verified'
  if (s === 'pending' || s === 'legacy') return 'border-amber-500/40 text-amber-400 bg-amber-500/10'
  if (s === 'rejected') return 'border-red-500/40 text-red-400 bg-red-500/10'
  if (s === 'verified' || s === 'active') return 'border-emerald-500/30 text-emerald-400 bg-emerald-500/10'
  return 'border-slate-500/30 text-slate-400'
}

// 离开动画钩子：记录元素离开瞬间的绝对几何尺寸与位移，保证兄弟卡片丝滑重排 (FLIP)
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

onMounted(() => fetchNodes())
</script>

<template>
  <section class="tab-content nodes-tab">
    <div class="section-header">
      <div class="section-title">{{ t('nodes.headerTitle') }}</div>
      <div class="section-actions">
        <SearchInput
          v-model="searchQuery"
          :placeholder="t('nodes.searchPlaceholder')"
          :total-count="nodes.length"
          :filtered-count="filteredNodes.length"
          :disabled="!nodes.length"
        />

        <label
          class="select-all-label">
          <input type="checkbox" :checked="isAllFilteredSelected"
            @change="toggleSelectAll" /> {{ t('nodes.selectAll') }}
        </label>
        <button v-if="selected.size" class="btn btn-danger btn-sm inline-flex items-center gap-1" @click="bulkDelete">
          <svg xmlns="http://www.w3.org/2000/svg" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2"><polyline points="3 6 5 6 21 6"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2"/><line x1="10" y1="11" x2="10" y2="17"/><line x1="14" y1="11" x2="14" y2="17"/></svg>
          {{ t('nodes.bulkDelete', { count: selected.size }) }}
        </button>
        <button class="btn btn-primary" @click="openCreate">
          <span class="plus-mark">+</span> {{ t('nodes.addNode') }}
        </button>
      </div>
    </div>

    <LoadingSpinner v-if="loading && !nodes.length" :text="t('nodes.loadingData')" />
    <EmptyState v-else-if="!nodes.length" icon="search" :title="t('nodes.emptyText')" />
    <EmptyState v-else-if="!filteredNodes.length" icon="search" :title="t('nodes.noMatchingNodes')" :action-label="t('common.clearFilter')" @action="clearSearch" />
    <TransitionGroup
      v-else
      name="node-list"
      tag="div"
      class="cards-grid"
      @before-leave="onBeforeLeave"
    >
      <div v-for="node in filteredNodes" :key="node.id" class="node-card" :class="{ selected: selected.has(node.id) }">
        <div class="node-card-header">
          <div class="node-card-title-row">
            <input type="checkbox" :checked="selected.has(node.id)" @change="toggleSelect(node.id)"
              class="node-select-checkbox" />
            <div class="node-title truncate" :title="node.tag || node.node_name || undefined">{{ node.tag || node.node_name }}</div>
          </div>
          <span class="badge" :class="`badge-${node.protocol}`">{{ node.protocol?.toUpperCase() || '' }}</span>
          <span v-if="!node.is_agentless" class="badge text-xs px-2 py-0.5 rounded-full border" :class="verificationBadgeClass(node)" :title="(node as any).last_verify_error || node.verification_status || ''">{{ verificationLabel(node) }}</span>
          <span v-if="node.network_mode && node.network_mode !== 'direct'" class="badge text-xs px-1.5 py-px rounded bg-slate-600/30">{{ node.network_mode }}</span>
        </div>
        <div class="node-details">
          <div v-if="node.is_agentless" class="detail-row">
            <span>模式</span>
            <span class="value agentless-value">🛠️ 免 Agent / 手工</span>
          </div>
          <div v-if="!node.is_agentless && node.verification_status === 'pending'" class="detail-row">
            <span>验证</span>
            <span class="value text-amber-500">待验证 · 等待 Agent claim</span>
          </div>
          <div v-else-if="!node.is_agentless && node.verification_status === 'legacy'" class="detail-row">
            <span>验证</span>
            <span class="value text-amber-400">legacy · 需重新验证</span>
          </div>
          <div v-else-if="!node.is_agentless && node.verification_status === 'rejected'" class="detail-row">
            <span>验证</span>
            <span class="value text-red-400" :title="(node as any).last_verify_error || ''">验证失败</span>
          </div>
          <div class="detail-row">
            <span>{{ t('nodes.form.serverAddress') }}</span>
            <span class="value">{{ node.server_address }}:{{ node.server_port }}</span>
          </div>
          <div class="detail-row">
            <span>{{ t('nodes.form.security') }}</span>
            <span class="value">{{ node.security }}<template v-if="node.sni"> / {{ node.sni }}</template></span>
          </div>
          <div v-if="node.transport_type" class="detail-row">
            <span>{{ t('nodes.form.transport') }}</span>
            <span class="value">{{ node.transport_type }}<template v-if="node.path"> / {{ node.path }}</template></span>
          </div>
          <div v-if="node.congestion_control" class="detail-row">
            <span>{{ t('nodes.form.congestionControl') }}</span>
            <span class="value">{{ node.congestion_control }}</span>
          </div>
          <div v-if="node.remark" class="detail-row">
            <span>{{ t('nodes.form.remark') }}</span>
            <span class="value">{{ node.remark }}</span>
          </div>
        </div>
        <div class="node-card-actions">
          <IconButton icon="edit" :tip="t('common.edit')" variant="secondary" @click="openEdit(node)" />
          <IconButton icon="delete" :tip="t('common.delete')" variant="danger"
            @click="popover?.show($event.currentTarget as Element, t('nodes.deleteNodeConfirm'), () => removeNode(node.id))" />
        </div>
      </div>
    </TransitionGroup>
  </section>

  <NodeFormModal :open="showModal" :editing="editingNode" @close="showModal = false" @saved="() => fetchNodes(true)" />
</template>

<style scoped>
.nodes-tab {
  display: block;
}
.select-all-label {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 0.85rem;
  color: var(--text-muted);
  cursor: pointer;
  user-select: none;
}
.plus-mark {
  font-size: 1.1rem;
  line-height: 1;
}
.empty-cell-full {
  grid-column: 1/-1;
  text-align: center;
  padding: 40px;
  color: var(--text-muted);
}
.no-match-cell {
  text-align: center;
  padding: 48px 20px;
  color: var(--text-muted);
}
.empty-icon {
  font-size: 1.8rem;
  margin-bottom: 8px;
}
.empty-text {
  font-size: 0.95rem;
  margin-bottom: 12px;
}
.node-card-title-row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex: 1;
}
.node-card-title-row .node-title {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.node-select-checkbox {
  cursor: pointer;
}
.agentless-value {
  color: var(--accent-amber, #f59e0b);
}
.section-actions {
  display: flex;
  gap: 12px;
  align-items: center;
  flex-wrap: wrap;
}

@media (max-width: 767px) {
  .section-header {
    flex-direction: column;
    align-items: stretch;
    gap: 12px;
  }
}
</style>
