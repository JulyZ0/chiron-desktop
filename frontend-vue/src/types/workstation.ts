import { t } from '../i18n'


export const WORKSTATIONS = [
  'dialogue',
  'agent',
  'skill',
  'knowledge',
  'plugin',
] as const

export type WorkstationType = (typeof WORKSTATIONS)[number]

export const WORKSTATION_LABELS: Record<WorkstationType, string> = {
  dialogue: t('chat.chat'),
  agent: 'Agent',
  skill: t('agent.skill'),
  knowledge: t('knowledge.knowledge'),
  plugin: t('common.plugin'),
}

export const WORKSTATION_DESCRIPTIONS: Record<WorkstationType, string> = {
  dialogue: t('chat.ai_chat_assistant'),
  agent: t('agent.multi_agent_collaboration'),
  skill: t('agent.tool_mcp'),
  knowledge: t('knowledge.rag_retrieval_augmentation'),
  plugin: t('common.extensions'),
}

export const WORKSTATION_ROUTES: Record<WorkstationType, string> = {
  dialogue: '/chat',
  agent: '/agents',
  skill: '/skills',
  knowledge: '/knowledge',
  plugin: '/plugins',
}

export function isWorkstation(value: unknown): value is WorkstationType {
  return typeof value === 'string' && (WORKSTATIONS as readonly string[]).includes(value)
}
