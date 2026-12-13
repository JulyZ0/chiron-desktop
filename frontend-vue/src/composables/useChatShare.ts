import { copyTextOrThrow } from '../utils/clipboard'
import { computed, ref } from 'vue'
import type { Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { message } from 'ant-design-vue'

import { createShare, getActiveShare, revokeShare } from '../api'
import type { ShareInfo } from '../api'
import { useAuthStore } from '../stores/auth'
import type { ChatItem, ChatSession } from '../components/chat/chat-types'
import { serverErrorMessage } from '../utils/apiError'
import { resolveShareUrl, safeShareUrl, isLoopbackUrl, ShareLinkUnavailableError } from '../utils/shareLink'

export interface ChatShareDeps {
  items: Ref<ChatItem[]>
  sessions: Ref<ChatSession[]>
  activeSessionId: Ref<string>
  switchSession: (id: string) => Promise<void>
}

export function useChatShare(deps: ChatShareDeps) {
  const { t } = useI18n()
  const authStore = useAuthStore()
  const { items, sessions, activeSessionId, switchSession } = deps

  const shareOpen = ref(false)
  const shareTarget = ref<ChatSession | null>(null)
  const shareInfo = ref<(ShareInfo & { url?: string }) | null>(null)
  const shareLoading = ref(false)
  const shareRevoking = ref(false)
  const shareError = ref('')
  const shareMessageIds = ref<string[]>([])

  const isGuest = computed(() => !authStore.user)

  const shareCandidates = computed(() => items.value
    .filter((it): it is Extract<ChatItem, { kind: 'text' }> =>
      it.kind === 'text' && (it.role === 'user' || it.role === 'assistant') && !!it.id)
    .map(it => ({
      id: it.id as string,
      role: it.role,
      preview: (it.content || '').replace(/\s+/g, ' ').trim().slice(0, 56),
    })))

  async function openShare(id: string) {
    const s = sessions.value.find(x => x.id === id)
    if (!s) return
    if (id !== activeSessionId.value) {
      await switchSession(id)
    }
    shareTarget.value = s
    shareInfo.value = null
    shareError.value = ''
    shareMessageIds.value = shareCandidates.value.map(c => c.id)
    if (!isGuest.value) {
      try { shareInfo.value = await getActiveShare(s.id) } catch { }
    }
    shareOpen.value = true
  }

  function toggleShareMessage(id: string) {
    const i = shareMessageIds.value.indexOf(id)
    if (i >= 0) shareMessageIds.value.splice(i, 1)
    else shareMessageIds.value.push(id)
  }

  async function generateShare() {
    if (!shareTarget.value) return
    if (shareMessageIds.value.length === 0) { message.warning(t('chat.please_select_at_least_one_message_to_share')); return }
    shareLoading.value = true
    shareError.value = ''
    try {
      shareInfo.value = await createShare(shareTarget.value.id, shareMessageIds.value)
    } catch (e) {
      shareError.value = serverErrorMessage(e, t('errors.failed_to_generate_share_link'))
    } finally {
      shareLoading.value = false
    }
  }

  async function revokeCurrentShare() {
    if (!shareTarget.value || !shareInfo.value) return
    shareRevoking.value = true
    try {
      await revokeShare(shareTarget.value.id)
      shareInfo.value = null
      message.success(t('errors.share_cancelled_link_is_invalid'))
    } catch {
      message.error(t('errors.failed_to_cancel_sharing'))
    } finally {
      shareRevoking.value = false
    }
  }

  function shareUrl(): string {
    return safeShareUrl(shareInfo.value?.url, window.location.origin, shareInfo.value?.share_id || '')
  }

  const shareLinkUnavailable = computed(() => Boolean(shareInfo.value) && !shareUrl())

  // 桌面版默认没有对外地址，服务端回落到 http://127.0.0.1:<端口>。
  // 这种链接在本机能打开，但发出去谁都打不开 —— 复制后必须说清楚。
  const shareLinkLocalOnly = computed(() => isLoopbackUrl(shareUrl()))

  async function copyShareLink() {
    try {
      const url = resolveShareUrl(
        shareInfo.value?.url,
        window.location.origin,
        shareInfo.value?.share_id || '',
      )
      await copyTextOrThrow(url)
      if (isLoopbackUrl(url)) message.warning(t('common.share_link_local_only_copied'))
      else message.success(t('common.link_copied'))
    } catch (e) {
      if (e instanceof ShareLinkUnavailableError) {
        message.error(t('errors.share_link_unavailable_please_configure_public_base_url'))
        return
      }
      message.error(t('errors.copy_failed'))
    }
  }

  return {
    shareOpen, shareTarget, shareInfo, shareLoading, shareRevoking, shareError,
    shareMessageIds, isGuest, shareCandidates, shareLinkUnavailable, shareLinkLocalOnly,
    openShare, toggleShareMessage, generateShare, revokeCurrentShare, shareUrl, copyShareLink,
  }
}
