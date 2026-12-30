// sing-box 官方图形客户端 deeplink 生成。
// 官方定义（sing-box 客户端通用说明 /clients/general/ 的 URL Scheme）：
//   sing-box://import-remote-profile?url=urlEncodedURL#urlEncodedName
// 即 url 查询项放完整 URL 编码的远程配置地址，# 后放 URL 编码的配置名称。
// 前提：被导入的 URL 必须返回完整 sing-box JSON 配置（Remote Profile）；
// base64/Clash 节点列表订阅不能直接导入，本函数只负责拼链接，不做格式转换。

export const SING_BOX_IMPORT_SCHEME = 'sing-box://import-remote-profile'

/** 校验订阅 URL：只做形状检查（http/https、无空白），不改写原字符串 */
export function validateSubscriptionUrl(raw: string): { ok: true; url: string } | { ok: false; error: string } {
  const url = raw.trim()
  if (!url) return { ok: false, error: '请先填入订阅链接' }
  if (/\s/.test(url)) return { ok: false, error: '订阅链接不能包含空白字符，请检查是否粘贴完整（一行）' }
  let parsed: URL
  try {
    parsed = new URL(url)
  } catch {
    return { ok: false, error: '订阅链接格式不正确：无法解析为 URL' }
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    return { ok: false, error: `订阅链接必须是 http/https 链接（当前：${parsed.protocol}）` }
  }
  if (!parsed.hostname) return { ok: false, error: '订阅链接缺少主机名' }
  // 返回用户原样字符串（仅去首尾空白）：token 等查询参数一字不改，避免 URL 归一化破坏签名
  return { ok: true, url }
}

/**
 * 生成一键导入 deeplink。
 * name 为空/纯空白时省略 #名称 部分，由客户端自行命名；
 * 非空时作为 fragment 做 encodeURIComponent（空格 → %20）。
 * @throws Error 订阅 URL 不合法时抛出，message 为可直接展示的中文提示
 */
export function buildSingBoxImportLink(subscriptionUrl: string, name = ''): string {
  const checked = validateSubscriptionUrl(subscriptionUrl)
  if (!checked.ok) throw new Error(checked.error)
  const trimmedName = name.trim()
  const base = `${SING_BOX_IMPORT_SCHEME}?url=${encodeURIComponent(checked.url)}`
  return trimmedName ? `${base}#${encodeURIComponent(trimmedName)}` : base
}

export interface DeepLinkImportParams {
  subscriptionUrl: string
  name: string
  source: 'hash' | 'query' | null
}

export const URL_PARAM_KEYS = ['url', 'sub', 'subscription'] as const
export const NAME_PARAM_KEYS = ['name', 'title', 'profile'] as const

function pickParam(params: URLSearchParams, keys: readonly string[]): string {
  for (const key of keys) {
    const value = params.get(key)?.trim()
    if (value) return value
  }
  return ''
}

/**
 * 从页面 URL 解析链接传参，支持两种形式（hash 优先）：
 *   分享直达：  https://tools.ryugo.org/#url=<encodeURIComponent(订阅链接)>&name=<名称>
 *   普通查询：  https://tools.ryugo.org/?url=<encodeURIComponent(订阅链接)>&name=<名称>
 * 订阅链接别名 url/sub/subscription，名称别名 name/title/profile。
 * hash 版的 token 不会发送到服务器、不进访问日志，推荐分享时用 hash 版。
 */
export function parseDeepLinkImportParams(loc: { search: string; hash: string }): DeepLinkImportParams {
  const hashBody = loc.hash.replace(/^#\/?/, '')
  if (hashBody.includes('=')) {
    const hashParams = new URLSearchParams(hashBody)
    const subscriptionUrl = pickParam(hashParams, URL_PARAM_KEYS)
    if (subscriptionUrl) {
      return { subscriptionUrl, name: pickParam(hashParams, NAME_PARAM_KEYS), source: 'hash' }
    }
  }
  const queryParams = new URLSearchParams(loc.search)
  const subscriptionUrl = pickParam(queryParams, URL_PARAM_KEYS)
  if (subscriptionUrl) {
    return { subscriptionUrl, name: pickParam(queryParams, NAME_PARAM_KEYS), source: 'query' }
  }
  return { subscriptionUrl: '', name: '', source: null }
}

/**
 * 生成 tools 页直达链接（hash 传参版）：打开即在「一键导入」页生成同一 deeplink。
 * 默认域名为 CF 部署的 tools.ryugo.org；自部署时可传页面自身基址覆盖。
 * @throws Error 订阅 URL 不合法时抛出（同 buildSingBoxImportLink）
 */
export function buildToolsDirectLink(
  subscriptionUrl: string,
  name = '',
  baseUrl = 'https://tools.ryugo.org',
): string {
  const checked = validateSubscriptionUrl(subscriptionUrl)
  if (!checked.ok) throw new Error(checked.error)
  const base = baseUrl.replace(/\/+$/, '')
  const trimmedName = name.trim()
  const namePart = trimmedName ? `&name=${encodeURIComponent(trimmedName)}` : ''
  return `${base}/#url=${encodeURIComponent(checked.url)}${namePart}`
}

/** 不抛错版本：校验失败返回 null + error 文案，供输入中实时预览 */
export function buildSingBoxImportLinkSafe(
  subscriptionUrl: string,
  name = '',
): { ok: true; link: string } | { ok: false; error: string } {
  try {
    return { ok: true, link: buildSingBoxImportLink(subscriptionUrl, name) }
  } catch (cause) {
    return { ok: false, error: cause instanceof Error ? cause.message : '订阅链接不正确' }
  }
}
