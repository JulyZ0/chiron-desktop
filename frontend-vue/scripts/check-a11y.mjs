#!/usr/bin/env node
import { readdirSync, readFileSync, statSync, writeFileSync, existsSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { stripComments } from './strip-comments.mjs'

const ROOT = fileURLToPath(new URL('..', import.meta.url))
const BASELINE_PATH = join(ROOT, 'scripts', 'a11y-baseline.json')
const WRITE = process.argv.includes('--write-baseline')
const LIST = process.argv.includes('--list')

const NON_INTERACTIVE = new Set([
  'div', 'span', 'li', 'td', 'tr', 'th', 'section', 'article', 'p',
  'header', 'footer', 'ul', 'ol', 'dl', 'dt', 'dd',
])

const TAG_RE = /<([a-zA-Z][\w-]*)((?:"[^"]*"|'[^']*'|[^>"'])*)>/g

const CLICK_RE = /(?:@click(?:\.\w+)*|v-on:click(?:\.\w+)*)\s*=/
const ROLE_RE = /\brole\s*=/
const HREF_RE = /\bhref\s*=/
const ALT_RE = /\balt\s*=/
const CLICK_SELF_RE = /@click\.self\s*=/
const DECORATIVE_RE = /\baria-hidden\s*=/
const CLICK_DELEGATE_RE = /\bdata-click-delegate\b/

function walk(dir) {
  const out = []
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) {
      if (entry === '__tests__' || entry === 'node_modules') continue
      out.push(...walk(full))
    } else if (/\.vue$/.test(entry)) {
      out.push(full)
    }
  }
  return out
}

function scanVue(source) {
  const hits = {}
  const clean = stripComments(source)
  const add = (rule, index) => {
    ;(hits[rule] ??= []).push(clean.slice(0, index).split('\n').length)
  }
  TAG_RE.lastIndex = 0
  let m
  while ((m = TAG_RE.exec(clean)) !== null) {
    const tag = m[1].toLowerCase()
    const attrs = m[2]

    if (tag === 'img') {
      if (!ALT_RE.test(attrs)) add('img-missing-alt', m.index)
      continue
    }

    if (!CLICK_RE.test(attrs)) continue
    if (CLICK_SELF_RE.test(attrs)) continue
    if (ROLE_RE.test(attrs) || DECORATIVE_RE.test(attrs)) continue
    if (CLICK_DELEGATE_RE.test(attrs)) continue
    if (tag === 'a') {
      if (!HREF_RE.test(attrs)) add('clickable-nonsemantic', m.index)
      continue
    }
    if (NON_INTERACTIVE.has(tag)) add('clickable-nonsemantic', m.index)
  }
  return hits
}

const RULES = {
  'clickable-nonsemantic':
    '非交互元素绑了 @click 却不带 role —— 键盘无法聚焦。请改用 <button>，或补 role="button" + tabindex="0" + 键盘事件',
  'img-missing-alt': '<img> 缺 alt —— 装饰图请显式写 alt=""，否则屏幕阅读器会朗读文件名',
}

const LIVE_REGION_FILE = 'src/components/chat/MessageItem.vue'
const LIVE_REGION_RE = /\baria-live\s*=/

const current = {}
for (const file of walk(join(ROOT, 'src'))) {
  const rel = relative(ROOT, file).split('\\').join('/')
  const hits = scanVue(readFileSync(file, 'utf8'))
  if (Object.keys(hits).length > 0) current[rel] = hits
}
const sorted = Object.fromEntries(Object.entries(current).sort(([a], [b]) => a.localeCompare(b)))

const liveProblems = []
const livePath = join(ROOT, LIVE_REGION_FILE)
if (!existsSync(livePath)) {
  liveProblems.push(`${LIVE_REGION_FILE} 不存在 —— R3 的判据已与代码结构脱节？请更新本脚本`)
} else if (!LIVE_REGION_RE.test(stripComments(readFileSync(livePath, 'utf8')))) {
  liveProblems.push(
    `${LIVE_REGION_FILE} 里找不到 aria-live —— 流式回答对屏幕阅读器用户将**完全不可见**` +
    '（视觉上毫无变化，没有别的测试会红）。请保留形如 `:aria-live="item.streaming ? \'polite\' : \'off\'"` 的绑定',
  )
}
if (liveProblems.length) {
  console.error('可访问性契约失败 —— R3 流式 live region：')
  for (const p of liveProblems) console.error(`  ${p}`)
  process.exit(1)
}

if (WRITE) {
  const out = {}
  for (const [file, hits] of Object.entries(sorted)) {
    out[file] = Object.fromEntries(Object.entries(hits).map(([rule, lines]) => [rule, lines.length]))
  }
  writeFileSync(BASELINE_PATH, JSON.stringify(out, null, 2) + '\n', 'utf8')
  let total = 0
  for (const hits of Object.values(out)) for (const n of Object.values(hits)) total += n
  console.log(
    `基线已写入 ${relative(ROOT, BASELINE_PATH)}：${Object.keys(out).length} 个文件、${total} 处待修复`,
  )
  process.exit(0)
}

if (LIST) {
  let total = 0
  for (const [file, hits] of Object.entries(sorted)) {
    for (const [rule, lines] of Object.entries(hits)) {
      total += lines.length
      console.log(`${file}:${lines.join(',')}  [${rule}]`)
    }
  }
  console.log(`共 ${total} 处`)
  process.exit(0)
}

if (!existsSync(BASELINE_PATH)) {
  console.error('缺少 scripts/a11y-baseline.json —— 首次使用请先执行：node scripts/check-a11y.mjs --write-baseline')
  process.exit(1)
}
const baseline = JSON.parse(readFileSync(BASELINE_PATH, 'utf8'))

const grown = []
const shrinkable = []

for (const [file, hits] of Object.entries(sorted)) {
  for (const [rule, lines] of Object.entries(hits)) {
    const allowed = baseline[file]?.[rule] ?? 0
    if (lines.length > allowed) grown.push({ file, rule, lines, allowed })
  }
}
for (const [file, hits] of Object.entries(baseline)) {
  for (const [rule, allowed] of Object.entries(hits)) {
    const n = sorted[file]?.[rule]?.length ?? 0
    if (n < allowed) shrinkable.push(`${file} [${rule}]: ${allowed} → ${n}`)
  }
}

if (shrinkable.length) {
  console.log('基线可下调（修复成果可锁定，执行 --write-baseline）：')
  for (const line of shrinkable) console.log(`  ${line}`)
}

if (grown.length) {
  console.error('可访问性契约失败 —— 新增代码请保证键盘可达：')
  for (const g of grown) {
    console.error(`  ${g.file} [${g.rule}]: ${g.lines.length} 处（基线 ${g.allowed}）`)
    for (const ln of g.lines) console.error(`      L${ln}`)
  }
  console.error('')
  for (const [rule, hint] of Object.entries(RULES)) console.error(`  ${rule}：${hint}`)
  process.exit(1)
}

let total = 0
for (const hits of Object.values(sorted)) for (const lines of Object.values(hits)) total += lines.length
console.log(`可访问性契约通过（存量待修复 ${total} 处，分布在 ${Object.keys(sorted).length} 个文件）`)
