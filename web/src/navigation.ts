export type TabKey = 'nodes' | 'agents' | 'users' | 'files' | 'templates' | 'pending' | 'release-logs' | 'request-logs' | 'webhooks' | 'settings' | 'help' | 'tools'

export const mainNavItems = [
  {
    key: 'nodes',
    to: '/nodes',
    labelKey: 'nav.nodes',
    icon: 'nodes',
  },
  {
    key: 'agents',
    to: '/agents',
    labelKey: 'nav.agents',
    icon: 'agents',
  },
  {
    key: 'users',
    to: '/users',
    labelKey: 'nav.users',
    icon: 'users',
  },
  {
    key: 'files',
    to: '/files',
    labelKey: 'nav.files',
    icon: 'files',
  },
  {
    key: 'templates',
    to: '/templates',
    labelKey: 'nav.templates',
    icon: 'templates',
  },
  {
    key: 'pending',
    to: '/pending',
    labelKey: 'nav.pending',
    icon: 'orders',
  },
  {
    key: 'release-logs',
    to: '/release-logs',
    labelKey: 'nav.releaseLogs',
    icon: 'release-logs',
  },
  {
    key: 'request-logs',
    to: '/request-logs',
    labelKey: 'nav.requestLogs',
    icon: 'request-logs',
  },
  {
    key: 'settings',
    to: '/settings',
    labelKey: 'nav.settings',
    icon: 'settings',
  },
  {
    key: 'webhooks',
    to: '/webhooks',
    labelKey: 'nav.webhooks',
    icon: 'webhooks',
  },
  {
    key: 'help',
    to: '/help',
    labelKey: 'nav.help',
    icon: 'help',
  },
  {
    key: 'tools',
    to: '/tools',
    labelKey: 'nav.tools',
    icon: 'tools',
  },
] as const
