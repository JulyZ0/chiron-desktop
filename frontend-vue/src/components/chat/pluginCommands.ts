export interface PluginCommandLike {
  name: string
  template: string
}

const ARGUMENTS_TOKEN = /\$ARGUMENTS/g
const POSITIONAL_TOKEN = /\$([1-9])(?!\d)/g
const HAS_PLACEHOLDER = /\$ARGUMENTS|\$[1-9](?!\d)/

function positional(args: string): string[] {
  const trimmed = args.trim()
  return trimmed ? trimmed.split(/\s+/) : []
}

export function expandPluginCommand(template: string, args: string): string {
  const raw = String(template ?? '')
  const argumentsText = String(args ?? '').trim()
  const positionalArgs = positional(argumentsText)
  const hadPlaceholder = HAS_PLACEHOLDER.test(raw)

  const expanded = raw
    .replace(ARGUMENTS_TOKEN, argumentsText)
    .replace(POSITIONAL_TOKEN, (_match, index: string) => positionalArgs[Number(index) - 1] ?? '')

  if (!argumentsText || hadPlaceholder) return expanded.trim()
  return `${expanded.trim()}\n\nUser arguments: ${argumentsText}`
}

export function pluginCommandSlash(command: PluginCommandLike): string {
  return `/${command.name}`
}

export function pluginSkillLabel(skill: string): string {
  return `Skill ${skill}`
}
