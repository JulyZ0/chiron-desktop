export interface ToolInfo {
  name: string
  description: string
  parameters?: unknown
  source?: string
}

function normalizeTool(raw: unknown): ToolInfo | null {
  if (typeof raw === 'string') {
    const name = raw.trim()
    return name ? { name, description: '' } : null
  }
  const record = raw as Record<string, unknown> | null
  const fn = record?.function as Record<string, unknown> | undefined
  const rawName = typeof record?.name === 'string' ? record.name : typeof fn?.name === 'string' ? fn.name : ''
  const name = rawName.trim()
  if (!name) return null
  const description = typeof record?.description === 'string'
    ? record.description
    : typeof fn?.description === 'string' ? fn.description : ''
  const parameters = fn?.parameters ?? record?.parameters
  const rawSource = typeof record?.source === 'string'
    ? record.source
    : typeof fn?.source === 'string' ? fn.source : ''
  const source = rawSource.trim()
  const tool: ToolInfo = { name, description }
  if (parameters !== undefined) tool.parameters = parameters
  if (source) tool.source = source
  return tool
}

export function toToolList(raw: unknown): ToolInfo[] {
  const asArray = (v: unknown): unknown[] | null => (Array.isArray(v) ? v : null)
  const asObject = (v: unknown): Record<string, unknown> | null =>
    v !== null && typeof v === 'object' ? (v as Record<string, unknown>) : null

  const container = asObject(raw)
  const data = asObject(container?.data)
  const list = asArray(raw)
    ?? asArray(container?.tools)
    ?? asArray(data?.tools)
    ?? asArray(container?.data)
    ?? []

  const out: ToolInfo[] = []
  for (const item of list) {
    const tool = normalizeTool(item)
    if (tool && !out.some(existing => existing.name === tool.name)) out.push(tool)
  }
  return out
}

const NAME_SEPARATORS = /[\n,，、\s]+/

export function parseToolNames(text: string): string[] {
  return (text || '')
    .split(NAME_SEPARATORS)
    .map(name => name.trim())
    .filter(Boolean)
}

export function mergeToolNames(handwritten: string, picked: readonly string[]): string {
  const seen = new Set<string>()
  const names: string[] = []
  for (const name of [...parseToolNames(handwritten), ...picked]) {
    const trimmed = (name || '').trim()
    if (!trimmed || seen.has(trimmed)) continue
    seen.add(trimmed)
    names.push(trimmed)
  }
  return names.join('\n')
}
