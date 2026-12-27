// API 客户端：统一鉴权、错误处理、相对路径（兼容子路径反代）
import type { AccessGrant, AccessGrantCreateInput, AccessGrantUpdateInput, AgentDeploymentView, AwaitingDispatchPage, AwaitingDispatchStats, Credential, CredentialCreateInput, CredentialOverview, CredentialRotateResult, DistFile, Endpoint, Node, PendingSubscriptionPage, SingboxRelease, Template, TemplateBranch, TemplateHistory, User, UserDownload, XrayRelease } from './types'

const base = import.meta.env.BASE_URL
// BASE_URL 为绝对路径（dev '/'、build '/')，归一为 '' 使 fetch 拼出 '/api/...'
// 在任意路由层级都正确；禁止产生 '.' 等相对前缀（二级路由下会解析错位）。
export function apiBase(): string {
  if (!base || base === '/' || base === '.') return ''
  return base.endsWith('/') ? base.slice(0, -1) : base
}

const ADMIN_TOKEN_KEY = 'noder_admin_token'

function loadAdminToken(): string {
  try {
    return sessionStorage.getItem(ADMIN_TOKEN_KEY) || ''
  } catch {
    return ''
  }
}

let adminToken = loadAdminToken()

export function getAdminToken(): string {
  return adminToken
}

export function setAdminToken(t: string): void {
  const next = t.trim()
  adminToken = next

  try {
    if (next) {
      sessionStorage.setItem(ADMIN_TOKEN_KEY, next)
    } else {
      sessionStorage.removeItem(ADMIN_TOKEN_KEY)
    }
  } catch {
    // 某些隐私模式或浏览器限制下，sessionStorage 可能不可用，直接忽略即可
  }
}

export function clearAdminToken(): void {
  adminToken = ''
  try {
    sessionStorage.removeItem(ADMIN_TOKEN_KEY)
  } catch {
    // ignore
  }
}

export async function validateAdminToken(token: string): Promise<boolean> {
  const res = await fetch(apiBase() + '/api/auth/check', {
    headers: { 'X-Admin-Token': token },
  })
  return res.ok
}

export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

async function request<T>(path: string, options: Omit<RequestInit, 'body'> & { body?: unknown } = {}): Promise<T> {
  const headers: Record<string, string> = {
    ...((options.headers as Record<string, string>) || {}),
  }
  headers['X-Admin-Token'] = adminToken
  if (options.body && typeof options.body === 'object' && !(options.body instanceof FormData)) {
    headers['Content-Type'] = 'application/json'
    options.body = JSON.stringify(options.body)
  }
  const { body: rawBody, ...rest } = options
  const init: RequestInit = { ...rest, headers }
  if (rawBody !== undefined) {
    init.body = rawBody as BodyInit
  }
  const res = await fetch(apiBase() + path, init)
  if (res.status === 401) throw new ApiError(401, '鉴权失败：Admin Token 无效')
  if (!res.ok) {
    const data = await res.json().catch(() => ({}))
    throw new ApiError(res.status, (data as { detail?: string }).detail || res.statusText)
  }
  return res.json() as Promise<T>
}

// 内核上传共用 XHR（真实上传进度 + 取消 + 超时，与 files.createWithProgress 同构）。
// 语义：onProgress 0-99% = 浏览器→服务端字节进度；100% 回调后进入服务端落盘/校验阶段，
// 此时发请求方应显示“服务端处理中…”直到 promise resolve。
function uploadWithProgress<T>(
  path: string,
  fd: FormData,
  onProgress?: (percent: number, loaded: number, total: number) => void
): Promise<T> & { abort(): void; xhr: XMLHttpRequest } {
  const xhr = new XMLHttpRequest()
  const promise = new Promise<T>((resolve, reject) => {
    xhr.open('POST', apiBase() + path)
    xhr.setRequestHeader('X-Admin-Token', adminToken)
    xhr.timeout = 10 * 60 * 1000

    if (xhr.upload && onProgress) {
      xhr.upload.onprogress = (e) => {
        if (e.lengthComputable) {
          const percent = Math.min(99, Math.round((e.loaded / e.total) * 100))
          onProgress(percent, e.loaded, e.total)
        }
      }
      xhr.upload.onerror = () => {
        reject(new ApiError(0, '网络异常，上传中断'))
      }
    }

    xhr.onload = () => {
      if (xhr.status === 401) {
        return reject(new ApiError(401, '鉴权失败：Admin Token 无效'))
      }
      try {
        const data = JSON.parse(xhr.responseText || '{}')
        if (xhr.status >= 200 && xhr.status < 300) {
          const payload = (data as { data?: T })?.data ?? (data as T)
          resolve(payload)
        } else {
          reject(new ApiError(xhr.status, (data as { detail?: string }).detail || xhr.statusText || '上传失败'))
        }
      } catch {
        reject(new ApiError(xhr.status, xhr.statusText || '上传失败'))
      }
    }

    xhr.onerror = () => {
      reject(new ApiError(0, '网络异常，上传中断'))
    }
    xhr.ontimeout = () => {
      reject(new ApiError(408, '上传超时：文件较大或服务器处理较慢，请稍后重试'))
    }
    xhr.onabort = () => {
      reject(new ApiError(0, '上传已取消'))
    }
    xhr.send(fd)
  }) as Promise<T> & { abort(): void; xhr: XMLHttpRequest }
  promise.abort = () => {
    try { xhr.abort() } catch { /* ignore */ }
  }
  ;(promise as unknown as { xhr: XMLHttpRequest }).xhr = xhr
  return promise
}

export const api = {
  agents: {
    list: (params?: { status?: string; state?: string; q?: string; page?: number; limit?: number }) => {
      const qs = new URLSearchParams()
      if (params?.status) qs.set('status', params.status)
      if (params?.state) qs.set('state', params.state)
      if (params?.q) qs.set('q', params.q)
      if (params?.page) qs.set('page', String(params.page))
      if (params?.limit) qs.set('limit', String(params.limit))
      const suffix = qs.toString() ? `?${qs}` : ''
      return request<{ total: number; items: import('./types').Agent[]; page: number; limit: number }>(`/api/agents${suffix}`).then(r => (r as unknown as { data: { total: number; items: import('./types').Agent[]; page: number; limit: number } }).data ?? r as unknown as { total: number; items: import('./types').Agent[]; page: number; limit: number })
    },
    create: (body: { id?: string; name: string }) => request<{ id: string; name: string; status: string; control_token: string }>(`/api/agents`, { method: 'POST', body }),
    get: (id: string) => request<import('./types').Agent>(`/api/agents/${encodeURIComponent(id)}`).then(r => (r as unknown as { data: import('./types').Agent }).data ?? r as unknown as import('./types').Agent),
    update: (id: string, body: { name?: string; status?: string }) => request<import('./types').Agent>(`/api/agents/${encodeURIComponent(id)}`, { method: 'PUT', body }),
    remove: (id: string, force?: boolean) => request<{ message: string }>(`/api/agents/${encodeURIComponent(id)}${force ? '?force=true' : ''}`, { method: 'DELETE' }),
    rotateToken: (id: string) => request<{ id: string; control_token: string }>(`/api/agents/${encodeURIComponent(id)}/token/rotate`, { method: 'POST' }).then(r => (r as unknown as { data: { id: string; control_token: string } }).data ?? r as unknown as { id: string; control_token: string }),
    listBindings: (id: string) => request<import('./types').AgentBinding[]>(`/api/agents/${encodeURIComponent(id)}/bindings`).then(r => (r as unknown as { data: import('./types').AgentBinding[] }).data ?? r as unknown as import('./types').AgentBinding[]),
    addBindings: (id: string, body: { endpoint_id?: number; endpoint_ids?: number[] }) => request<{ data: import('./types').AgentBinding[]; claims?: { endpoint_id: number; verification_status: string; claim_token?: string; claim_token_expires_at?: string }[] }>(`/api/agents/${encodeURIComponent(id)}/bindings`, { method: 'POST', body }).then(r => (r as unknown as { data: import('./types').AgentBinding[]; claims?: { endpoint_id: number; verification_status: string; claim_token?: string }[] }).data ? (r as unknown as { data: import('./types').AgentBinding[] }).data : r as unknown as import('./types').AgentBinding[]),
    addBindingsWithClaims: (id: string, body: { endpoint_id?: number; endpoint_ids?: number[] }) => request<{ data: import('./types').AgentBinding[]; claims?: { endpoint_id: number; verification_status: string; claim_token?: string; claim_token_expires_at?: string }[] }>(`/api/agents/${encodeURIComponent(id)}/bindings`, { method: 'POST', body }).then(r => {
      const raw = r as unknown as { data: import('./types').AgentBinding[]; claims?: { endpoint_id: number; verification_status: string; claim_token?: string }[] }
      return raw.claims ? raw as { data: import('./types').AgentBinding[]; claims: { endpoint_id: number; verification_status: string; claim_token?: string }[] } : { data: raw.data ?? r as unknown as import('./types').AgentBinding[], claims: [] as { endpoint_id: number; verification_status: string; claim_token?: string }[] }
    }),
    removeBinding: (id: string, endpointId: number) => request<{ message: string }>(`/api/agents/${encodeURIComponent(id)}/bindings/${endpointId}`, { method: 'DELETE' }),
    verifyBinding: (id: string, endpointId: number) => request<{ verification_status: string; claim_token: string; claim_token_expires_at: string }>(`/api/agents/${encodeURIComponent(id)}/bindings/${endpointId}/verify`, { method: 'POST' }).then(r => (r as unknown as { data: { verification_status: string; claim_token: string } }).data ?? r as unknown as { verification_status: string; claim_token: string }),
    claimBinding: (id: string, endpointId: number, body: { claim_token: string; inbound_tag?: string; listen_addr?: string; listen_port?: number; config_hash?: string }) => request<{ verification_status: string }>(`/api/agents/${encodeURIComponent(id)}/bindings/${endpointId}/claim`, { method: 'POST', body }).then(r => (r as unknown as { data: { verification_status: string } }).data ?? r as unknown as { verification_status: string }),
    deployments: (id: string) => request<AgentDeploymentView[]>(`/api/agents/${encodeURIComponent(id)}/deployments`).then(r => (r as unknown as { data: AgentDeploymentView[] }).data ?? r as unknown as AgentDeploymentView[]),
    createInstallToken: (id: string, body: { ttl_seconds?: number; endpoints?: { endpoint_id: number; inbound_tag?: string }[]; base_url?: string; release_channel?: string; mode?: 'systemd' | 'binary' }) =>
      request<import('./types').AgentInstallToken>(`/api/agents/${encodeURIComponent(id)}/install-token`, { method: 'POST', body }).then(r => (r as unknown as { data: import('./types').AgentInstallToken }).data ?? r as unknown as import('./types').AgentInstallToken),
    listInstallTokens: (id: string) => request<import('./types').AgentInstallToken[]>(`/api/agents/${encodeURIComponent(id)}/install-tokens`).then(r => (r as unknown as { data: import('./types').AgentInstallToken[] }).data ?? r as unknown as import('./types').AgentInstallToken[]),
    revokeInstallToken: (id: string, tokenId: string) => request<{ message: string }>(`/api/agents/${encodeURIComponent(id)}/install-tokens/${encodeURIComponent(tokenId)}`, { method: 'DELETE' }),
    updateTopology: (id: string, topology: Record<string, unknown>) => request<{ id: string; config_revision: string; applied_config_revision: string; config_status: string; topology_config: string }>(`/api/agents/${encodeURIComponent(id)}/topology`, { method: 'PUT', body: topology }).then(r => (r as unknown as { data: { id: string; config_revision: string; applied_config_revision: string; config_status: string; topology_config: string } }).data ?? r as unknown as { id: string; config_revision: string; applied_config_revision: string; config_status: string; topology_config: string }),
    queueXrayAction: (id: string, action: string) => request<import('./types').AgentCommand>(`/api/agents/${encodeURIComponent(id)}/xray/action`, { method: 'POST', body: { action } }).then(r => (r as unknown as { data: import('./types').AgentCommand }).data ?? r as unknown as import('./types').AgentCommand),
    listCommands: (id: string) => request<import('./types').AgentCommand[]>(`/api/agents/${encodeURIComponent(id)}/commands`).then(r => (r as unknown as { data: import('./types').AgentCommand[] }).data ?? r as unknown as import('./types').AgentCommand[]),
    realityKeypair: () => request<import('./types').RealityKeypair>(`/api/agents/tools/reality-keypair`, { method: 'POST' }).then(r => (r as unknown as { data: import('./types').RealityKeypair }).data ?? r as unknown as import('./types').RealityKeypair),
    bindInbound: (id: string, tag: string, body: { public_key?: string; node_name?: string; server_address?: string }) => request<{ endpoint_id: number }>(`/api/agents/${encodeURIComponent(id)}/inbounds/${encodeURIComponent(tag)}/bind-endpoint`, { method: 'POST', body }).then(r => (r as unknown as { data: { endpoint_id: number } }).data ?? r as unknown as { endpoint_id: number }),
  },
  endpointBindings: {
    list: (endpointId: number) => request<import('./types').EndpointBinding[]>(`/api/endpoints/${endpointId}/bindings`).then(r => (r as unknown as { data: import('./types').EndpointBinding[] }).data ?? r as unknown as import('./types').EndpointBinding[]),
    add: (endpointId: number, body: { agent_id?: string; agent_ids?: string[] }) => request<import('./types').EndpointBinding[]>(`/api/endpoints/${endpointId}/bindings`, { method: 'POST', body }).then(r => (r as unknown as { data: import('./types').EndpointBinding[] }).data ?? r as unknown as import('./types').EndpointBinding[]),
    remove: (endpointId: number, agentId: string) => request<{ message: string }>(`/api/endpoints/${endpointId}/bindings/${encodeURIComponent(agentId)}`, { method: 'DELETE' }),
    verifyStatus: (endpointId: number) => request<{ endpoint_id: number; verification_status: string; network_mode: string; last_verified_at?: string | null; bindings: import('./types').EndpointBinding[] }>(`/api/endpoints/${endpointId}/verify`).then(r => (r as unknown as { data: { endpoint_id: number; verification_status: string } }).data ?? r as unknown as { endpoint_id: number; verification_status: string; network_mode: string; last_verified_at?: string | null; bindings: import('./types').EndpointBinding[] }),
    triggerVerify: (endpointId: number) => request<{ endpoint_id: number; verification_status: string; claims: { agent_id: string; claim_token: string }[] }>(`/api/endpoints/${endpointId}/verify`, { method: 'POST' }).then(r => (r as unknown as { data: { endpoint_id: number; verification_status: string; claims: { agent_id: string; claim_token: string }[] } }).data ?? r as unknown as { endpoint_id: number; verification_status: string; claims: { agent_id: string; claim_token: string }[] }),
  },
  nodes: {
    list: () => request<Node[]>('/api/nodes'),
    create: (body: Partial<Node>) => request<Node>('/api/nodes', { method: 'POST', body }),
    update: (id: number, body: Partial<Node>) => request<Node>(`/api/nodes/${id}`, { method: 'PUT', body }),
    remove: (id: number) => request<{ message: string }>(`/api/nodes/${id}`, { method: 'DELETE' }),
  },
  users: {
    list: () => request<User[]>('/api/users'),
    downloads: (id: number) => request<UserDownload[]>(`/api/users/${id}/downloads`),
    create: (body: Partial<User>) => request<User>('/api/users', { method: 'POST', body }),
    update: (id: number, body: Partial<User>) => request<User>(`/api/users/${id}`, { method: 'PUT', body }),
    remove: (id: number) => request<{ message: string }>(`/api/users/${id}`, { method: 'DELETE' }),
  },
  // 正表凭证 / 授权（含商城单）：用户页“凭证”弹窗用。
  // password 后端不下发，rotate 时只传要改的字段。
  credentials: {
    list: (userId?: number) => {
      const suffix = userId ? `?user_id=${userId}` : ''
      return request<Credential[]>(`/api/credentials${suffix}`)
    },
    create: (body: CredentialCreateInput) =>
      request<Credential>('/api/credentials', { method: 'POST', body }),
    update: (id: string, body: { uuid_value?: string; username?: string; password?: string; status?: string; expires_at?: string | null }) =>
      request<CredentialRotateResult>(`/api/credentials/${encodeURIComponent(id)}`, { method: 'PUT', body }),
    remove: (id: string) =>
      request<{ message: string }>(`/api/credentials/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  },
  accessGrants: {
    list: (userId?: number) => {
      const suffix = userId ? `?user_id=${userId}` : ''
      return request<AccessGrant[]>(`/api/access-grants${suffix}`)
    },
    create: (body: AccessGrantCreateInput) =>
      request<AccessGrant>('/api/access-grants', { method: 'POST', body }),
    update: (id: string, body: AccessGrantUpdateInput) =>
      request<AccessGrant>(`/api/access-grants/${encodeURIComponent(id)}`, { method: 'PUT', body }),
    remove: (id: string) =>
      request<{ message: string }>(`/api/access-grants/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  },
  files: {
    list: () => request<DistFile[]>('/api/files'),
    create: (fd: FormData) => request<DistFile>('/api/files', { method: 'POST', body: fd }),
    createRemote: (body: {
      url: string
      name?: string
      remark?: string
      download_name?: string
      file_type?: string
    }) => request<DistFile>('/api/files/remote', { method: 'POST', body }),
    createWithProgress: (
      fd: FormData,
      onProgress?: (percent: number, loaded: number, total: number) => void
    ): Promise<DistFile> & { abort(): void; xhr: XMLHttpRequest } => {
      const xhr = new XMLHttpRequest()
      const promise = new Promise<DistFile>((resolve, reject) => {
        xhr.open('POST', apiBase() + '/api/files')
        xhr.setRequestHeader('X-Admin-Token', adminToken)
        // 大文件 + 服务端落盘/校验需要时间：10 分钟兜底，避免无限转圈。
        xhr.timeout = 10 * 60 * 1000

        if (xhr.upload && onProgress) {
          xhr.upload.onprogress = (e) => {
            if (e.lengthComputable) {
              const percent = Math.min(100, Math.round((e.loaded / e.total) * 100))
              onProgress(percent, e.loaded, e.total)
            }
          }
          xhr.upload.onerror = () => {
            reject(new ApiError(0, '网络异常，上传中断'))
          }
        }

        xhr.onload = () => {
          if (xhr.status === 401) {
            return reject(new ApiError(401, '鉴权失败：Admin Token 无效'))
          }
          try {
            const data = JSON.parse(xhr.responseText || '{}')
            if (xhr.status >= 200 && xhr.status < 300) {
              // 兼容裸对象与 { data } 信封两种返回形态
              const payload = (data as { data?: DistFile })?.data ?? (data as DistFile)
              resolve(payload)
            } else {
              reject(new ApiError(xhr.status, (data as { detail?: string }).detail || xhr.statusText || '上传失败'))
            }
          } catch {
            reject(new ApiError(xhr.status, xhr.statusText || '上传失败'))
          }
        }

        xhr.onerror = () => {
          reject(new ApiError(0, '网络异常，上传中断'))
        }

        xhr.ontimeout = () => {
          reject(new ApiError(408, '上传超时：文件较大或服务器处理较慢，请稍后重试'))
        }

        xhr.onabort = () => {
          reject(new ApiError(0, '上传已取消'))
        }

        xhr.send(fd)
      }) as Promise<DistFile> & { abort(): void; xhr: XMLHttpRequest }
      promise.abort = () => {
        try { xhr.abort() } catch { /* ignore */ }
      }
      ;(promise as unknown as { xhr: XMLHttpRequest }).xhr = xhr
      return promise
    },
    update: (id: number, body: Partial<DistFile>) => request<DistFile>(`/api/files/${id}`, { method: 'PUT', body }),
    remove: (id: number) => request<{ message: string }>(`/api/files/${id}`, { method: 'DELETE' }),
    refresh: (id: number) => request<DistFile>(`/api/files/${id}/refresh`, { method: 'POST' }),
    getContent: (id: number) => request<{ content: string }>(`/api/files/${id}/content`),
    updateContent: (id: number, content_text: string) =>
      request<DistFile>(`/api/files/${id}/content`, { method: 'POST', body: { content_text } }),
  },
  templateBranches: {
    list: () => request<TemplateBranch[]>('/api/template-branches'),
    create: (body: {
      name: string
      base_template_id?: number
      target: string
      content_format: string
      content: string
      remark?: string
    }) => request<TemplateBranch>('/api/template-branches', { method: 'POST', body }),
    get: (id: number) => request<TemplateBranch>(`/api/template-branches/${id}`),
    update: (id: number, body: {
      name?: string
      content?: string
      content_format?: string
      remark?: string
      is_active?: boolean
    }) => request<TemplateBranch>(`/api/template-branches/${id}`, { method: 'PUT', body }),
    remove: (id: number) => request<{ message: string }>(`/api/template-branches/${id}`, { method: 'DELETE' }),
  },
  templates: {
    list: () => request<Template[]>('/api/templates'),
    get: (id: number) => request<Template>(`/api/templates/${id}`),
    update: (id: number, body: { content: string; remark?: string }) =>
      request<Template>(`/api/templates/${id}`, { method: 'PUT', body }),
    history: (id: number) => request<TemplateHistory[]>(`/api/templates/${id}/history`),
    rollback: (id: number, version: number) =>
      request<Template>(`/api/templates/${id}/rollback/${version}`, { method: 'POST' }),
  },
  settings: {
    sharedToken: () => request<{ token: string }>('/api/settings/shared-token'),
    resetSharedToken: () => request<{ token: string }>('/api/settings/shared-token/reset', { method: 'POST' }),
    list: () => request<Record<string, string>>('/api/settings/'),
    effective: () => request<Record<string, { value: string; source: 'db' | 'env' | '' }>>('/api/settings/effective'),
    update: (body: Record<string, string>) => request<{ message: string }>('/api/settings/', { method: 'PUT', body }),
  },
  // sing-box 内核制品库（独立通道，手动上传自编译 exe）
  // upload 走 XHR 以便显示真实进度（与 files.createWithProgress 同构）：
  // 0-99% 为浏览器上传进度，100% 后等待服务端落盘/校验入库。
  singbox: {
    list: () => request<SingboxRelease[]>('/api/singbox/releases'),
    upload: (fd: FormData) => request<SingboxRelease>('/api/singbox/releases', { method: 'POST', body: fd }),
    uploadWithProgress: (
      fd: FormData,
      onProgress?: (percent: number, loaded: number, total: number) => void
    ): Promise<SingboxRelease> & { abort(): void; xhr: XMLHttpRequest } =>
      uploadWithProgress<SingboxRelease>('/api/singbox/releases', fd, onProgress),
    update: (id: number, body: { is_active?: boolean; remark?: string; channel?: string }) =>
      request<SingboxRelease>(`/api/singbox/releases/${id}`, { method: 'PUT', body }),
    remove: (id: number) => request<{ message: string }>(`/api/singbox/releases/${id}`, { method: 'DELETE' }),
  },
  // xray 内核制品库（独立表，与 singbox 对等）
  xray: {
    list: () => request<XrayRelease[]>('/api/xray/releases'),
    upload: (fd: FormData) => request<XrayRelease>('/api/xray/releases', { method: 'POST', body: fd }),
    uploadWithProgress: (
      fd: FormData,
      onProgress?: (percent: number, loaded: number, total: number) => void
    ): Promise<XrayRelease> & { abort(): void; xhr: XMLHttpRequest } =>
      uploadWithProgress<XrayRelease>('/api/xray/releases', fd, onProgress),
    update: (id: number, body: { is_active?: boolean; remark?: string; channel?: string }) =>
      request<XrayRelease>(`/api/xray/releases/${id}`, { method: 'PUT', body }),
    remove: (id: number) => request<{ message: string }>(`/api/xray/releases/${id}`, { method: 'DELETE' }),
  },
  // 用户侧下载（无需 Admin Token）：ZIP 个性化渲染走用户 token
  downloadZip: async (id: number, token: string): Promise<Blob> => {
    const res = await fetch(`${apiBase()}/dl/${id}?${new URLSearchParams({ token }).toString()}`)
    if (!res.ok) throw new ApiError(res.status, `下载失败 (${res.status})`)
    return res.blob()
  },
  // 用户侧订阅预览（无需 Admin Token）
  sub: async (token: string): Promise<Record<string, unknown>> => {
    const res = await fetch(`${apiBase()}/sub?token=${encodeURIComponent(token)}`)
    if (!res.ok) throw new ApiError(res.status, `订阅拉取失败 (${res.status})`)
    return res.json()
  },
  // 用户侧 Mihomo 代理列表 (YAML)
  mihomo: async (token: string): Promise<string> => {
    const res = await fetch(`${apiBase()}/mihomo?token=${encodeURIComponent(token)}`)
    if (!res.ok) throw new ApiError(res.status, `订阅拉取失败 (${res.status})`)
    return res.text()
  },
  subscriptions: {
    deliverToOrder: (body: {
      externalOrderNo: string
      externalUserId: string
      endpointId: string
      durationDays?: number
      trafficLimitBytes?: number
      planType?: string
      speedLimitMbps?: number
      clientLimit?: number
    }) => request<{ code: number; message: string; data: { subscriptionId: string; externalOrderNo: string; status: string } }>(`/api/admin/subscriptions/deliver-to-order`, { method: 'POST', body }),
    // 按订阅放行（Noder 控制台）：{id} 支持 subscriptionId 或 externalOrderNo。
    deliver: (id: string) => request<{ code: number; message: string; data: { subscriptionId: string; status: string; startsAt?: string } }>(
      `/api/admin/subscriptions/${encodeURIComponent(id)}/deliver`,
      { method: 'POST' },
    ),
    pending: (params?: { q?: string; country?: string; page?: number; limit?: number }) => {
      const qs = new URLSearchParams()
      if (params)
        for (const [k, v] of Object.entries(params)) {
          if (v === undefined || v === null || v === '') continue
          qs.set(k, String(v))
        }
      const suffix = qs.toString() ? `?${qs}` : ''
      return request<PendingSubscriptionPage>(`/api/admin/subscriptions/pending${suffix}`).then(r => (r as unknown as { data: PendingSubscriptionPage }).data ?? r as unknown as PendingSubscriptionPage)
    },
    // 等待 Agent 派发（Noder 控制台）：provision deferred 分支、等 applied 回执的单子。
    awaitingDispatch: (params?: { q?: string; country?: string; page?: number; limit?: number }) => {
      const qs = new URLSearchParams()
      if (params)
        for (const [k, v] of Object.entries(params)) {
          if (v === undefined || v === null || v === '') continue
          qs.set(k, String(v))
        }
      const suffix = qs.toString() ? `?${qs}` : ''
      return request<AwaitingDispatchPage>(`/api/admin/subscriptions/awaiting-dispatch${suffix}`).then(r => (r as unknown as { data: AwaitingDispatchPage }).data ?? r as unknown as AwaitingDispatchPage)
    },
    // 等待派发汇总（侧边栏徽标轮询用）。
    awaitingDispatchStats: () => request<AwaitingDispatchStats>(`/api/admin/subscriptions/awaiting-dispatch/stats`).then(r => (r as unknown as { data: AwaitingDispatchStats }).data ?? r as unknown as AwaitingDispatchStats),
    // 内转交付（Noder 控制台）：“完成”按钮只传 subscriptionId + endpointId。
    assign: (id: string, endpointId: string) => request<{ code: number; message: string; data: { subscriptionId: string; externalOrderNo: string; status: string; endpointId: string; agentBound?: boolean; warning?: string } }>(
      `/api/admin/subscriptions/${encodeURIComponent(id)}/assign`,
      { method: 'POST', body: { endpointId } },
    ),
  },
  releaseLogs: {
    list: (params?: {
      page?: number
      limit?: number
      page_size?: number
      subscription_id?: string
      endpoint_id?: number
      credential_id?: string
      external_ref?: string
      caller_ip?: string
      request_id?: string
      http_status?: number
      business_code?: number
      error_code?: string
      delivered?: boolean
      agent_online?: boolean
      since?: string
      until?: string
      q?: string
    }) => {
      const qs = new URLSearchParams()
      if (params)
        for (const [k, v] of Object.entries(params)) {
          if (v === undefined || v === null || v === '') continue
          qs.set(k, String(v))
        }
      const suffix = qs.toString() ? `?${qs}` : ''
      return request<{ items: import('./types').ServiceReleaseLog[]; total: number; page: number; limit: number; total_pages: number }>(`/api/admin/service-release-logs${suffix}`).then(r => (r as unknown as { data: { items: import('./types').ServiceReleaseLog[]; total: number; page: number; limit: number; total_pages: number } }).data ?? r as unknown as { items: import('./types').ServiceReleaseLog[]; total: number; page: number; limit: number; total_pages: number })
    },
    get: (id: number) => request<import('./types').ServiceReleaseLog>(`/api/admin/service-release-logs/${id}`).then(r => (r as unknown as { data: import('./types').ServiceReleaseLog }).data ?? r as unknown as import('./types').ServiceReleaseLog),
    stats: (params?: { since?: string; until?: string }) => {
      const qs = new URLSearchParams()
      if (params?.since) qs.set('since', params.since)
      if (params?.until) qs.set('until', params.until)
      const suffix = qs.toString() ? `?${qs}` : ''
      return request<import('./types').ServiceReleaseLogStats>(`/api/admin/service-release-logs/stats${suffix}`).then(r => (r as unknown as { data: import('./types').ServiceReleaseLogStats }).data ?? r as unknown as import('./types').ServiceReleaseLogStats)
    },
  },
  // Mall 侧全量请求审计（service_request_logs）：/api/service/* 的 HTTP 层记录。
  requestLogs: {
    list: (params?: {
      page?: number
      limit?: number
      route?: string
      resource?: string
      http_status?: number
      caller_ip?: string
      request_id?: string
      since?: string
      until?: string
    }) => {
      const qs = new URLSearchParams()
      if (params)
        for (const [k, v] of Object.entries(params)) {
          if (v === undefined || v === null || v === '') continue
          qs.set(k, String(v))
        }
      const suffix = qs.toString() ? `?${qs}` : ''
      return request<import('./types').ServiceRequestLogPage>(`/api/admin/service-request-logs${suffix}`).then(r => (r as unknown as { data: import('./types').ServiceRequestLogPage }).data ?? r as unknown as import('./types').ServiceRequestLogPage)
    },
    stats: (params?: { since?: string; until?: string }) => {
      const qs = new URLSearchParams()
      if (params?.since) qs.set('since', params.since)
      if (params?.until) qs.set('until', params.until)
      const suffix = qs.toString() ? `?${qs}` : ''
      return request<import('./types').ServiceRequestLogStats>(`/api/admin/service-request-logs/stats${suffix}`).then(r => (r as unknown as { data: import('./types').ServiceRequestLogStats }).data ?? r as unknown as import('./types').ServiceRequestLogStats)
    },
  },
  // 统一请求审计（request_logs）：Mall 入站 / Agent 入站 / Noder 出站。
  unifiedLogs: {
    list: (params?: {
      page?: number
      limit?: number
      source?: string
      direction?: string
      method?: string
      route?: string
      resource?: string
      http_status?: number
      caller_ip?: string
      request_id?: string
      since?: string
      until?: string
    }) => {
      const qs = new URLSearchParams()
      if (params)
        for (const [k, v] of Object.entries(params)) {
          if (v === undefined || v === null || v === '') continue
          qs.set(k, String(v))
        }
      const suffix = qs.toString() ? `?${qs}` : ''
      return request<import('./types').RequestLogPage>(`/api/admin/request-logs${suffix}`).then(r => (r as unknown as { data: import('./types').RequestLogPage }).data ?? r as unknown as import('./types').RequestLogPage)
    },
    stats: (params?: { since?: string; until?: string }) => {
      const qs = new URLSearchParams()
      if (params?.since) qs.set('since', params.since)
      if (params?.until) qs.set('until', params.until)
      const suffix = qs.toString() ? `?${qs}` : ''
      return request<import('./types').RequestLogStats>(`/api/admin/request-logs/stats${suffix}`).then(r => (r as unknown as { data: import('./types').RequestLogStats }).data ?? r as unknown as import('./types').RequestLogStats)
    },
  },
  // Noder→Mall 回调外发箱（放行日志看不到的另一半）：pending/retry/sent/failed + 一键重发。
  webhookEvents: {
    list: (params?: {
      page?: number
      limit?: number
      status?: string
      event_type?: string
      subscription_id?: string
      external_order_no?: string
      q?: string
    }) => {
      const qs = new URLSearchParams()
      if (params)
        for (const [k, v] of Object.entries(params)) {
          if (v === undefined || v === null || v === '') continue
          qs.set(k, String(v))
        }
      const suffix = qs.toString() ? `?${qs}` : ''
      return request<import('./types').WebhookEventPage>(`/api/admin/webhook-events${suffix}`).then(r => (r as unknown as { data: import('./types').WebhookEventPage }).data ?? r as unknown as import('./types').WebhookEventPage)
    },
    stats: () => request<import('./types').WebhookEventStats>(`/api/admin/webhook-events/stats`).then(r => (r as unknown as { data: import('./types').WebhookEventStats }).data ?? r as unknown as import('./types').WebhookEventStats),
    get: (id: string | number) => request<import('./types').WebhookEvent>(`/api/admin/webhook-events/${encodeURIComponent(String(id))}`).then(r => (r as unknown as { data: import('./types').WebhookEvent }).data ?? r as unknown as import('./types').WebhookEvent),
    retry: (id: string | number) => request<import('./types').WebhookEvent>(`/api/admin/webhook-events/${encodeURIComponent(String(id))}/retry`, { method: 'POST' }).then(r => (r as unknown as { data: import('./types').WebhookEvent }).data ?? r as unknown as import('./types').WebhookEvent),
    bulkRetry: (body?: { ids?: (string | number)[]; status?: string }) => request<{ retried: number }>(`/api/admin/webhook-events/retry`, { method: 'POST', body: body ?? {} }).then(r => (r as unknown as { data: { retried: number } }).data ?? r as unknown as { retried: number }),
  },
  // 用户侧节点 JSON（无需 Admin Token）
  userNodes: async (token: string): Promise<Record<string, unknown>[]> => {
    const res = await fetch(`${apiBase()}/api/user/nodes?token=${encodeURIComponent(token)}`)
    if (!res.ok) throw new ApiError(res.status, `节点列表拉取失败 (${res.status})`)
    return res.json()
  },
  // 管理台：获取用户凭证观测数据
  userCredentialsOverview: (userId: number) => request<CredentialOverview[]>(
    `/api/admin/users/${userId}/credentials`,
  ),
}
