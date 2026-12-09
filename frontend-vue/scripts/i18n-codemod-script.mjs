#!/usr/bin/env node
import { readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = fileURLToPath(new URL('..', import.meta.url))
const APPLY = process.argv.includes('--apply')
const onlyIdx = process.argv.indexOf('--only')
const ONLY = onlyIdx >= 0 ? process.argv[onlyIdx + 1]?.split('\\').join('/') : null

const CJK = /[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff]/
const STRING_RE = /'((?:[^'\\\n]|\\.)*)'/g
const I18N_WRAPPED = /(?:\$t|(?<![\w.$])(?:t|tr)|i18n\.global\.t)\(\s*'(?:[^'\\]|\\.)*'\s*\)/g

const WHITE =
  /(?:\b(?:label|title|placeholder|description|hint|tooltip|okText|cancelText|errorText|emptyText|text|content)\s*:)|(?:message\.(?:success|error|warning|info|loading)\()/
const BLACK =
  /(?:===|!==|\bcase\b|\bswitch\b|\.includes\(|\.startsWith\(|\.endsWith\(|indexOf\(|\.match\()/

function isSafeText(s) {
  const text = s.trim()
  if (!text || text.length > 40) return false
  if (/[`{}()<>@:$\\%&]/.test(text)) return false
  if (/[\r\n\t]/.test(text)) return false
  if (/^(https?:|\/|#)/.test(text)) return false
  if (!CJK.test(text)) return false
  if (text.length < 2) return false
  return true
}

const esc = s =>
  s
    .replace(/\\/g, '\\\\')
    .replace(/'/g, "\\'")
    .replace(/\r/g, '\\r')
    .replace(/\n/g, '\\n')
    .replace(/\t/g, '\\t')

function walk(dir) {
  const out = []
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) {
      if (entry === '__tests__' || entry === 'locales') continue
      out.push(...walk(full))
    } else if (entry.endsWith('.vue')) {
      out.push(full)
    }
  }
  return out
}

const SETUP_RE = /<script\b[^>]*\bsetup\b[^>]*>([\s\S]*?)<\/script>/
const phrases = new Map()
const report = []

for (const file of walk(join(ROOT, 'src')).sort()) {
  const rel = relative(ROOT, file).split('\\').join('/')
  if (ONLY && rel !== ONLY) continue
  const source = readFileSync(file, 'utf8')
  const m = SETUP_RE.exec(source)
  if (!m) continue
  const inner = m[1]
  const innerStart = m.index + m[0].indexOf(inner)

  let call = 't'
  let needDecl = true
  let declLine = 'const { t } = useI18n()'
  const aliasMatch = /const\s*\{\s*t\s*:\s*(\w+)\s*\}\s*=\s*useI18n\(\)/.exec(inner)
  if (aliasMatch) {
    call = aliasMatch[1]
    needDecl = false
  } else if (/const\s*\{\s*t\s*\}\s*=\s*useI18n\(\)/.test(inner)) {
    call = 't'
    needDecl = false
  } else if (/(^|[^\w.$])t\s*=/.test(inner)) {
    call = 'tr'
    declLine = 'const { t: tr } = useI18n()'
  }
  const needImport = !/from\s+['"]vue-i18n['"]/.test(inner)

  let hits = 0
  const lines = inner.split('\n')
  const outLines = lines.map(line => {
    if (!CJK.test(line)) return line
    if (BLACK.test(line)) return line
    if (!WHITE.test(line)) return line
    const wrapped = [...line.matchAll(I18N_WRAPPED)].map(m => [m.index, m.index + m[0].length])
    return line.replace(STRING_RE, (whole, body, offset) => {
      if (wrapped.some(([a, b]) => offset >= a && offset < b)) return whole
      if (!isSafeText(body)) return whole
      hits++
      phrases.set(body.trim(), (phrases.get(body.trim()) ?? 0) + 1)
      return `${call}('${esc(body.trim())}')`
    })
  })

  if (hits === 0) continue

  let newInner = outLines.join('\n')
  if (needImport || needDecl) {
    const decls = []
    if (needImport) decls.push("import { useI18n } from 'vue-i18n'")
    if (needDecl) decls.push(declLine)
    let at = 0
    const IMPORT_END = [
      /^import[^\n]*from\s+['"][^'"]+['"]\s*$/gm,
      /^\}\s*from\s+['"][^'"]+['"]\s*$/gm,
      /^import\s+['"][^'"]+['"]\s*$/gm,
    ]
    for (const re of IMPORT_END) {
      for (const match of newInner.matchAll(re)) at = Math.max(at, match.index + match[0].length)
    }
    newInner =
      at > 0
        ? newInner.slice(0, at) + '\n' + decls.join('\n') + newInner.slice(at)
        : '\n' + decls.join('\n') + '\n' + newInner
  }

  report.push({ file: rel, hits, call, injected: needImport || needDecl })
  if (APPLY) {
    writeFileSync(file, source.slice(0, innerStart) + newInner + source.slice(innerStart + inner.length), 'utf8')
  }
}

const unique = [...phrases.keys()].sort()
console.log(`${APPLY ? '已写入' : 'dry-run'}：${report.length} 个文件 / ${report.reduce((a, r) => a + r.hits, 0)} 处替换 / ${unique.length} 条唯一原文`)
for (const r of report.sort((a, b) => b.hits - a.hits).slice(0, 15)) {
  console.log(`  ${r.hits.toString().padStart(3)}× ${r.file}${r.injected ? '  (+注入 useI18n)' : ''}`)
}
if (unique.length) {
  console.log('\n唯一原文（前 25）：')
  for (const p of unique.slice(0, 25)) console.log(`  ${p}`)
}

if (APPLY && unique.length) {
  const legacyPath = join(ROOT, 'src', 'locales', 'zh-CN', 'legacy.ts')
  const prev = readFileSync(legacyPath, 'utf8')
  const existing = new Set([...prev.matchAll(/^ {2}'((?:[^'\\]|\\.)*)':/gm)].map(x => x[1]))
  const added = unique.filter(p => !existing.has(esc(p)))
  if (added.length) {
    const lines = added.map(p => `  '${esc(p)}': '${esc(p)}',`).join('\n')
    writeFileSync(legacyPath, prev.replace(/\n\}\n$/, `\n${lines}\n}\n`), 'utf8')
  }
  console.log(`\nlegacy.ts 新增 ${added.length} 条（已存在 ${unique.length - added.length} 条）`)
}
