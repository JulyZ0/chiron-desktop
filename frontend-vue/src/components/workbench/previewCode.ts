export const PREVIEW_LINE_LIMIT = 2000

const EXT_TO_LANG: Record<string, string> = {
  ts: 'typescript', tsx: 'typescript', js: 'javascript', jsx: 'javascript', mjs: 'javascript',
  cjs: 'javascript', vue: 'xml', html: 'xml', htm: 'xml', xml: 'xml', svg: 'xml',
  css: 'css', scss: 'scss', less: 'less',
  py: 'python', go: 'go', rs: 'rust', java: 'java', kt: 'kotlin', rb: 'ruby',
  php: 'php', cs: 'csharp', cpp: 'cpp', cc: 'cpp', h: 'cpp', c: 'c',
  sh: 'bash', bash: 'bash', zsh: 'bash', ps1: 'powershell',
  json: 'json', yaml: 'yaml', yml: 'yaml', toml: 'ini', ini: 'ini',
  sql: 'sql', md: 'markdown', dockerfile: 'dockerfile',
}

const NAME_TO_LANG: Record<string, string> = {
  dockerfile: 'dockerfile',
  makefile: 'makefile',
  'go.mod': 'go',
  'go.sum': 'go',
  gemfile: 'ruby',
  rakefile: 'ruby',
  '.gitignore': 'bash',
  '.dockerignore': 'bash',
  '.env': 'bash',
}

export function langOf(path: string): string {
  const name = String(path || '').split('/').pop() || ''
  const byName = NAME_TO_LANG[name.toLowerCase()]
  if (byName) return byName
  const ext = name.includes('.') ? name.split('.').pop()!.toLowerCase() : ''
  return EXT_TO_LANG[ext] || ''
}

export function truncatePreview(
  raw: string,
  more?: { serverTruncated?: boolean; totalLines?: number },
): { text: string; dropped: number } {
  const source = String(raw ?? '')
  const lines = source.split('\n')
  if (lines.length > PREVIEW_LINE_LIMIT) {
    return {
      text: lines.slice(0, PREVIEW_LINE_LIMIT).join('\n'),
      dropped: lines.length - PREVIEW_LINE_LIMIT,
    }
  }
  if (more?.serverTruncated) {
    const total = typeof more.totalLines === 'number' ? more.totalLines : 0
    return { text: source, dropped: Math.max(total - lines.length, 1) }
  }
  return { text: source, dropped: 0 }
}
