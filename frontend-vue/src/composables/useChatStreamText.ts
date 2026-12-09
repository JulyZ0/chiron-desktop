import type { Ref } from 'vue'

import type { ChatAttachment, ChatItem, TextItem } from '../components/chat/chat-types'
import { splitThinking } from '../components/chat/chat-types'
import type { SessionRunState } from './useChatRunState'

export interface ChatStreamTextPort {
  items: Ref<ChatItem[]>
  streamState: () => SessionRunState
}

export function useChatStreamText({ items, streamState }: ChatStreamTextPort) {
  let itemIdSeq = 0
  function genItemId(): string {
    return `msg_${Date.now().toString(36)}_${itemIdSeq++}`
  }

  function resetStreamState(): void {
    const st = streamState()
    st.streamBuf = ''
    st.streamTextId = ''
    st.streamReasonId = ''
    st.streamStatsId = ''
  }

  function appendUserText(text: string, attachments?: ChatAttachment[]): void {
    items.value.push({ kind: 'text', role: 'user', content: text, id: genItemId(), attachments })
  }

  function onThinkingChunk(text: string): void {
    if (!text) return
    const st = streamState()
    const existing = items.value.find(it => it.id === st.streamReasonId)
    if (existing?.kind === 'reasoning') {
      existing.content += text
      return
    }
    const id = genItemId()
    st.streamReasonId = id
    items.value.push({ kind: 'reasoning', content: text, streaming: true, id })
  }

  function onTextChunk(text: string): void {
    const st = streamState()
    st.streamBuf += text
    const { reasoning, body } = splitThinking(st.streamBuf, { loose: true })
    if (reasoning) {
      const existing = items.value.find(it => it.id === st.streamReasonId)
      if (existing?.kind === 'reasoning') {
        existing.content = reasoning
      } else {
        const id = genItemId()
        st.streamReasonId = id
        items.value.push({ kind: 'reasoning', content: reasoning, streaming: true, id })
      }
    }
    if (body) {
      const existing = items.value.find(it => it.id === st.streamTextId)
      if (existing?.kind === 'text' && existing.role === 'assistant') {
        ;(existing as TextItem).content = body
      } else {
        const id = genItemId()
        st.streamTextId = id
        items.value.push({ kind: 'text', role: 'assistant', content: body, streaming: true, id })
      }
    }
  }

  function flushStreamingFlags(): void {
    for (const it of items.value) {
      if (it.kind === 'text' && it.streaming) it.streaming = false
      if (it.kind === 'reasoning' && it.streaming) it.streaming = false
      if (it.kind === 'tool_call' && it.status === 'running') it.status = 'done'
    }
    resetStreamState()
  }

  return {
    genItemId,
    resetStreamState,
    appendUserText,
    onThinkingChunk,
    onTextChunk,
    flushStreamingFlags,
  }
}
