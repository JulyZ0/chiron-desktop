import { t } from '../i18n'


import type { ChatItem, TextItem } from '../components/chat/chat-types'
import { sessionToMarkdown } from './sessionMarkdown'

export interface AgentDraft {
  name: string
  description: string
  system_prompt: string
}

export interface AgentBindingFields {
  kb_id?: string
  skills?: string[]
  plugins?: string[]
}

function stringList(raw: unknown): string[] {
  const out: string[] = []
  const push = (value: unknown) => {
    if (typeof value !== 'string') return
    const trimmed = value.trim()
    if (trimmed && !out.includes(trimmed)) out.push(trimmed)
  }
  if (Array.isArray(raw)) raw.forEach(push)
  else push(raw)
  return out
}

export function agentBindingsFromContext(
  context: Record<string, unknown> | null | undefined,
): AgentBindingFields {
  const out: AgentBindingFields = {}
  if (!context) return out

  const kbIds = stringList(context.kb_ids)
  const singleKb = typeof context.kb_id === 'string' ? context.kb_id.trim() : ''
  const kbId = kbIds[0] || singleKb
  if (kbId) out.kb_id = kbId

  const skills = stringList(context.skill_names)
  if (skills.length) out.skills = skills

  const plugins = stringList(context.plugin_names)
  if (plugins.length) out.plugins = plugins

  return out
}

const NAME_MAX = 60

function defaultName(title?: string): string {
  const base = (title || '').trim().split('\n')[0]!.trim()
  if (!base) return t('agent.new_agent')
  return base.length > NAME_MAX ? base.slice(0, NAME_MAX) : base
}

export function sessionToAgent(items: readonly ChatItem[], title?: string): AgentDraft | null {
  const hasBody = items.some(
    item => item.kind === 'text' && String((item as TextItem).content ?? '').trim().length > 0,
  )
  if (!hasBody) return null

  return {
    name: defaultName(title),
    description: '',
    system_prompt: sessionToMarkdown(items, title).trim(),
  }
}
