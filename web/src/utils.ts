// 通用工具函数
import { normalizeTransportType } from './constants'

export function escapeHtml(str: unknown): string {
  return String(str ?? '').replace(/[&<>"']/g, (c) => {
    const map: Record<string, string> = {
      '&': '&amp;',
      '<': '&lt;',
      '>': '&gt;',
      '"': '&quot;',
      "'": '&#39;',
    }
    return map[c]
  })
}

export function formatFileSize(bytes: number): string {
  if (bytes >= 1024 * 1024) return (bytes / 1024 / 1024).toFixed(1) + ' MB'
  if (bytes >= 1024) return (bytes / 1024).toFixed(1) + ' KB'
  return bytes + ' B'
}

export function randomUUID(): string {
  return crypto.randomUUID()
}

export function randomPassword(): string {
  return Math.random().toString(36).substring(2, 10) + Math.random().toString(36).substring(2, 10)
}

// 从粘贴文本中提取 uuid / password (兼容 yaml/json 写法)
export function parseCredentials(raw: string): { uuid?: string; password?: string } {
  const uuidMatch = raw.match(/["']?uuid["']?\s*[:=]\s*["']?([0-9a-fA-F-]{36})["']?/i)
  const pwdMatch = raw.match(/["']?password["']?\s*[:=]\s*["']?([^"'\s,}]+)["']?/i)
  return {
    uuid: uuidMatch ? uuidMatch[1] : undefined,
    password: pwdMatch ? pwdMatch[1] : undefined,
  }
}

// 从粘贴的 outbound JSON 解析节点字段
export function parseNodeJson(jsonStr: string): Partial<Record<string, unknown>> | null {
  try {
    const obj = JSON.parse(jsonStr)
    if (typeof obj !== 'object' || obj === null) return null
    return obj as Record<string, unknown>
  } catch {
    return null
  }
}

// 检测并解析 vless:// 链接
export function parseVlessUrl(urlStr: string): Partial<Record<string, unknown>> | null {
  const trimmed = urlStr.trim()
  if (!trimmed.startsWith('vless://')) return null

  try {
    const url = new URL(trimmed)
    if (url.protocol !== 'vless:') return null

    const uuid = url.username
    const server = url.hostname
    const port = url.port ? parseInt(url.port, 10) : 443
    const tag = url.hash ? decodeURIComponent(url.hash.substring(1)) : 'vless'

    if (!uuid || !server) return null

    const searchParams = url.searchParams
    const flow = searchParams.get('flow') || ''
    const security = searchParams.get('security') || 'reality'
    const sni = searchParams.get('sni') || ''
    const fp = searchParams.get('fp') || 'chrome'
    const pbk = searchParams.get('pbk') || ''
    const sid = searchParams.get('sid') || ''
    const transportType = normalizeTransportType(searchParams.get('type'))
    const path = searchParams.get('path') ? decodeURIComponent(searchParams.get('path')!) : ''

    const tls: Record<string, unknown> = { enabled: true }
    if (sni) tls.server_name = sni
    if (fp) tls.utls = { enabled: true, fingerprint: fp }
    if (security === 'reality' && pbk) {
      tls.reality = { enabled: true, public_key: pbk, short_id: sid }
    }

    // 构建 transport 配置（与 sing-box JSON 格式对齐）
    const transport: Record<string, unknown> = {}
    if (transportType !== 'direct') {
      transport.type = transportType
      if (path) transport.path = path
    }

    const result: Record<string, unknown> = {
      type: 'vless',
      tag,
      server,
      server_port: port,
      uuid,
      flow,
      tls,
      transport,
    }

    return result
  } catch {
    return null
  }
}

// 复制文本：优先 Clipboard API，非安全上下文（http://LAN IP）回落 execCommand
import { apiBase } from './api'

export async function copyText(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      return true
    }
  } catch {
    /* 落到旧方案 */
  }
  try {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    return ok
  } catch {
    return false
  }
}

// 用户订阅链接（兼容子路径反代：基于当前 origin + BASE_URL）
// 注意: base='./'(相对路径构建) 时 apiBase() 为 '.', 拼绝对 URL 必须剔除
export function apiLinkPrefix(): string {
  const b = apiBase()
  return b === '.' || b === '' ? '' : b
}

export function buildSubLink(token: string): string {
  return `${location.origin}${apiLinkPrefix()}/sub?token=${encodeURIComponent(token)}`
}

export function buildMihomoLink(token: string): string {
  return `${location.origin}${apiLinkPrefix()}/mihomo?token=${encodeURIComponent(token)}`
}

export function buildXrayLink(token: string): string {
  return `${location.origin}${apiLinkPrefix()}/xray?token=${encodeURIComponent(token)}`
}

export function buildDownloadLink(fileId: number, token: string): string {
  return `${location.origin}${apiLinkPrefix()}/dl/${fileId}?token=${encodeURIComponent(token)}`
}

// 瘦包下载链接（服务端按用户渲染：内核 + launcher + config.yaml）
export function buildSingPackLink(token: string, channel: 'stable' | 'beta' = 'stable'): string {
  return `${location.origin}${apiLinkPrefix()}/dl/sing-pack?token=${encodeURIComponent(token)}&channel=${channel}`
}

// xray 瘦包下载链接（服务端按用户渲染：xray.exe + launcher + config.json）
export function buildXrayPackLink(token: string, channel: 'stable' | 'beta' = 'stable'): string {
  return `${location.origin}${apiLinkPrefix()}/dl/xray-pack?token=${encodeURIComponent(token)}&channel=${channel}`
}
