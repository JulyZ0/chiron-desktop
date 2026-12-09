import { t } from '../../i18n'


export const CHAT_PREFILL_KEY = 'chiron:chat-prefill:v1'

export const PREFILL_MAX_CHARS = 4000

export interface ChatPrefill {
  title: string
  text: string
  source?: string
  kind?: 'result' | 'capability'
}

function truncatedNote(): string {
  return t('common.content_too_long_truncated')
}

export function buildPrefillText(prefill: ChatPrefill, maxChars = PREFILL_MAX_CHARS): string {
  const header = prefill.kind === 'capability'
    ? t('common.i_want_to_use_title_to', { title: prefill.title })
    : prefill.title
      ? t('common.below_are_the_results_of_title_continue_based_on_them', { title: prefill.title })
      : t('common.below_are_the_previous_round_s_results_continue_based_on_them')
  const body = (prefill.text || '').trim()
  if (!body) return header
  if (maxChars > 0 && body.length > maxChars) {
    return `${header}\n\n${body.slice(0, maxChars)}\n\n${truncatedNote()}`
  }
  return `${header}\n\n${body}`
}

function storage(): Storage | null {
  try {
    return typeof sessionStorage === 'undefined' ? null : sessionStorage
  } catch {
    return null
  }
}

export function setChatPrefill(prefill: ChatPrefill): void {
  const store = storage()
  if (!store) return
  try {
    store.setItem(CHAT_PREFILL_KEY, JSON.stringify(prefill))
  } catch {
  }
}

export function takeChatPrefill(): ChatPrefill | null {
  const store = storage()
  if (!store) return null
  try {
    const raw = store.getItem(CHAT_PREFILL_KEY)
    store.removeItem(CHAT_PREFILL_KEY)
    if (!raw) return null
    const parsed = JSON.parse(raw) as Partial<ChatPrefill> | null
    if (!parsed || typeof parsed.text !== 'string') return null
    return {
      title: typeof parsed.title === 'string' ? parsed.title : '',
      text: parsed.text,
      source: typeof parsed.source === 'string' ? parsed.source : undefined,
      kind: parsed.kind === 'capability' ? 'capability' : 'result',
    }
  } catch {
    return null
  }
}
