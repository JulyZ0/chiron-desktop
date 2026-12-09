import { t } from '../i18n'

const SUMMARY_FIELDS: Record<string, string[]> = {
  read_file: ['path', 'file_path', 'file'],
  list_dir: ['path', 'dir', 'directory'],
  edit_file: ['path', 'file_path', 'file'],
  write_file: ['path', 'file_path', 'file'],
  grep_files: ['pattern', 'query', 'regex'],
  web_search: ['query', 'q'],
  web_fetch: ['url'],
  shell_exec: ['command', 'cmd'],
  git_status: ['path', 'cwd'],
  run_code: ['language'],
  execute_python: [],
  subagent: ['task', 'prompt', 'expert'],
  read_subagent_result: ['run_id'],
  recall: ['query', 'q'],
  remember: ['content', 'text', 'fact'],
  skill_run: ['name', 'skill'],
  skill_install: ['name', 'source'],
}

const BULK_FIELDS: Record<string, { field: string; unit: string }> = {
  run_code: { field: 'code', unit: t('chat.toolUnit.codeLines') },
  execute_python: { field: 'code', unit: t('chat.toolUnit.codeLines') },
  write_file: { field: 'content', unit: t('chat.toolUnit.lines') },
  edit_file: { field: 'new_string', unit: t('chat.toolUnit.lines') },
}

function clip(text: string, max: number): string {
  return text.length > max ? `${text.slice(0, max)}…` : text
}

export function toolSummary(toolName: string, rawArgs: string, maxLen = 60): string {
  const fields = SUMMARY_FIELDS[toolName]
  const bulk = BULK_FIELDS[toolName]

  let parsed: Record<string, unknown> | null = null
  try {
    const value = JSON.parse(rawArgs || '{}')
    parsed = value && typeof value === 'object' ? (value as Record<string, unknown>) : null
  } catch {
    parsed = null
  }

  if (parsed) {
    for (const key of fields ?? []) {
      const value = parsed[key]
      if (typeof value === 'string' && value.trim()) return clip(value.trim(), maxLen)
      if (typeof value === 'number') return String(value)
    }
    if (bulk) {
      const text = typeof parsed[bulk.field] === 'string' ? (parsed[bulk.field] as string) : ''
      if (text) return `${text.split('\n').length} ${bulk.unit}`
    }
    const keys = Object.keys(parsed)
    if (keys.length) {
      return keys
        .slice(0, 2)
        .map((k) => {
          const v = parsed[k]
          return clip(typeof v === 'string' ? v : JSON.stringify(v), 40)
        })
        .join(' ')
    }
  }

  return clip(rawArgs || '', maxLen)
}

const PATH_FIELD_NAMES = new Set(['path', 'file_path', 'file', 'dir', 'directory'])

export function toolTargetPath(toolName: string, rawArgs: string): string {
  const fields = SUMMARY_FIELDS[toolName]
  if (!fields) return ''
  let parsed: Record<string, unknown> | null = null
  try {
    const value = JSON.parse(rawArgs || '{}')
    parsed = value && typeof value === 'object' ? (value as Record<string, unknown>) : null
  } catch {
    return ''
  }
  if (!parsed) return ''
  for (const key of fields) {
    if (!PATH_FIELD_NAMES.has(key)) continue
    const value = parsed[key]
    if (typeof value === 'string' && value.trim()) return value.trim()
  }
  return ''
}
