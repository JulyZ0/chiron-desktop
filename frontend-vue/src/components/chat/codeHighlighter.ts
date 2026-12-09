export interface HighlightAdapter {
  getLanguage(name: string): unknown
  highlight(code: string, options: { language: string }): { value: string }
  highlightAuto(code: string): { value: string }
}

const PENDING_SELECTOR = 'pre code[data-lang]:not([data-highlighted])'

export const LINE_NUMBER_MIN_LINES = 5

let injected: HighlightAdapter | null = null
let loader: Promise<HighlightAdapter> | null = null

export function setHighlightAdapter(adapter: HighlightAdapter | null): void {
  injected = adapter
  loader = null
}

function loadAdapter(): Promise<HighlightAdapter> {
  if (injected) return Promise.resolve(injected)
  if (!loader) {
    loader = import('highlight.js/lib/common')
      .then(mod => ((mod as { default?: HighlightAdapter }).default ?? (mod as unknown as HighlightAdapter)))
      .catch((err) => {
        loader = null
        throw err
      })
  }
  return loader
}

export function splitHtmlLines(html: string): string[] {
  const lines: string[] = []
  const open: string[] = []
  let current = ''
  let i = 0

  while (i < html.length) {
    const ch = html[i]!
    if (ch === '<') {
      const end = html.indexOf('>', i)
      if (end === -1) {
        current += html.slice(i)
        break
      }
      const tag = html.slice(i, end + 1)
      current += tag
      if (/^<span[\s>]/i.test(tag)) open.push(tag)
      else if (/^<\/span/i.test(tag)) open.pop()
      i = end + 1
      continue
    }
    if (ch === '\n') {
      lines.push(current + '</span>'.repeat(open.length))
      current = open.join('')
      i++
      continue
    }
    current += ch
    i++
  }
  lines.push(current)
  return lines
}

export const COMMENT_FOLD_MIN_LINES = 3

const COMMENT_PREFIXES: Record<string, string[]> = {
  python: ['#'], ruby: ['#'], bash: ['#'], yaml: ['#'], ini: ['#'], toml: ['#'],
  go: ['//'], rust: ['//'], java: ['//'], kotlin: ['//'], csharp: ['//'],
  javascript: ['//'], typescript: ['//'], scss: ['//'], php: ['//', '#'],
  css: ['/*', '*'], sql: ['--'],
}

const DEFAULT_COMMENT_PREFIXES = ['//', '#']

export function commentPrefixes(lang: string): string[] {
  return COMMENT_PREFIXES[lang] ?? DEFAULT_COMMENT_PREFIXES
}

export function htmlToText(html: string): string {
  return html
    .replace(/<[^>]*>/g, '')
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'")
    .replace(/&amp;/g, '&')
}

export function isCommentLine(text: string, prefixes: string[]): boolean {
  const trimmed = text.trim()
  if (!trimmed) return false
  return prefixes.some(prefix => trimmed.startsWith(prefix))
}

export function findCommentRuns(
  texts: string[],
  prefixes: string[],
  minLines = COMMENT_FOLD_MIN_LINES,
): Array<[number, number]> {
  const runs: Array<[number, number]> = []
  let start = -1
  for (let i = 0; i <= texts.length; i++) {
    const isComment = i < texts.length && isCommentLine(texts[i]!, prefixes)
    if (isComment) {
      if (start === -1) start = i
    } else if (start !== -1) {
      if (i - start >= minLines) runs.push([start, i])
      start = -1
    }
  }
  return runs
}

function addLineNumbers(block: HTMLElement, startLine = 1): number {
  const lines = splitHtmlLines(block.innerHTML)
  if (lines.length < LINE_NUMBER_MIN_LINES) return lines.length

  const runs = findCommentRuns(
    lines.map(htmlToText),
    commentPrefixes(block.dataset.lang || ''),
  )
  const foldOf = new Map<number, { id: string; head: boolean; count: number }>()
  runs.forEach(([from, to], index) => {
    const id = `f${index}`
    for (let line = from; line < to; line++) {
      foldOf.set(line, { id, head: line === from, count: to - from })
    }
  })

  block.dataset.numbered = '1'
  block.innerHTML = lines
    .map((line, index) => {
      const fold = foldOf.get(index)
      let attrs = ''
      let extraClass = ''
      if (fold?.head) {
        attrs = ` data-fold-toggle="1" data-fold-id="${fold.id}" data-fold-hidden="${fold.count - 1}"`
        extraClass = ' code-fold-head'
      } else if (fold) {
        attrs = ` data-fold-id="${fold.id}" data-fold-state="collapsed"`
        extraClass = ' code-fold-body'
      }
      return `<span class="code-line${extraClass}"${attrs}><span class="code-line-no">${index + startLine}</span><span class="code-line-body">${line}</span></span>`
    })
    .join('')
  return lines.length
}

function bindFoldToggles(host: HTMLElement): void {
  if (host.dataset.foldBound === '1') return
  host.dataset.foldBound = '1'
  host.addEventListener('click', (event) => {
    const target = event.target as HTMLElement | null
    const head = target?.closest<HTMLElement>('[data-fold-toggle]')
    if (!head || !host.contains(head)) return
    const id = head.dataset.foldId
    if (!id) return
    const expanded = head.dataset.foldOpen === '1'
    head.dataset.foldOpen = expanded ? '0' : '1'
    const next = expanded ? 'collapsed' : 'open'
    host.querySelectorAll<HTMLElement>('[data-fold-id]').forEach((row) => {
      if (row === head || row.dataset.foldId !== id) return
      row.dataset.foldState = next
    })
  })
}

export async function highlightCodeBlocks(host: HTMLElement, startLine = 1): Promise<void> {
  const blocks = host.querySelectorAll<HTMLElement>(PENDING_SELECTOR)
  if (!blocks.length) return

  bindFoldToggles(host)

  let hljs: HighlightAdapter | null = null
  try {
    hljs = await loadAdapter()
  } catch {
    hljs = null
  }

  let lineCursor = startLine
  for (const block of Array.from(blocks)) {
    const lang = block.dataset.lang || ''
    const code = block.textContent || ''
    block.dataset.highlighted = '1'
    if (hljs) {
      try {
        block.innerHTML = lang && hljs.getLanguage(lang)
          ? hljs.highlight(code, { language: lang }).value
          : hljs.highlightAuto(code).value
        block.classList.add('hljs')
      } catch {
        block.textContent = code
        block.classList.remove('hljs')
      }
    }
    const declared = Number(block.dataset.startLine || '')
    const from = Number.isFinite(declared) && declared > 0 ? declared : lineCursor
    lineCursor = from + addLineNumbers(block, from)
  }
}
