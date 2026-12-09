export interface BindingUsage {
  agents: string[]
}

function valuesOf(raw: unknown): string[] {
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

export function collectBindingUsage(
  agents: readonly Record<string, unknown>[],
  field: string,
): Map<string, BindingUsage> {
  const usage = new Map<string, BindingUsage>()
  for (const agent of agents) {
    const name = typeof agent?.name === 'string' ? agent.name.trim() : ''
    if (!name) continue
    for (const value of valuesOf(agent[field])) {
      const entry = usage.get(value) ?? { agents: [] }
      if (!entry.agents.includes(name)) entry.agents.push(name)
      usage.set(value, entry)
    }
  }
  return usage
}

export function bindingUsageOf(usage: Map<string, BindingUsage>, value: string): BindingUsage {
  return usage.get(value) ?? { agents: [] }
}


export type KbUsage = BindingUsage

export function collectKbUsage(
  agents: readonly { name: string; kb_id?: unknown }[],
): Map<string, KbUsage> {
  return collectBindingUsage(agents as readonly Record<string, unknown>[], 'kb_id')
}

export function kbUsageOf(usage: Map<string, KbUsage>, kbId: string): KbUsage {
  return bindingUsageOf(usage, kbId)
}
