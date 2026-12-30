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
