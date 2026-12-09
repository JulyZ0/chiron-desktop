import type { SubagentEvent } from '../../api/subagent'
import type { ToolCallItem, ToolResultItem, ToolStatus } from './chat-types'

export type SubagentOutputRow =
  | { kind: 'reasoning'; key: string; content: string }
  | { kind: 'text'; key: string; content: string }
  | { kind: 'notice'; key: string; content: string }
  | { kind: 'tool'; key: string; call?: ToolCallItem; result?: ToolResultItem }
  | { kind: 'approval'; key: string; event: SubagentEvent }
  | { kind: 'ask'; key: string; event: SubagentEvent }
  | { kind: 'status'; key: string; event: SubagentEvent }
  | { kind: 'done'; key: string; event: SubagentEvent }

export function subagentRunIdOf(content: string): string {
  if (!content) return ''
  const text = content.trimStart()
  if (text[0] !== '{') return ''
  let obj: unknown = null
  try { obj = JSON.parse(text) } catch {
    if ((text.match(/result_ref/g) || []).length !== 1) return ''
    const m = /"result_ref"\s*:\s*"([^"\\]{1,64})"/.exec(text)
    return m ? m[1].trim() : ''
  }
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) return ''
  const rec = obj as Record<string, unknown>
  for (const field of ['result_ref', 'run_id']) {
    const v = rec[field]
    if (typeof v === 'string' && v.trim()) return v.trim()
  }
  return ''
}

function statusOf(result: ToolResultItem | undefined): ToolStatus {
  if (!result) return 'running'
  return result.isError ? 'error' : 'done'
}

export function projectSubagentOutput(events: readonly SubagentEvent[]): SubagentOutputRow[] {
  const rows: SubagentOutputRow[] = []
  const callRow = new Map<string, number>()

  for (let i = 0; i < events.length; i++) {
    const e = events[i]
    if (!e) continue
    const key = e.id || `${e.type}:${i}`

    switch (e.type) {
      case 'subagent.reasoning':
        if (e.content) rows.push({ kind: 'reasoning', key, content: e.content })
        break
      case 'subagent.text':
        if (e.content) rows.push({ kind: 'text', key, content: e.content })
        break
      case 'subagent.notice':
        if (e.content) rows.push({ kind: 'notice', key, content: e.content })
        break

      case 'subagent.tool_call': {
        const id = e.tool_call_id || ''
        if (id && callRow.has(id)) break
        const call: ToolCallItem = {
          kind: 'tool_call',
          id: id || key,
          name: e.tool_name || '',
          arguments: e.tool_arguments || '',
          status: 'running',
        }
        if (id) callRow.set(id, rows.length)
        rows.push({ kind: 'tool', key, call })
        break
      }

      case 'subagent.tool_result': {
        const id = e.tool_call_id || ''
        const result: ToolResultItem = {
          kind: 'tool_result',
          id: key,
          toolCallId: id,
          content: e.content || '',
          isError: !!e.error,
        }
        const at = id ? callRow.get(id) : undefined
        const target = at === undefined ? undefined : rows[at]
        if (target && target.kind === 'tool') {
          if (target.result) break
          target.result = result
          if (target.call) target.call.status = statusOf(result)
        } else {
          rows.push({ kind: 'tool', key, result })
        }
        break
      }

      case 'subagent.approval':
        rows.push({ kind: 'approval', key, event: e })
        break
      case 'subagent.ask':
        rows.push({ kind: 'ask', key, event: e })
        break
      case 'subagent.status':
        rows.push({ kind: 'status', key, event: e })
        break
      case 'subagent.done':
        rows.push({ kind: 'done', key, event: e })
        break
      default:
        break
    }
  }
  return rows
}
