import { t } from '../../i18n'

export type ContextChipType = 'kb' | 'agent' | 'skill' | 'plugin' | 'memory'

export const MAX_CONTEXT_KBS = 5

export const KB_WEIGHT_MIN = 0.1
export const KB_WEIGHT_MAX = 3.0
export const DEFAULT_KB_WEIGHT = 1.0

export function clampKbWeight(raw: unknown): number {
  const value = typeof raw === 'number' ? raw : Number.parseFloat(String(raw ?? ''))
  if (!Number.isFinite(value)) return DEFAULT_KB_WEIGHT
  const clamped = Math.min(KB_WEIGHT_MAX, Math.max(KB_WEIGHT_MIN, value))
  return Math.round(clamped * 10) / 10
}

export interface ContextChip {
  type: ContextChipType
  label: string
  value: string
  weight?: number
}

const PARAMS: { param: string; type: ContextChipType; label: (value: string) => string }[] = [
  { param: 'kb', type: 'kb', label: value => t('chat.chip.kb', { id: value.slice(0, 8) }) },
  { param: 'agent', type: 'agent', label: value => `Agent #${value.slice(0, 8)}` },
  { param: 'skill', type: 'skill', label: value => t('chat.chip.skill', { name: value }) },
  { param: 'plugin', type: 'plugin', label: value => t('chat.chip.plugin', { name: value }) },
  { param: 'memory', type: 'memory', label: value => t('chat.chip.memory', { name: value }) },
]

export const CONTEXT_QUERY_KEYS: readonly string[] = PARAMS.map(p => p.param)

function toList(raw: unknown): string[] {
  if (typeof raw === 'string') return raw.trim() ? [raw.trim()] : []
  if (Array.isArray(raw)) {
    return raw
      .filter((item): item is string => typeof item === 'string')
      .map(item => item.trim())
      .filter(Boolean)
  }
  return []
}

export function parseContextQuery(query: Record<string, unknown> | null | undefined): ContextChip[] {
  if (!query) return []
  const chips: ContextChip[] = []
  for (const { param, type, label } of PARAMS) {
    for (const value of toList(query[param])) chips.push({ type, label: label(value), value })
  }
  return chips
}

function valuesOf(chips: readonly ContextChip[], type: ContextChipType): string[] {
  const out: string[] = []
  for (const chip of chips) {
    if (chip.type === type && chip.value && !out.includes(chip.value)) out.push(chip.value)
  }
  return out
}

function kbWeightsOf(chips: readonly ContextChip[]): { id: string; weight: number }[] {
  const out: { id: string; weight: number }[] = []
  const seen = new Set<string>()
  for (const chip of chips) {
    if (chip.type !== 'kb' || !chip.value || seen.has(chip.value)) continue
    seen.add(chip.value)
    out.push({ id: chip.value, weight: clampKbWeight(chip.weight ?? DEFAULT_KB_WEIGHT) })
  }
  return out
}

export function buildWorkbenchContext(chips: readonly ContextChip[]): Record<string, unknown> | undefined {
  const ctx: Record<string, unknown> = {}

  const kbWeights = kbWeightsOf(chips).slice(0, MAX_CONTEXT_KBS)
  if (kbWeights.length) {
    ctx.kb_id = kbWeights[0]!.id
    ctx.kb_ids = kbWeights
  }

  const agentIds = valuesOf(chips, 'agent')
  if (agentIds.length) {
    ctx.agent_id = agentIds[0]
    ctx.agent_ids = agentIds
  }

  const skillNames = valuesOf(chips, 'skill')
  if (skillNames.length) ctx.skill_names = skillNames

  const pluginNames = valuesOf(chips, 'plugin')
  if (pluginNames.length) ctx.plugin_names = pluginNames

  const memorySlots = valuesOf(chips, 'memory')
  if (memorySlots.length) ctx.memory_slots = memorySlots

  return Object.keys(ctx).length ? ctx : undefined
}

export function buildContextQuery(chips: readonly ContextChip[]): Record<string, string[]> {
  const query: Record<string, string[]> = {}
  for (const { param, type } of PARAMS) {
    const values = valuesOf(chips, type)
    if (values.length) query[param] = values
  }
  return query
}

export function chipsFromWorkbenchContext(
  ctx: Record<string, unknown> | null | undefined,
): ContextChip[] {
  if (!ctx) return []
  const LABELS: Record<ContextChipType, (value: string) => string> = {
    kb: value => t('chat.chip.kb', { id: value.slice(0, 8) }),
    agent: value => `Agent #${value.slice(0, 8)}`,
    skill: value => t('chat.chip.skill', { name: value }),
    plugin: value => t('chat.chip.plugin', { name: value }),
    memory: value => t('chat.chip.memory', { name: value }),
  }
  const chips: ContextChip[] = []
  const push = (type: ContextChipType, raw: unknown) => {
    if (!Array.isArray(raw)) return
    for (const item of raw) {
      if (item && typeof item === 'object') {
        const record = item as { id?: unknown; weight?: unknown }
        const id = typeof record.id === 'string' ? record.id.trim() : ''
        if (!id) continue
        const chip: ContextChip = { type, label: LABELS[type](id), value: id }
        if (type === 'kb' && record.weight !== undefined) chip.weight = clampKbWeight(record.weight)
        chips.push(chip)
        continue
      }
      if (typeof item === 'string' && item.trim()) {
        chips.push({ type, label: LABELS[type](item.trim()), value: item.trim() })
      }
    }
  }
  push('kb', ctx.kb_ids ?? (ctx.kb_id ? [ctx.kb_id] : []))
  push('agent', ctx.agent_ids ?? (ctx.agent_id ? [ctx.agent_id] : []))
  push('skill', ctx.skill_names)
  push('plugin', ctx.plugin_names)
  push('memory', ctx.memory_slots)
  return chips
}
