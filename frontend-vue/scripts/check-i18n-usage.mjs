#!/usr/bin/env node
import { mkdtempSync, readFileSync, readdirSync, writeFileSync, existsSync, statSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, relative } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { build } from 'esbuild'

const ROOT = fileURLToPath(new URL('..', import.meta.url))
const SRC_DIR = join(ROOT, 'src')
const LOCALES_DIR = join(SRC_DIR, 'locales')
const BASELINE_PATH = join(ROOT, 'scripts', 'i18n-usage-baseline.json')
const SOURCE = 'zh-CN'

const SOURCE_EXTS = ['.vue', '.ts']
const SKIP_DIRS = new Set(['locales', '__tests__', 'node_modules'])

const WRITE = process.argv.includes('--write-baseline')
const LIST = process.argv.includes('--list')

function flatten(obj, prefix = '', out = new Map()) {
  for (const [k, v] of Object.entries(obj)) {
    const key = prefix ? `${prefix}.${k}` : k
    if (v && typeof v === 'object') flatten(v, key, out)
    else out.set(key, String(v))
  }
  return out
}

async function loadLocale(lang) {
  const tmp = mkdtempSync(join(tmpdir(), 'chiron-i18n-usage-'))
  await build({
    entryPoints: [join(LOCALES_DIR, lang, 'index.ts')],
    bundle: true,
    format: 'esm',
    platform: 'node',
    outExtension: { '.js': '.mjs' },
    outbase: LOCALES_DIR,
    outdir: tmp,
    logLevel: 'silent',
  })
  const mod = await import(pathToFileURL(join(tmp, lang, 'index.mjs')).href)
  return flatten(mod.default)
}

function collectFiles(dir, out = []) {
  for (const name of readdirSync(dir)) {
    const full = join(dir, name)
    const stat = statSync(full)
    if (stat.isDirectory()) {
      if (SKIP_DIRS.has(name)) continue
      collectFiles(full, out)
    } else if (SOURCE_EXTS.some(ext => name.endsWith(ext))) {
      out.push(full)
    }
  }
  return out
}

const CALL_RE = /(?<![\w$.])(\$?t|\$?tr|\$?te)\(\s*(['"])((?:(?!\2).)+)\2/g
const TEMPLATE_RE = /(?<![\w$.])(\$?t|\$?tr|\$?te)\(\s*`([^`$]*)`/g

function lineOf(text, index) {
  let line = 1
  for (let i = 0; i < index; i += 1) if (text.charCodeAt(i) === 10) line += 1
  return line
}

const source = await loadLocale(SOURCE)
const files = collectFiles(SRC_DIR)
const hits = []

for (const file of files) {
  const text = readFileSync(file, 'utf8')
  for (const re of [CALL_RE, TEMPLATE_RE]) {
    re.lastIndex = 0
    let m
    while ((m = re.exec(text)) !== null) {
      const key = m[2] !== undefined ? m[3] : m[2]
      if (!key || !key.includes('.')) continue
      hits.push({ key, file: relative(ROOT, file), line: lineOf(text, m.index) })
    }
  }
}

const missing = hits.filter(h => !source.has(h.key))
const missingKeys = [...new Set(missing.map(h => h.key))]

if (LIST) {
  for (const h of missing) console.log(`${h.file}:${h.line}  ${h.key}`)
  console.log(`\n共 ${missing.length} 处引用指向 ${missingKeys.length} 个不存在的 key（扫描 ${files.length} 个文件）`)
  process.exit(0)
}

if (WRITE) {
  writeFileSync(BASELINE_PATH, JSON.stringify({ [SOURCE]: missingKeys.length }, null, 2) + '\n', 'utf8')
  console.log(`译文使用基线已写入 ${relative(ROOT, BASELINE_PATH)}：${missingKeys.length}`)
  process.exit(0)
}

const baseline = existsSync(BASELINE_PATH)
  ? (JSON.parse(readFileSync(BASELINE_PATH, 'utf8'))[SOURCE] ?? 0)
  : 0

if (missingKeys.length > baseline) {
  console.error(
    `i18n 使用检查失败：${missingKeys.length} 个 key 在 ${SOURCE} 里不存在（基线 ${baseline}）。` +
      '这些文案在界面上会原样显示成 key，含占位符的还会跳过插值：',
  )
  for (const h of missing.slice(0, 60)) console.error(`  ${h.file}:${h.line}  ${h.key}`)
  if (missing.length > 60) console.error(`  …另有 ${missing.length - 60} 处`)
  console.error('修复：补齐三份 locale，或改用已存在的 key。跑 --list 看完整清单。')
  process.exit(1)
}

const note = missingKeys.length < baseline
  ? `（本批修复 ${baseline - missingKeys.length} 个，可执行 --write-baseline 锁定）`
  : ''
console.log(
  `i18n 使用检查通过：扫描 ${files.length} 个源码文件，${hits.length} 处 t() 引用全部命中 ${SOURCE} 键集${note}`,
)
