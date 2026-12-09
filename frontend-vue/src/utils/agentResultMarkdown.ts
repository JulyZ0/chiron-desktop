import { t } from '../i18n'


import type { AgentSession } from '../api'

export interface ParsedAgentResult {
  output?: unknown
  error?: unknown
  duration?: unknown
  tool_calls?: unknown
  token_usage?: unknown
}

export type AgentResultSource = Pick<AgentSession, 'agent_name' | 'task' | 'result'>

export function parseAgentResult(result: string | undefined): ParsedAgentResult {
  if (!result) return {}
  try {
    const parsed: unknown = JSON.parse(result)
    if (parsed === null || typeof parsed !== 'object' || Array.isArray(parsed)) return {}
    return parsed as ParsedAgentResult
  } catch {
    return { output: result }
  }
}

function asText(value: unknown): string {
  if (typeof value === 'string') return value.trim()
  if (value === null || value === undefined) return ''
  return String(value).trim()
}

export function resultText(parsed: ParsedAgentResult): string {
  return asText(parsed.error) || asText(parsed.output)
}

function metaLine(parsed: ParsedAgentResult): string {
  const parts: string[] = []
  if (typeof parsed.duration === 'number' && Number.isFinite(parsed.duration)) {
    parts.push(t('common.elapsed_n_s', { n: parsed.duration.toFixed(1) }))
  }
  if (Array.isArray(parsed.tool_calls) && parsed.tool_calls.length > 0) {
    parts.push(t('agent.tool_calls_n', { n: parsed.tool_calls.length }))
  }
  return parts.join(' ')
}

export function agentResultToMarkdown(session: AgentResultSource, title?: string): string {
  const parsed = parseAgentResult(session.result)
  const task = asText(session.task)
  const output = resultText(parsed)
  if (!task && !output) return ''

  const heading = asText(title) || t('common.run_result_name', { name: asText(session.agent_name) || 'Agent' })
  const blocks: string[] = [`# ${heading}`]
  if (task) blocks.push(t('workflow.task'), task)
  if (output) {
    const isErrorOnly = !!asText(parsed.error) && !asText(parsed.output)
    blocks.push(isErrorOnly ? t('errors.error') : t('common.output'), output)
  }
  const meta = metaLine(parsed)
  if (meta) blocks.push('---', meta)
  return `${blocks.join('\n\n')}\n`
}
