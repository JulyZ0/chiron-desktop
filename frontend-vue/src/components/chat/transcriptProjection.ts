import type { ChatItem, ToolStatus } from './chat-types'

import { t } from '../../i18n'
export type ToolGroupKind = 'explore' | 'modify' | 'delegate' | 'shell'
export type ProjectionMode = 'flat' | 'grouped'
export type FoldKey = string

export interface ProjectedHeader {
  scope: 'turn' | 'tool_group'
  group?: ToolGroupKind
  fold: FoldKey
  title: string
  summary: string
  open: boolean
  status: ToolStatus
}

export interface ProjectedRow {
  key: string
  kind: string
  index: number
  item?: ChatItem
  turnKey: string
  groupKey?: string
  header?: ProjectedHeader
  resident: boolean
}

export interface TurnSlice {
  key: string
  from: number
  to: number
  resident: boolean
}

export interface TurnProjectionCacheEntry {
  from: number
  to: number
  version: string
  rows: ProjectedRow[]
  folds: Map<FoldKey, boolean>
}

export type TurnProjectionCache = Map<string, TurnProjectionCacheEntry>

export interface ProjectionInput {
  items: readonly ChatItem[]
  folds?: ReadonlyMap<FoldKey, boolean>
  mode?: ProjectionMode
  residentTailTurns?: number
  running?: boolean
  cache?: TurnProjectionCache
}

export interface ProjectionResult {
  rows: ProjectedRow[]
  keys: string[]
  turns: TurnSlice[]
  folds: ReadonlyMap<FoldKey, boolean>
}

const EMPTY_FOLDS: ReadonlyMap<FoldKey, boolean> = new Map()
export const DEFAULT_RESIDENT_TAIL_TURNS = 2

export const RUNTIME_TURN_KEY = 't:-'

const HEAD_PREFIX = 'h:'

export function itemKey(item: ChatItem, index: number): string {
  const scope = turnKeyOf(item)
  const body = item.id ? `${item.kind}:${item.id}` : `${item.kind}:idx${index}`
  return `${scope}:${body}`
}

export function turnKeyOf(item: ChatItem): string {
  return item.turnId ? `t:${item.turnId}` : RUNTIME_TURN_KEY
}

export function headerKey(fold: FoldKey): string {
  return `${HEAD_PREFIX}${fold}`
}

export function isUserText(item: ChatItem | undefined): boolean {
  return !!item && item.kind === 'text' && item.role === 'user'
}


const EXPLORE_TOOLS = new Set(`read_file read_image grep_files search_files glob_files
web_search web_fetch kb_list kb_search rag_query recall memory_search
git_status git_diff git_log git_branch file_analyzer vision_analyze speech_to_text
graph_templates workflow_status agent_list agent_session_list skill_list skill_discover
browser_read browser_get_state browser_tab_list`.split(/\s+/))

const MODIFY_TOOLS = new Set(`write_file edit_file git_commit remember forget
skill_install skill_generate`.split(/\s+/))

const DELEGATE_TOOLS = new Set(`agent_dispatch code_agent agent_session_create subagent
skill_run graph_create graph_run workflow_run
prd_generate tech_design task_decompose requirement_validate
image_generate media_create text_to_speech`.split(/\s+/))

const SHELL_TOOLS = new Set(`shell_exec execute_python run_code persistent_shell
run_in_background job_output job_kill job_list
browser_navigate browser_click browser_type browser_screenshot browser_scroll
browser_tab_create browser_tab_switch browser_tab_close`.split(/\s+/))

const READ_TOOLS = new Set(`read_file read_image file_analyzer vision_analyze speech_to_text`.split(/\s+/))
const SEARCH_TOOLS = new Set(`grep_files search_files glob_files web_search web_fetch
kb_list kb_search rag_query recall memory_search`.split(/\s+/))
const WRITE_TOOLS = new Set(`write_file git_commit`.split(/\s+/))
const EDIT_TOOLS = new Set(`edit_file skill_install skill_generate remember forget`.split(/\s+/))
const JOB_TOOLS = new Set(`run_in_background job_output job_kill job_list`.split(/\s+/))

function groupTitle(kind: ToolGroupKind): string {
  switch (kind) {
    case 'explore': return t('knowledge.read_retrieve')
    case 'modify': return t('common.editModify')
    case 'delegate': return t('common.delegate')
    case 'shell': return t('common.commands_browser')
  }
}

export function toolGroupKind(name: string): ToolGroupKind {
  if (SHELL_TOOLS.has(name)) return 'shell'
  if (EXPLORE_TOOLS.has(name)) return 'explore'
  if (MODIFY_TOOLS.has(name)) return 'modify'
  if (DELEGATE_TOOLS.has(name)) return 'delegate'
  return 'modify'
}

interface ToolGroup {
  key: FoldKey
  kind: ToolGroupKind
  from: number
  to: number
  names: string[]
}

function countIn(names: readonly string[], set: Set<string>): number {
  let n = 0
  for (const name of names) if (set.has(name)) n++
  return n
}

export function toolGroupSummary(kind: ToolGroupKind, names: readonly string[]): string {
  const parts: string[] = []
  let labelled = 0
  if (kind === 'explore') {
    const read = countIn(names, READ_TOOLS)
    const search = countIn(names, SEARCH_TOOLS)
    if (read) parts.push(t('common.read_n', { n: read }))
    if (search) parts.push(t('common.search_n', { n: search }))
    labelled = read + search
  } else if (kind === 'modify') {
    const write = countIn(names, WRITE_TOOLS)
    const edit = countIn(names, EDIT_TOOLS)
    if (write) parts.push(t('common.write_n', { n: write }))
    if (edit) parts.push(t('common.edit_n', { n: edit }))
    labelled = write + edit
  } else if (kind === 'delegate') {
    const delegated = countIn(names, DELEGATE_TOOLS)
    if (delegated) parts.push(t('common.delegated_n', { n: delegated }))
    labelled = delegated
  } else {
    const jobs = countIn(names, JOB_TOOLS)
    const command = countIn(names, SHELL_TOOLS) - jobs
    if (command) parts.push(t('common.command_n', { n: command }))
    if (jobs) parts.push(t('common.job_n', { n: jobs }))
    labelled = command + jobs
  }
  const other = names.length - labelled
  if (other > 0) parts.push(t('common.other_n', { n: other }))
  return parts.join(' ')
}

function turnSummary(items: readonly ChatItem[], from: number, to: number): string {
  let thinking = 0
  let tools = 0
  let text = 0
  for (let i = from; i < to; i++) {
    const item = items[i]
    if (!item) continue
    if (item.kind === 'reasoning') thinking++
    else if (item.kind === 'tool_call') tools++
    else if (item.kind === 'text' && item.role === 'assistant') text++
  }
  const parts: string[] = []
  if (thinking) parts.push(t('chat.reasoning_n', { n: thinking }))
  if (tools) parts.push(t('agent.tools_n', { n: tools }))
  if (text) parts.push(t('common.body'))
  return parts.join(' ')
}

function sliceTurns(items: readonly ChatItem[]): TurnSlice[] {
  const turns: TurnSlice[] = []
  for (let i = 0; i < items.length; i++) {
    const item = items[i]
    if (!item) continue
    const key = turnKeyOf(item)
    const last = turns[turns.length - 1]
    if (last && last.key === key) last.to = i + 1
    else turns.push({ key, from: i, to: i + 1, resident: false })
  }
  return turns
}

function sliceToolGroups(items: readonly ChatItem[], from: number, to: number, turnKey: string): ToolGroup[] {
  const groups: ToolGroup[] = []
  const groupByCallId = new Map<string, ToolGroup>()
  let current: ToolGroup | null = null

  const openGroup = (kind: ToolGroupKind, at: number, name: string): ToolGroup => {
    const group: ToolGroup = { key: `${turnKey}:g${groups.length}`, kind, from: at, to: at + 1, names: [] }
    if (name) group.names.push(name)
    groups.push(group)
    return group
  }

  for (let i = from; i < to; i++) {
    const item = items[i]
    if (!item) continue
    if (item.kind === 'tool_call') {
      const kind = toolGroupKind(item.name)
      if (current && current.kind === kind && current.to === i) {
        current.to = i + 1
        current.names.push(item.name)
      } else {
        current = openGroup(kind, i, item.name)
      }
      groupByCallId.set(item.id, current)
    } else if (item.kind === 'tool_result') {
      if (current && current.to === i) {
        current.to = i + 1
      } else {
        const owner = groupByCallId.get(item.toolCallId)
        if (owner && owner.to === i) owner.to = i + 1
        else current = openGroup('modify', i, '')
      }
    } else {
      current = null
    }
  }
  return groups
}

function residentFlagsOf(items: readonly ChatItem[], turns: readonly TurnSlice[]): boolean[] {
  const flags = new Array<boolean>(items.length).fill(false)
  for (const turn of turns) {
    if (!turn.resident) continue
    for (let i = turn.from; i < turn.to; i++) flags[i] = true
  }
  return flags
}

function resolveOpen(folds: ReadonlyMap<FoldKey, boolean>, key: FoldKey, fallback: boolean): boolean {
  const value = folds.get(key)
  return value === undefined ? fallback : value
}

function hasFoldableSegment(items: readonly ChatItem[], from: number, to: number): boolean {
  for (let i = from; i < to; i++) {
    const kind = items[i]?.kind
    if (kind === 'reasoning' || kind === 'tool_call') return true
  }
  return false
}

function firstNonUserIndex(items: readonly ChatItem[], from: number, to: number): number {
  for (let i = from; i < to; i++) {
    if (!isUserText(items[i])) return i
  }
  return from
}

function turnVersion(items: readonly ChatItem[], from: number, to: number): string {
  let out = ''
  for (let i = from; i < to; i++) {
    const item = items[i]
    if (!item) continue
    const text = 'content' in item ? String(item.content ?? '') : ''
    const args = 'arguments' in item ? String(item.arguments ?? '') : ''
    const name = 'name' in item ? String(item.name ?? '') : ''
    const status = 'status' in item ? String(item.status ?? '') : ''
    out += `${item.kind}:${item.id || ''}:${name}:${status}:${text.length}:${text.slice(0, 16)}:${args.length};`
  }
  return out
}

export function projectTranscript(input: ProjectionInput): ProjectionResult {
  const items = input.items
  const mode = input.mode ?? 'flat'
  const tailTurns = Math.max(1, input.residentTailTurns ?? DEFAULT_RESIDENT_TAIL_TURNS)
  const turns = sliceTurns(items)
  for (let i = 0; i < turns.length; i++) {
    turns[i].resident = turns[i].key !== RUNTIME_TURN_KEY && i >= turns.length - tailTurns
  }
  const resident = residentFlagsOf(items, turns)

  if (mode === 'flat') {
    const rows: ProjectedRow[] = []
    for (let i = 0; i < items.length; i++) {
      const item = items[i]
      if (!item) continue
      rows.push({
        key: itemKey(item, i),
        kind: item.kind,
        index: i,
        item,
        turnKey: turnKeyOf(item),
        resident: resident[i],
      })
    }
    return { rows, keys: rows.map(r => r.key), turns, folds: input.folds ?? EMPTY_FOLDS }
  }

  const folds = new Map<FoldKey, boolean>(input.folds ?? EMPTY_FOLDS)
  const rows: ProjectedRow[] = []

  for (const turn of turns) {
    const cacheable = Boolean(input.cache) && turn.to < items.length
    const version = cacheable ? turnVersion(items, turn.from, turn.to) : ''
    const cached = cacheable ? input.cache!.get(turn.key) : undefined
    if (
      cached &&
      cached.from === turn.from &&
      cached.to === turn.to &&
      cached.version === version
    ) {
      if (cached.rows.some(row => row.resident !== turn.resident)) {
        const corrected = cached.rows.map(row => ({ ...row, resident: turn.resident }))
        cached.rows = corrected
        rows.push(...corrected)
      } else {
        rows.push(...cached.rows)
      }
      for (const [key, open] of cached.folds) folds.set(key, open)
      continue
    }
    const rowStart = rows.length
    const madeFolds = new Map<FoldKey, boolean>()

    const active = Boolean(input.running) && turn.to === items.length
    const foldable = hasFoldableSegment(items, turn.from, turn.to)
    const turnOpen = !foldable || resolveOpen(folds, turn.key, true)
    const headAt = firstNonUserIndex(items, turn.from, turn.to)
    const groups = sliceToolGroups(items, turn.from, turn.to, turn.key)
    const groupByIndex = new Map<number, ToolGroup>()
    for (const group of groups) {
      for (let i = group.from; i < group.to; i++) groupByIndex.set(i, group)
    }
    const groupOpen = new Map<FoldKey, boolean>()

    for (let i = turn.from; i < turn.to; i++) {
      const item = items[i]
      if (!item) continue

      if (foldable && i === headAt) {
        folds.set(turn.key, turnOpen)
        madeFolds.set(turn.key, turnOpen)
        rows.push({
          key: headerKey(turn.key),
          kind: 'turn_header',
          index: turn.from,
          turnKey: turn.key,
          resident: turn.resident,
          header: {
            scope: 'turn',
            fold: turn.key,
            title: t('common.turn'),
            summary: turnSummary(items, turn.from, turn.to),
            open: turnOpen,
            status: active ? 'running' : 'done',
          },
        })
      }

      if (!isUserText(item) && !turnOpen) continue

      const group = groupByIndex.get(i)
      if (group) {
        if (!groupOpen.has(group.key)) {
          const open = resolveOpen(folds, group.key, active)
          folds.set(group.key, open)
          madeFolds.set(group.key, open)
          groupOpen.set(group.key, open)
          rows.push({
            key: headerKey(group.key),
            kind: 'tool_group_header',
            index: group.from,
            turnKey: turn.key,
            groupKey: group.key,
            resident: turn.resident,
            header: {
              scope: 'tool_group',
              group: group.kind,
              fold: group.key,
              title: groupTitle(group.kind),
              summary: toolGroupSummary(group.kind, group.names),
              open,
              status: active ? 'running' : 'done',
            },
          })
        }
        if (groupOpen.get(group.key) === false) continue
      }

      rows.push({
        key: itemKey(item, i),
        kind: item.kind,
        index: i,
        item,
        turnKey: turn.key,
        groupKey: group?.key,
        resident: turn.resident,
      })
    }
    if (cacheable) {
      input.cache!.set(turn.key, {
        from: turn.from,
        to: turn.to,
        version,
        rows: rows.slice(rowStart),
        folds: madeFolds,
      })
    }
  }

  return { rows, keys: rows.map(r => r.key), turns, folds }
}
