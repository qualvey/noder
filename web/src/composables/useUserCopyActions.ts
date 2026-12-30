import { inject, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { api } from '../api'
import type { User } from '../types'
import { buildMihomoLink, buildSingPackLink, buildSubLink, buildXrayLink, copyText } from '../utils'
import { buildSingBoxImportLink, buildToolsDirectLink } from '../tools/deeplink'
import { ToastKey } from '../injectionKeys'
import type { ContextMenuItem } from '../components/ContextMenu.vue'

export interface UserCtxMenu {
  x: number
  y: number
  user: User
}

/**
 * 用户行右键菜单的全部复制操作。
 * 收拢原本散落在 UsersView 中的 8 个 copy* 函数与菜单项装配。
 */
export function useUserCopyActions(
  ctxMenu: Ref<UserCtxMenu | null>,
  closeCtxMenu: () => void,
  openTemplateBranchModal: () => void,
) {
  const { t } = useI18n()
  const toast = inject(ToastKey)

  function copySubLink() {
    const user = ctxMenu.value?.user
    if (!user) return
    copyText(buildSubLink(user.token)).then((ok) => {
      toast?.(ok ? t('users.subLinkCopied') : t('common.copyFailed'), ok ? 'info' : 'error')
    })
    closeCtxMenu()
  }

  // 复制 sing-box 一键导入 deeplink（官方客户端 sing-box://import-remote-profile，名称为用户名）
  function copySingboxDeeplink() {
    const user = ctxMenu.value?.user
    if (!user) return
    closeCtxMenu()
    try {
      copyText(buildSingBoxImportLink(buildSubLink(user.token), user.name)).then((ok) => {
        toast?.(ok ? t('users.singboxDeeplinkCopied') : t('common.copyFailed'), ok ? 'info' : 'error')
      })
    } catch (e) {
      toast?.((e as Error).message, 'error')
    }
  }

  // 复制 tools 直达链接（打开即自动生成同一 deeplink，适合发给别人用浏览器导入）
  function copyDirectLink() {
    const user = ctxMenu.value?.user
    if (!user) return
    closeCtxMenu()
    try {
      copyText(buildToolsDirectLink(buildSubLink(user.token), user.name)).then((ok) => {
        toast?.(ok ? t('users.directLinkCopied') : t('common.copyFailed'), ok ? 'info' : 'error')
      })
    } catch (e) {
      toast?.((e as Error).message, 'error')
    }
  }

  function copyMihomoLink() {
    const user = ctxMenu.value?.user
    if (!user) return
    copyText(buildMihomoLink(user.token)).then((ok) => {
      toast?.(ok ? t('users.mihomoLinkCopied') : t('common.copyFailed'), ok ? 'info' : 'error')
    })
    closeCtxMenu()
  }

  function copyXrayLink() {
    const user = ctxMenu.value?.user
    if (!user) return
    copyText(buildXrayLink(user.token)).then((ok) => {
      toast?.(ok ? t('users.xrayLinkCopied') : t('common.copyFailed'), ok ? 'info' : 'error')
    })
    closeCtxMenu()
  }

  async function copyNodes() {
    const user = ctxMenu.value?.user
    if (!user) return
    closeCtxMenu()
    try {
      const nodes = await api.userNodes(user.token)
      const formattedText = nodes.map((node) => JSON.stringify(node, null, 2)).join(',\n')
      const ok = await copyText(formattedText)
      toast?.(ok ? t('users.nodesJsonCopied') : t('common.copyFailed'), ok ? 'info' : 'error')
    } catch (e) {
      toast?.((e as Error).message, 'error')
    }
  }

  // 用户级无单一凭证：取首个授权实例的凭证材料（全量以凭证弹窗为准）。
  function firstCredentialMaterial(user: User) {
    const ep = user.endpoints?.find((e) => e.uuid) || user.endpoints?.[0]
    return { uuid: ep?.uuid ?? '', password: ep?.password ?? '' }
  }

  async function copyUser() {
    const user = ctxMenu.value?.user
    if (!user) return
    closeCtxMenu()
    try {
      const material = firstCredentialMaterial(user)
      const payload = {
        name: user.name,
        uuid: material.uuid,
        password: material.password,
      }
      await navigator.clipboard.writeText(JSON.stringify(payload, null, 2))
      toast?.(t('users.userCopied'), 'success')
    } catch (e) {
      toast?.((e as Error).message, 'error')
    }
  }

  // Copy the credential object accepted by Xray VLESS users/clients.
  async function copyXrayUser() {
    const user = ctxMenu.value?.user
    if (!user) return
    closeCtxMenu()
    const payload = {
      id: firstCredentialMaterial(user).uuid,
      email: user.name,
    }
    const ok = await copyText(JSON.stringify(payload, null, 2))
    toast?.(ok ? t('users.xrayUserCopied') : t('common.copyFailed'), ok ? 'info' : 'error')
  }

  function copyValue(val: string | undefined | null, label: string) {
    if (!val || val === '-') return
    copyText(val).then((ok) => {
      toast?.(ok ? t('users.copiedToClipboard', { label }) : t('common.copyFailed'), ok ? 'info' : 'error')
    })
  }

  function copyToken() {
    const user = ctxMenu.value?.user
    if (!user) return
    closeCtxMenu()
    copyText(user.token).then((ok) => {
      toast?.(ok ? t('users.tokenCopied') : t('common.copyFailed'), ok ? 'info' : 'error')
    })
  }

  // 复制瘦包下载链接（服务端按用户渲染：内核 + launcher + config.yaml）
  function copySingPackLink(channel: 'stable' | 'beta') {
    const user = ctxMenu.value?.user
    if (!user) return
    closeCtxMenu()
    const url = buildSingPackLink(user.token, channel)
    copyText(url).then((ok) => {
      toast?.(ok ? t('users.singPackLinkCopied', { channel }) : t('common.copyFailed'), ok ? 'info' : 'error')
    })
  }

  const ctxMenuItems = (): ContextMenuItem[] => {
    const items: ContextMenuItem[] = [
      { label: t('users.menu.copyToken'), icon: 'key', onClick: copyToken },
      { label: t('users.menu.copySingbox'), icon: 'copy', onClick: copySubLink },
      { label: t('users.menu.copySingboxDeeplink'), icon: 'bolt', onClick: copySingboxDeeplink },
      { label: t('users.menu.copyDirectLink'), icon: 'globe', onClick: copyDirectLink },
      { label: t('users.menu.copyMihomo'), icon: 'refresh', onClick: copyMihomoLink },
      { label: t('users.menu.copyXray'), icon: 'bolt', onClick: copyXrayLink },
      { label: t('users.menu.copyNodes'), icon: '📄', onClick: copyNodes },
      { label: t('users.menu.copyUser'), icon: '👤', onClick: copyUser },
      { label: t('users.menu.copyXrayUser'), icon: '🛠️', onClick: copyXrayUser },
    ]
    items.push({ label: t('users.menu.configDlHeader'), icon: '📦', divider: true, onClick: () => {} })
    items.push({ label: t('users.menu.copySingPack', { channel: 'stable' }), icon: '🔗', onClick: () => copySingPackLink('stable') })
    items.push({ label: t('users.menu.copySingPack', { channel: 'beta' }), icon: '🔗', onClick: () => copySingPackLink('beta') })
    items.push({ label: t('users.menu.templateBranch'), icon: '📝', divider: true, onClick: openTemplateBranchModal })
    return items
  }

  return { copySubLink, copySingboxDeeplink, copyDirectLink, copyMihomoLink, copyXrayLink, copyNodes, copyUser, copyXrayUser, copyValue, copyToken, copySingPackLink, ctxMenuItems }
}
