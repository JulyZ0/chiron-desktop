#!/usr/bin/env node
import { mkdtempSync, readFileSync, writeFileSync, existsSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, relative } from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { build } from 'esbuild'

const ROOT = fileURLToPath(new URL('..', import.meta.url))
const LOCALES_DIR = join(ROOT, 'src', 'locales')
const BASELINE_PATH = join(ROOT, 'scripts', 'i18n-keys-baseline.json')
const SOURCE = 'zh-CN'
const TARGETS = ['en-US', 'ar']
const DOMAIN_PREFIXES = [
  'common.', 'chat.', 'errors.', 'auth.', 'admin.',
  'workflow.', 'agent.', 'knowledge.', 'mail.', 'memory.', 'media.', 'billing.', 'settings.',
  'notifications.',
  'market.',
  'health.',
  'menubar.',
]

const WRITE = process.argv.includes('--write-baseline')
const listIdx = process.argv.indexOf('--list-missing')
const LIST_MISSING = listIdx === -1 ? null : process.argv[listIdx + 1]

function flatten(obj, prefix = '', out = new Map()) {
  for (const [k, v] of Object.entries(obj)) {
    const key = prefix ? `${prefix}.${k}` : k
    if (v && typeof v === 'object') flatten(v, key, out)
    else out.set(key, String(v))
  }
  return out
}

async function loadLocale(lang) {
  const tmp = mkdtempSync(join(tmpdir(), 'chiron-i18n-'))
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

const source = await loadLocale(SOURCE)
const sourceKeys = [...source.keys()]

if (LIST_MISSING) {
  if (!TARGETS.includes(LIST_MISSING)) {
    console.error(`--list-missing 只支持 ${TARGETS.join(' / ')}，收到：${LIST_MISSING}`)
    process.exit(1)
  }
  const target = await loadLocale(LIST_MISSING)
  const missing = sourceKeys.filter(k => !target.has(k))
  console.log(missing.join('\n'))
  console.error(`\n${LIST_MISSING}：待翻译 ${missing.length} / ${sourceKeys.length} 条`)
  process.exit(0)
}

const errors = []
const summary = []

for (const lang of TARGETS) {
  const target = await loadLocale(lang)

  const missingDomain = []
  const missingLegacy = []
  for (const key of sourceKeys) {
    if (target.has(key)) continue
    if (DOMAIN_PREFIXES.some(p => key.startsWith(p))) missingDomain.push(key)
    else missingLegacy.push(key)
  }
  const extra = [...target.keys()].filter(k => !source.has(k))

  if (missingDomain.length) {
    errors.push(
      `${lang} 语义域缺 ${missingDomain.length} 个键（必须与 zh-CN 一一对应；` +
        `缺键会让含 {占位符} 的文案显示成未插值的 key）：`,
    )
    for (const k of missingDomain) errors.push(`  ${k}`)
  }
  if (extra.length) {
    errors.push(`${lang} 有 ${extra.length} 个 zh-CN 不存在的键（key 改名后请同步清理）：`)
    for (const k of extra) errors.push(`  ${k}`)
  }
  summary.push({ lang, missingDomain: missingDomain.length, missingLegacy: missingLegacy.length, extra: extra.length })
}

const currentBaseline = Object.fromEntries(summary.map(s => [s.lang, s.missingLegacy]))

if (WRITE) {
  writeFileSync(BASELINE_PATH, JSON.stringify(currentBaseline, null, 2) + '\n', 'utf8')
  console.log(`legacy 待翻译基线已写入 ${relative(ROOT, BASELINE_PATH)}：` +
    summary.map(s => `${s.lang} ${s.missingLegacy}`).join('、'))
  process.exit(0)
}

if (!existsSync(BASELINE_PATH)) {
  console.error('缺少 scripts/i18n-keys-baseline.json —— 请先执行：node scripts/check-i18n-keys.mjs --write-baseline')
  process.exit(1)
}
const baseline = JSON.parse(readFileSync(BASELINE_PATH, 'utf8'))

for (const s of summary) {
  const allowed = baseline[s.lang] ?? 0
  if (s.missingLegacy > allowed) {
    errors.push(
      `${s.lang} 的 legacy 待翻译数上升 —— ${s.missingLegacy}（基线 ${allowed}）。` +
        `新增文案请同时补 en-US / ar，或走语义域 key。`,
    )
  }
}

if (errors.length) {
  console.error('i18n 键集检查失败：')
  for (const line of errors) console.error(`  ${line}`)
  process.exit(1)
}

for (const s of summary) {
  const allowed = baseline[s.lang] ?? 0
  const note = s.missingLegacy < allowed ? `（本批新增译文 ${allowed - s.missingLegacy} 条，可执行 --write-baseline 锁定）` : ''
  console.log(`  ${s.lang}：语义域对齐 ✓，legacy 待翻译 ${s.missingLegacy} 条${note}`)
}
console.log('i18n 键集检查通过')
