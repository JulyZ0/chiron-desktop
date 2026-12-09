export type TodoStatus = 'pending' | 'in_progress' | 'completed'

export interface TodoEntry {
  id?: string
  content?: string
  status?: string
  owner?: string
  depends_on?: string[]
  files?: string[]
  verified?: string[]
}

export interface TodoRow {
  id: string
  index: number
  content: string
  status: TodoStatus
  owner: string
  dependsOn: string[]
  blocked: boolean
  blockedBy: string[]
  fileCount: number
  verifiedCount: number
}

export interface TodoSummary {
  total: number
  pending: number
  inProgress: number
  completed: number
  percent: number
}

export interface TodoBoard {
  rows: TodoRow[]
  summary: TodoSummary
  revision: number
  owners: string[]
}

export function normalizeStatus(value: unknown): TodoStatus {
  const text = String(value ?? '').trim()
  if (text === 'in_progress' || text === 'completed') return text
  return 'pending'
}

function indexOf(id: string, fallback: number): number {
  const match = /(\d+)\s*$/.exec(id)
  if (match?.[1]) {
    const n = Number.parseInt(match[1], 10)
    if (Number.isFinite(n) && n > 0) return n
  }
  return fallback + 1
}

export function projectTodoBoard(raw: unknown, revision = 0): TodoBoard {
  const entries: TodoEntry[] = Array.isArray(raw)
    ? raw.filter((item): item is TodoEntry => !!item && typeof item === 'object')
    : []

  const statusById = new Map<string, TodoStatus>()
  entries.forEach((entry, i) => {
    const id = String(entry.id ?? `t${i + 1}`)
    statusById.set(id, normalizeStatus(entry.status))
  })

  const rows: TodoRow[] = entries.map((entry, i) => {
    const id = String(entry.id ?? `t${i + 1}`)
    const status = normalizeStatus(entry.status)
    const dependsOn = Array.isArray(entry.depends_on)
      ? entry.depends_on.map((d) => String(d)).filter(Boolean)
      : []
    const blockedBy =
      status === 'completed'
        ? []
        : dependsOn.filter((dep) => statusById.get(dep) !== 'completed')
    return {
      id,
      index: indexOf(id, i),
      content: String(entry.content ?? '').trim(),
      status,
      owner: String(entry.owner ?? '').trim(),
      dependsOn,
      blocked: blockedBy.length > 0,
      blockedBy,
      fileCount: Array.isArray(entry.files) ? entry.files.length : 0,
      verifiedCount: Array.isArray(entry.verified) ? entry.verified.length : 0,
    }
  })

  const summary = summarize(rows)
  const owners = [...new Set(rows.map((r) => r.owner).filter(Boolean))]
  return { rows, summary, revision, owners }
}

export function summarize(rows: readonly TodoRow[]): TodoSummary {
  const total = rows.length
  let pending = 0
  let inProgress = 0
  let completed = 0
  for (const row of rows) {
    if (row.status === 'completed') completed += 1
    else if (row.status === 'in_progress') inProgress += 1
    else pending += 1
  }
  const percent = total === 0 ? 0 : Math.round((completed / total) * 100)
  return { total, pending, inProgress, completed, percent }
}

export function shouldApply(
  incoming: { revision?: unknown },
  currentRevision: number,
): boolean {
  const rev = Number(incoming.revision)
  if (!Number.isFinite(rev)) return true
  return rev > currentRevision
}

export const EMPTY_BOARD: TodoBoard = {
  rows: [],
  summary: { total: 0, pending: 0, inProgress: 0, completed: 0, percent: 0 },
  revision: 0,
  owners: [],
}

export const TODO_WRITE_TOOL = 'todo_write'

export interface HistoricalToolCall {
  tool_name?: string
  output?: string
  created_at?: string
}

export function boardFromHistory(
  toolCalls: readonly HistoricalToolCall[] | null | undefined,
): TodoBoard {
  if (!Array.isArray(toolCalls) || toolCalls.length === 0) return EMPTY_BOARD

  const writes = toolCalls.filter((call) => call?.tool_name === TODO_WRITE_TOOL)
  for (let i = writes.length - 1; i >= 0; i -= 1) {
    const raw = writes[i]?.output
    if (typeof raw !== 'string' || !raw.trim()) continue
    let parsed: unknown
    try {
      parsed = JSON.parse(raw)
    } catch {
      continue
    }
    const todos = (parsed as { todos?: unknown })?.todos
    if (!Array.isArray(todos)) continue
    return projectTodoBoard(todos, 0)
  }
  return EMPTY_BOARD
}
