import { api } from './index'

export interface ZcodePluginCommand {
  name: string
  plugin: string
  version: string
  description: string
  argument_hint: string
  skills: string[]
  template: string
  source: string
}

export async function listZcodeCommands(): Promise<ZcodePluginCommand[]> {
  const resp = await api.get('/v1/commands')
  const commands = resp.data?.data?.commands
  return Array.isArray(commands) ? (commands as ZcodePluginCommand[]) : []
}
