#!/usr/bin/env node
import { readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = fileURLToPath(new URL('..', import.meta.url))
const APPLY = process.argv.includes('--apply')
const onlyIdx = process.argv.indexOf('--only')
const ONLY = onlyIdx >= 0 ? process.argv[onlyIdx + 1]?.split('\\').join('/') : null

const CJK = /[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff]/
const STRING_RE = /'((?:[^'\\\n]|\\.)*)'/g
const I18N_WRAPPED = /(?:\$t|(?<![\w.$])(?:t|tr)|i18n\.global\.t)\(\s*'(?:[^'\\]|\\.)*'\s*\)/g
const WHITE =
  /(?:\b(?:label|title|placeholder|description|hint|tooltip|okText|cancelText|errorText|emptyText|text|content|message)\s*:)|(?:message\.(?:success|error|warning|info|loading)\()/
const BLACK = /(?:===|!==|\bcase\b|\bswitch\b|\.includes\(|\.startsWith\(|\.endsWith\(|indexOf\(|\.match\()/

const SKIP_DIRS = new Set(['__tests__', 'locales', 'i18n'])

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

function walk(dir, out = []) {
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) {
      if (SKIP_DIRS.has(entry)) continue
      walk(full, out)
    } else if (
      (entry.endsWith('.ts') || entry.endsWith('.vue')) &&
      !entry.endsWith('.spec.ts') &&
      !entry.endsWith('.d.ts')
    ) {
      out.push(full)
    }
  }
  return out
}

function i18nImport(file) {
  let rel = relative(dirname(file), join(ROOT, 'src', 'i18n')).split('\\').join('/')
  if (!rel.startsWith('.')) rel = './' + rel
  return `import { t } from '${rel}'`
}

const PLAIN_SCRIPT_RE = /<script(?![^>]*\bsetup\b)[^>]*>([\s\S]*?)<\/script>/

const phrases = new Map()
const report = []

for (const file of walk(join(ROOT, 'src')).sort()) {
  const rel = relative(ROOT, file).split('\\').join('/')
  if (ONLY && rel !== ONLY) continue
  const source = readFileSync(file, 'utf8')

  let inner = null
  let innerStart = 0
  if (file.endsWith('.ts')) {
    inner = source
    innerStart = 0
  } else {
    const m = PLAIN_SCRIPT_RE.exec(source)
    if (!m) continue
    inner = m[1]
    innerStart = m.index + m[0].indexOf(inner)
  }
  if (!inner || !CJK.test(inner)) continue

  const call = 't'
  const needImport = !/import\s*\{\s*t\s*\}\s*from\s+['"][^'"]*i18n['"]/.test(inner)

  let hits = 0
  let newInner = inner
    .split('\n')
    .map(line => {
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
    .join('\n')

  if (hits === 0) continue

  if (needImport) {
    let at = 0
    for (const re of [
      /^import[^\n]*from\s+['"][^'"]+['"]\s*$/gm,
      /^\}\s*from\s+['"][^'"]+['"]\s*$/gm,
      /^import\s+['"][^'"]+['"]\s*$/gm,
    ]) {
      for (const match of newInner.matchAll(re)) at = Math.max(at, match.index + match[0].length)
    }
    const decl = i18nImport(file)
    newInner = at > 0 ? newInner.slice(0, at) + '\n' + decl + newInner.slice(at) : decl + '\n' + newInner
  }

  report.push({ file: rel, hits, injected: needImport })
  if (APPLY) {
    writeFileSync(file, source.slice(0, innerStart) + newInner + source.slice(innerStart + inner.length), 'utf8')
  }
}

const unique = [...phrases.keys()].sort()
console.log(`${APPLY ? '已写入' : 'dry-run'}：${report.length} 个文件 / ${report.reduce((a, r) => a + r.hits, 0)} 处替换 / ${unique.length} 条唯一原文`)
for (const r of report.sort((a, b) => b.hits - a.hits).slice(0, 15)) {
  console.log(`  ${r.hits.toString().padStart(3)}× ${r.file}${r.injected ? '  (+注入 t)' : ''}`)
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
