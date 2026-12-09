import { ref } from 'vue'
import type { Ref } from 'vue'
import { useI18n } from 'vue-i18n'

import { updateConversation } from '../api'
import type { ChatSession } from '../components/chat/chat-types'
import { errorDetail } from '../utils/apiError'
import { notify } from '../utils/notify'

export interface SessionMetaDeps {
  sessions: Ref<ChatSession[]>
  persistSessions: () => void
}

export function useSessionMeta(deps: SessionMetaDeps) {
  const { t } = useI18n()
  const { sessions, persistSessions } = deps

  function sortSessions() {
    sessions.value = [...sessions.value].sort((a, b) => {
      if (!!a.pinned !== !!b.pinned) return a.pinned ? -1 : 1
      return new Date(b.updated_at || 0).getTime() - new Date(a.updated_at || 0).getTime()
    })
  }

  async function togglePin(id: string, pinned: boolean) {
    const s = sessions.value.find(x => x.id === id)
    if (!s) return
    const prev = s.pinned
    s.pinned = pinned
    sortSessions()
    persistSessions()
    try {
      await updateConversation(id, { pinned })
    } catch {
      s.pinned = prev
      sortSessions()
      persistSessions()
      notify.error(t('errors.pin_failed'))
    }
  }

  async function setSessionTag(id: string, tag: string) {
    const s = sessions.value.find(x => x.id === id)
    if (!s) return
    const prev = s.tag
    s.tag = tag || undefined
    sortSessions()
    persistSessions()
    try {
      await updateConversation(id, { tag: tag || '' })
      notify.success(tag ? t('settings.tag_set_tag', { tag }) : t('common.tags_cleared'))
    } catch {
      s.tag = prev
      sortSessions()
      persistSessions()
      notify.error(t('errors.failed_to_save_tag'))
    }
  }

  const renameTarget = ref<ChatSession | null>(null)
  const renameDraft = ref('')
  const renaming = ref(false)

  function openRename(id: string, currentTitle: string) {
    const s = sessions.value.find(x => x.id === id)
    if (!s) return
    renameTarget.value = s
    renameDraft.value = currentTitle
  }

  async function confirmRename() {
    const target = renameTarget.value
    const title = renameDraft.value.trim()
    if (!title || !target) return
    renaming.value = true
    try {
      await updateConversation(target.id, { title })
      const s = sessions.value.find(x => x.id === target.id)
      if (s) s.title = title
      persistSessions()
      notify.success(t('common.renamed'))
      renameTarget.value = null
    } catch (e) {
      notify.error(t('errors.rename_failed') + errorDetail(e, t('errors.network_error_2')))
    } finally {
      renaming.value = false
    }
  }

  return {
    sortSessions,
    togglePin,
    setSessionTag,
    renameTarget,
    renameDraft,
    renaming,
    openRename,
    confirmRename,
  }
}
