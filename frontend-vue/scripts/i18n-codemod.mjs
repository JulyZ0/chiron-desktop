#!/usr/bin/env node
import { readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = fileURLToPath(new URL('..', import.meta.url))
const APPLY = process.argv.includes('--apply')
const onlyIdx = process.argv.indexOf('--only')
const ONLY = onlyIdx >= 0 ? process.argv[onlyIdx + 1]?.split('\\').join('/') : null

const CJK = /[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff]/
const ATTRS = ['aria-label', 'label', 'title', 'placeholder', 'description', 'hint', 'ok-text', 'cancel-text', 'empty-text', 'alt']

function walk(dir) {
  const out = []
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) {
      if (entry === '__tests__') continue
      out.push(...walk(full))
    } else if (entry.endsWith('.vue')) {
      out.push(full)
    }
  }
  return out
}

function isSafeText(s) {
  if (!s || s.length > 60) return false
  if (/[`{}()<>@:$\\]/.test(s)) return false
  if (/^(https?:|\/|#)/.test(s)) return false
  if (!CJK.test(s)) return false
  if (s.includes('&')) return false
  if (/[\r\n\t]/.test(s)) return false
  if (s.trim().length < 2) return false
  return true
}

const esc = s =>
  s
    .replace(/\\/g, '\\\\')
    .replace(/'/g, "\\'")
    .replace(/\r/g, '\\r')
    .replace(/\n/g, '\\n')
    .replace(/\t/g, '\\t')

function templateSpan(source) {
  const start = source.indexOf('<template')
  const end = source.lastIndexOf('</template>')
  if (start < 0 || end < start) return null
  return [start, end]
}

const phrases = new Map()
const report = []

for (const file of walk(join(ROOT, 'src')).sort()) {
  const rel = relative(ROOT, file).split('\\').join('/')
  if (ONLY && rel !== ONLY) continue
  const source = readFileSync(file, 'utf8')
  const span = templateSpan(source)
  if (!span) continue
  const [s, e] = span
  let head = source.slice(0, s)
  let body = source.slice(s, e)
  let tail = source.slice(e)
  let hits = 0

  const attrRe = new RegExp(`\\s(${ATTRS.join('|')})="([^"]*)"`, 'g')
  body = body.replace(attrRe, (m, attr, val) => {
    const text = val.trim()
    if (!isSafeText(text)) return m
    if (val !== text) return m
    hits++
    phrases.set(text, (phrases.get(text) ?? 0) + 1)
    return ` :${attr}="$t('${esc(text)}')"`
  })

  body = body.replace(/>([^<>]*)</g, (m, inner) => {
    if (!CJK.test(inner)) return m
    const text = inner.trim()
    if (!isSafeText(text)) return m
    const lead = inner.slice(0, inner.indexOf(text))
    const trail = inner.slice(inner.indexOf(text) + text.length)
    hits++
    phrases.set(text, (phrases.get(text) ?? 0) + 1)
    return `>${lead}{{ $t('${esc(text)}') }}${trail}<`
  })

  if (hits > 0) {
    report.push({ file: rel, hits })
    if (APPLY) writeFileSync(file, head + body + tail, 'utf8')
  }
}

const unique = [...phrases.keys()].sort()
const totalHits = report.reduce((a, r) => a + r.hits, 0)
console.log(`${APPLY ? '已写入' : 'dry-run'}：${report.length} 个文件 / ${totalHits} 处替换 / ${unique.length} 条唯一原文`)
for (const r of report.sort((a, b) => b.hits - a.hits).slice(0, 20)) {
  console.log(`  ${r.hits.toString().padStart(3)}× ${r.file}`)
}
if (unique.length) {
  console.log('\n唯一原文（前 30，将作为 locales/zh-CN/legacy.ts 的键）：')
  for (const p of unique.slice(0, 30)) console.log(`  ${p}`)
}

if (APPLY && unique.length) {
  const lines = unique.map(p => `  '${esc(p)}': '${esc(p)}',`).join('\n')
  const content = `/**
 * legacy 域：**存量自动抽取**的模板文案（原文即 key）。
 *
 * 来源：scripts/i18n-codemod.mjs 对 Vue 模板中静态中文文案的替换（$t('原文')）。
 * 约定：
 *   - 这里是 gettext 风格的 msgid —— 键就是 zh-CN 原文，因此本文件即源语言译文；
 *   - en-US / ar 的对应文件可留空（vue-i18n 会回退到本文件），
 *     翻译是可并行的独立任务，不阻塞代码；
 *   - 后续「语义化 key」改造只需改键与调用点，不动文案。
 */
export default {
${lines}
}
`
  writeFileSync(join(ROOT, 'src', 'locales', 'zh-CN', 'legacy.ts'), content, 'utf8')
  console.log(`\n已写入 src/locales/zh-CN/legacy.ts（${unique.length} 条）`)
  console.log('记得把 legacy 域接入 src/locales/*/index.ts 的 messages。')
}
