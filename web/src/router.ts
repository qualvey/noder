import { createRouter, createWebHistory } from 'vue-router'
import AgentsView from './views/AgentsView.vue'
import AgentDetailView from './views/AgentDetailView.vue'
import FilesView from './views/FilesView.vue'
import HelpView from './views/HelpView.vue'
import NodesView from './views/NodesView.vue'
import PendingPoolView from './views/PendingPoolView.vue'
import ReleaseLogsView from './views/ReleaseLogsView.vue'
import RequestLogsView from './views/RequestLogsView.vue'
import SettingsView from './views/SettingsView.vue'
import TemplatesView from './views/TemplatesView.vue'
import WebhookEventsView from './views/WebhookEventsView.vue'
import ToolsView from './views/ToolsView.vue'
import UsersView from './views/UsersView.vue'
import WatermarkTool from './tools/WatermarkTool.vue'
import NodeTransferTool from './tools/NodeTransferTool.vue'
import QRCodeTool from './tools/QRCodeTool.vue'

export const router = createRouter({
  history: createWebHistory(import.meta.env.BASE_URL),
  routes: [
    {
      path: '/',
      redirect: '/nodes',
    },
    {
      path: '/nodes',
      name: 'nodes',
      component: NodesView,
      meta: { navKey: 'nodes' },
    },
    {
      path: '/agents',
      name: 'agents',
      component: AgentsView,
      meta: { navKey: 'agents' },
    },
    {
      path: '/agents/:id',
      name: 'agent-detail',
      component: AgentDetailView,
      meta: { navKey: 'agents' },
    },
    {
      path: '/users',
      name: 'users',
      component: UsersView,
      meta: { navKey: 'users' },
    },
    {
      path: '/files',
      name: 'files',
      component: FilesView,
      meta: { navKey: 'files' },
    },
    {
      path: '/templates',
      name: 'templates',
      component: TemplatesView,
      meta: { navKey: 'templates' },
    },
    {
      path: '/pending',
      name: 'pending',
      component: PendingPoolView,
      meta: { navKey: 'pending' },
    },
    {
      path: '/release-logs',
      name: 'release-logs',
      component: ReleaseLogsView,
      meta: { navKey: 'release-logs' },
    },
    {
      path: '/request-logs',
      name: 'request-logs',
      component: RequestLogsView,
      meta: { navKey: 'request-logs' },
    },
    {
      path: '/settings',
      name: 'settings',
      component: SettingsView,
      meta: { navKey: 'settings' },
    },
    {
      path: '/webhooks',
      name: 'webhooks',
      component: WebhookEventsView,
      meta: { navKey: 'webhooks' },
    },
    {
      path: '/help',
      name: 'help',
      component: HelpView,
      meta: { navKey: 'help' },
    },
    {
      path: '/tools',
      component: ToolsView,
      meta: { navKey: 'tools' },
      children: [
        {
          path: '',
          redirect: { name: 'tool-watermark' },
        },
        {
          path: 'watermark',
          name: 'tool-watermark',
          component: WatermarkTool,
        },
        {
          path: 'transfer',
          name: 'tool-transfer',
          component: NodeTransferTool,
        },
        {
          path: 'qrcode',
          name: 'tool-qrcode',
          component: QRCodeTool,
        },
      ],
    },
  ],
})
