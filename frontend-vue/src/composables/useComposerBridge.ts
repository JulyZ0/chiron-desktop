import { computed, ref, watch, nextTick, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { notify } from '../utils/notify'
import {
  addToOutbox,
  bumpRetryCount,
  clearOutbox,
  readOutbox,
  removeFromOutbox,
  type OutboxEntry,
} from '../components/chat/failedOutbox'
import { buildWorkbenchContext, MAX_CONTEXT_KBS, type ContextChip } from '../components/chat/contextChips'
import { buildPrefillText, setChatPrefill, takeChatPrefill } from '../components/chat/chatPrefill'
import type { ChatAttachment } from '../components/chat/chat-types'

export interface ComposerHandle {
  focus: () => void
  insertText: (text: string) => void
  setDraft: (text: string) => void
  setCommandDraft: (cmd: string) => void
  restoreDraft: (text: string, attachments?: ChatAttachment[]) => void
  attachProjectFile: (path: string, name: string) => void | Promise<void>
}

export interface UseComposerBridgeOptions {
  sessionId: () => string
  userId: () => string | undefined
  contextChips: () => ContextChip[]
  setContextChips: (chips: ContextChip[]) => void
  persistRuntime: (patch: Record<string, unknown>) => void
  sendMessage: (
    text: string,
    attachments?: ChatAttachment[],
    opts?: { clientMsgId?: string },
  ) => Promise<boolean>
}

export interface ComposerBridge {
  chatInputRef: Ref<ComposerHandle | null>
  onQuoteText: (text: string) => void
  onWorkbenchReference: (payload: { path: string; name: string }) => void
  onMentionAdd: (p: { type: string; id: string; name: string }) => void
  applyChatPrefill: () => Promise<void>
  outbox: Ref<OutboxEntry[]>
  outboxPreview: Ref<Array<{ id: string; preview: string; attachmentCount: number }>>
  refreshOutbox: () => void
  retrieveOutbox: (id: string) => void
  retryOutbox: () => Promise<void>
  discardOutbox: () => void
  queueFailedSend: (
    sessionId: string,
    text: string,
    attachments?: ChatAttachment[],
    clientMsgId?: string,
  ) => void
}

export function useComposerBridge(options: UseComposerBridgeOptions): ComposerBridge {
  const { t } = useI18n()

  const chatInputRef = ref<ComposerHandle | null>(null)

  function onQuoteText(text: string) {
    chatInputRef.value?.insertText?.(text)
  }

  async function applyChatPrefill(): Promise<void> {
    const prefill = takeChatPrefill()
    if (!prefill) return
    const text = buildPrefillText(prefill)
    await nextTick()
    if (chatInputRef.value?.insertText) {
      chatInputRef.value.insertText(text)
    } else {
      setChatPrefill(prefill)
    }
  }

  function onWorkbenchReference(payload: { path: string; name: string }) {
    void chatInputRef.value?.attachProjectFile?.(payload.path, payload.name)
  }

  const MENTION_CHIP_LABEL = computed<Record<string, string>>(() => ({
    kb: t('knowledge.knowledge_base'), agent: 'Agent', skill: t('agent.skill'), plugin: t('common.plugin'),
  }))

  function onMentionAdd(p: { type: string; id: string; name: string }) {
    const chips = options.contextChips()
    if (chips.some(c => c.type === p.type && c.value === p.id)) return
    if (p.type === 'kb' && chips.filter(c => c.type === 'kb').length >= MAX_CONTEXT_KBS) {
      notify.warning(t('knowledge.max_knowledge_bases_n', { n: MAX_CONTEXT_KBS }))
      return
    }
    const next: ContextChip[] = [
      ...chips,
      {
        type: p.type as ContextChip['type'],
        label: `${MENTION_CHIP_LABEL.value[p.type] || p.type} ${p.name}`,
        value: p.id,
      },
    ]
    options.setContextChips(next)
    options.persistRuntime({ context: buildWorkbenchContext(next) })
  }

  const outbox = ref<OutboxEntry[]>([])

  function refreshOutbox() {
    const sid = options.sessionId()
    outbox.value = sid ? readOutbox(sid, options.userId()) : []
  }
  watch(options.sessionId, refreshOutbox, { immediate: true })

  const outboxPreview = computed(() => outbox.value.map(e => ({
    id: e.id,
    preview: e.content.replace(/\s+/g, ' ').trim().slice(0, 200),
    attachmentCount: e.attachments?.length ?? 0,
  })))

  function retrieveOutbox(id: string) {
    const sid = options.sessionId()
    if (!sid) return
    const entry = outbox.value.find(e => e.id === id)
    if (!entry) return
    removeFromOutbox(sid, options.userId(), id)
    refreshOutbox()
    chatInputRef.value?.restoreDraft?.(entry.content, entry.attachments)
  }

  async function retryOutbox() {
    const sid = options.sessionId()
    if (!sid) return
    const uid = options.userId()
    for (const entry of readOutbox(sid, uid)) {
      const ok = await options.sendMessage(entry.content, entry.attachments, {
        clientMsgId: entry.clientMsgId,
      })
      if (ok) removeFromOutbox(sid, uid, entry.id)
      else bumpRetryCount(sid, uid, entry.id)
    }
    refreshOutbox()
  }

  function discardOutbox() {
    const sid = options.sessionId()
    if (!sid) return
    clearOutbox(sid, options.userId())
    refreshOutbox()
  }

  function queueFailedSend(
    sessionId: string,
    text: string,
    attachments?: ChatAttachment[],
    clientMsgId?: string,
  ) {
    outbox.value = addToOutbox(sessionId, options.userId(), { content: text, attachments, clientMsgId })
  }

  return {
    chatInputRef,
    onQuoteText,
    onWorkbenchReference,
    onMentionAdd,
    applyChatPrefill,
    outbox,
    outboxPreview,
    refreshOutbox,
    retrieveOutbox,
    retryOutbox,
    discardOutbox,
    queueFailedSend,
  }
}
