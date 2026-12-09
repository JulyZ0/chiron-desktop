import type { ChatItem } from '../chat/chat-types'
import { toolTargetPath } from '../../utils/toolFamily'

const WRITE_TOOL_NAMES = new Set(['write_file', 'edit_file'])

export function normalizeForCompare(path: string): string {
  return String(path || '')
    .trim()
    .replace(/\\/g, '/')
    .replace(/^\.\//, '')
    .toLowerCase()
}

export function writePathOfToolCall(name: string, args: unknown): string {
  if (!WRITE_TOOL_NAMES.has(name)) return ''
  return toolTargetPath(name, typeof args === 'string' ? args : String(args ?? ''))
}

export function collectAgentWrittenPaths(items: ChatItem[]): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (const item of items) {
    if (item.kind !== 'tool_call') continue
    if (!WRITE_TOOL_NAMES.has(item.name)) continue
    const path = toolTargetPath(item.name, item.arguments)
    if (!path) continue
    const key = normalizeForCompare(path)
    if (!key || seen.has(key)) continue
    seen.add(key)
    out.push(path)
  }
  return out
}
