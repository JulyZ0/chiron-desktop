export interface SkillUsage {
  agents: string[]
  workflows: string[]
}

export interface SkillUsageSources {
  agents: readonly { name: string; skills?: unknown }[]
  graphs: readonly { name: string; graph_json?: unknown }[]
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

export function skillNamesOfGraph(graphJson: unknown): string[] {
  let parsed: unknown = graphJson
  if (typeof parsed === 'string') {
    try {
      parsed = JSON.parse(parsed)
    } catch {
      return []
    }
  }
  const nodes = isRecord(parsed) ? parsed.nodes : undefined
  if (!Array.isArray(nodes)) return []

  const names: string[] = []
  for (const node of nodes) {
    if (!isRecord(node) || node.node_type !== 'skill') continue
    const skillName = isRecord(node.config) ? node.config.skill_name : undefined
    if (typeof skillName === 'string') names.push(skillName)
  }
  return names
}

export function collectSkillUsage(sources: SkillUsageSources): Map<string, SkillUsage> {
  const usage = new Map<string, SkillUsage>()

  const bump = (skillName: string, kind: keyof SkillUsage, owner: string) => {
    const name = skillName.trim()
    if (!name) return
    const entry = usage.get(name) ?? { agents: [], workflows: [] }
    if (!entry[kind].includes(owner)) entry[kind].push(owner)
    usage.set(name, entry)
  }

  for (const agent of sources.agents) {
    if (!Array.isArray(agent.skills)) continue
    for (const skill of agent.skills) {
      if (typeof skill === 'string') bump(skill, 'agents', agent.name)
    }
  }

  for (const graph of sources.graphs) {
    for (const skillName of skillNamesOfGraph(graph.graph_json)) {
      bump(skillName, 'workflows', graph.name)
    }
  }

  return usage
}

export function usageOf(usage: Map<string, SkillUsage>, skillName: string): SkillUsage {
  return usage.get(skillName) ?? { agents: [], workflows: [] }
}
