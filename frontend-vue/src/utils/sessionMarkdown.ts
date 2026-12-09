import { t } from '../i18n'


import type { ChatItem, TextItem } from '../components/chat/chat-types'

const ROLE_HEADING: Record<TextItem['role'], string> = {
  user: t('admin.user'),
  assistant: t('common.assistant'),
}

export function sessionToMarkdown(items: readonly ChatItem[], title?: string): string {
  const blocks: string[] = []
  const heading = (title || '').trim()
  if (heading) blocks.push(`# ${heading}`)

  for (const item of items) {
    if (item.kind !== 'text') continue
    const text = (item as TextItem).content?.trim()
    if (!text) continue
    blocks.push(ROLE_HEADING[(item as TextItem).role] || t('chat.messages'), text)
  }

  if (blocks.length === 0) return ''
  return `${blocks.join('\n\n')}\n`
}
