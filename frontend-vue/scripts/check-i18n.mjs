#!/usr/bin/env node
import { readdirSync, readFileSync, statSync, writeFileSync, existsSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = fileURLToPath(new URL('..', import.meta.url))
const BASELINE_PATH = join(ROOT, 'scripts', 'i18n-baseline.json')
const WRITE = process.argv.includes('--write-baseline')

const CJK = /[\u3400-\u4dbf\u4e00-\u9fff\uf900-\ufaff]/

function stripComments(source) {
  const blank = (m) => m.replace(/[^\n]/g, ' ')
  let out = source.replace(/<style[\s\S]*?<\/style>/g, blank)
  out = out.replace(/<!--[\s\S]*?-->/g, blank)
  out = out.replace(/\/\*[\s\S]*?\*\//g, blank)
  out = out
    .split(/\r?\n/)
    .map(line => line.replace(/(^|[^:'"`\\])\/\/.*$/, '$1'))
    .join('\n')
  return out
}

function walk(dir) {
  const out = []
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) {
      if (entry === '__tests__' || entry === 'locales' || entry === 'i18n') continue
      out.push(...walk(full))
    } else if (/\.(vue|ts)$/.test(entry) && !/\.spec\.ts$/.test(entry) && !/\.d\.ts$/.test(entry)) {
      out.push(full)
    }
  }
  return out
}

const I18N_CALL = /(?:\$t|(?<![\w.$])(?:t|tr)|i18n\.global\.t)\(\s*'((?:[^'\\]|\\.)*)'(?:\s*,[^)]*)?\)/g

function stripI18nCalls(source) {
  return source.replace(I18N_CALL, "$t('')")
}

function countUserFacingCjk(source) {
  let n = 0
  for (const line of stripI18nCalls(stripComments(source)).split(/\r?\n/)) {
    if (CJK.test(line)) n++
  }
  return n
}

const counts = new Map()
for (const file of walk(join(ROOT, 'src'))) {
  const rel = relative(ROOT, file).split('\\').join('/')
  const n = countUserFacingCjk(readFileSync(file, 'utf8'))
  if (n > 0) counts.set(rel, n)
}

const current = Object.fromEntries([...counts.entries()].sort(([a], [b]) => a.localeCompare(b)))

const { createI18n } = await import('vue-i18n')
const legacySrc = readFileSync(join(ROOT, 'src/locales/zh-CN/legacy.ts'), 'utf8')
const legacyKeys = [...legacySrc.matchAll(/^ {2}'((?:[^'\\]|\\.)*)': /gm)].map(m => m[1])
const probe = createI18n({
  legacy: false,
  locale: 'zh-CN',
  messages: { 'zh-CN': Object.fromEntries(legacyKeys.map(k => [k, k])) },
  missingWarn: false,
  fallbackWarn: false,
})
const brokenKeys = []
const suspicious = []
for (const k of legacyKeys) {
  try {
    probe.global.t(k)
  } catch (e) {
    brokenKeys.push(`${k} —— ${String(e).split('\n')[0]}`)
    continue
  }
  if (/[|@]/.test(k.replace(/\{[^}]*\}/g, ''))) suspicious.push(k)
}
if (brokenKeys.length || suspicious.length) {
  if (brokenKeys.length) {
    console.error('i18n 消息编译失败 —— 键里含**字面** `{` / `}`（vue-i18n 会当插值解析，运行时直接抛错）：')
    for (const line of brokenKeys) console.error(`  ${line}`)
    console.error('')
    console.error("修复：把字面花括号当**参数**传入 —— t('…{ph}…', { ph: '{{.SiteName}}' })，不要写进消息本身；")
    console.error("      若正文本身就是含花括号的技术示例，用 t('{jsonExample}', { jsonExample: '…' })。")
  }
  if (suspicious.length) {
    console.error('i18n 消息含**歧义符号**（插值之外出现 `|` 复数分隔 或 `@` linked message）：')
    for (const line of suspicious) console.error(`  ${line}`)
    console.error('')
    console.error("修复：把这类符号当**参数**传入 —— t('启用 {sep} 停用', { sep: '|' })，或改用不含歧义符号的表达。")
  }
  process.exit(1)
}

if (WRITE) {
  writeFileSync(BASELINE_PATH, JSON.stringify(current, null, 2) + '\n', 'utf8')
  const total = Object.values(current).reduce((a, b) => a + b, 0)
  console.log(`基线已写入 ${relative(ROOT, BASELINE_PATH)}：${Object.keys(current).length} 个文件、${total} 行待迁移`)
  process.exit(0)
}

if (!existsSync(BASELINE_PATH)) {
  console.error('缺少 scripts/i18n-baseline.json —— 首次使用请先执行：node scripts/check-i18n.mjs --write-baseline')
  process.exit(1)
}
const baseline = JSON.parse(readFileSync(BASELINE_PATH, 'utf8'))

const grown = []
for (const [file, n] of Object.entries(current)) {
  const allowed = baseline[file] ?? 0
  if (n > allowed) grown.push(`${file}: ${n} 行含中文（基线 ${allowed}）`)
}

const shrinkable = []
for (const [file, allowed] of Object.entries(baseline)) {
  const n = current[file] ?? 0
  if (n < allowed) shrinkable.push(`${file}: ${allowed} → ${n}`)
}

if (shrinkable.length) {
  console.log('基线可下调（迁移成果可锁定，执行 --write-baseline）：')
  for (const line of shrinkable) console.log(`  ${line}`)
}

if (grown.length) {
  console.error('i18n 契约失败 —— 新增用户可见文案请走 i18n（$t / t()），不要硬编码中文：')
  for (const line of grown) console.error(`  ${line}`)
  console.error('')
  console.error('参考：src/i18n/index.ts（t 入口）、src/locales/zh-CN/（源语言）')
  process.exit(1)
}

const CJK_KEY_CALL = /(\$t|\b(?:translate|hasMessage|tr|tt|tc|te|t))\(\s*(?:'((?:[^'\\]|\\.)*)'|"((?:[^"\\]|\\.)*)"|`((?:[^`\\]|\\.)*)`)\s*[,)]/g
const offenders = []
for (const file of walk(join(ROOT, 'src'))) {
  if (/\.test\.ts$/.test(file)) continue
  const rel = relative(ROOT, file).split('\\').join('/')
  const src = stripComments(readFileSync(file, 'utf8'))
  CJK_KEY_CALL.lastIndex = 0
  let m
  while ((m = CJK_KEY_CALL.exec(src))) {
    const key = m[2] ?? m[3] ?? m[4]
    if (key == null) continue
    if (key.includes('${')) continue
    if (CJK.test(key)) offenders.push(`${rel}: ${m[0].replace(/\s+/g, ' ').slice(0, 100)}`)
  }
}
if (offenders.length) {
  console.error(`i18n 契约失败 —— ${offenders.length} 处翻译调用用了中文字面键（legacy 已清空，这些键必然缺失）：`)
  for (const line of offenders) console.error(`  ${line}`)
  console.error('')
  console.error('修复：把文案写进 src/locales/zh-CN/<域>.ts（新 key 用 <域>.<语义>），调用点改 t(\'域.key\')，')
  console.error('      再补 en-US / ar 译文。')
  process.exit(1)
}

const total = Object.values(current).reduce((a, b) => a + b, 0)
console.log(`i18n 契约通过（存量待迁移 ${total} 行，分布在 ${Object.keys(current).length} 个文件）`)
