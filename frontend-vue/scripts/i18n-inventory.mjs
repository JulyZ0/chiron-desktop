#!/usr/bin/env node
import { readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = fileURLToPath(new URL('..', import.meta.url))
const OUT = join(ROOT, 'scripts', 'i18n-inventory.json')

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

const I18N_CALL = /(?:\$t|(?<![\w.$])(?:t|tr)|i18n\.global\.t)\(\s*'((?:[^'\\]|\\.)*)'(?:\s*,[^)]*)?\)/g

function stripI18nCalls(source) {
  return source.replace(I18N_CALL, (m) => "$t('')" + '\n'.repeat(m.split('\n').length - 1))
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

function quotedPhrases(line) {
  const out = []
  for (const re of [/'([^'\\]*[\u3400-\u4dbf\u4e00-\u9fff][^'\\]*)'/g, /"([^"\\]*[\u3400-\u4dbf\u4e00-\u9fff][^"\\]*)"/g, /`([^`\\]*[\u3400-\u4dbf\u4e00-\u9fff][^`\\]*)`/g]) {
    for (const m of line.matchAll(re)) out.push(m[1].trim())
  }
  return out
}

const files = []
const phraseCount = new Map()

for (const file of walk(join(ROOT, 'src')).sort()) {
  const rel = relative(ROOT, file).split('\\').join('/')
  const lines = stripI18nCalls(stripComments(readFileSync(file, 'utf8'))).split(/\r?\n/)
  const entries = []
  lines.forEach((line, i) => {
    if (!CJK.test(line)) return
    entries.push({ line: i + 1, text: line.trim().slice(0, 200) })
    for (const p of quotedPhrases(line)) {
      if (p && p.length <= 24) phraseCount.set(p, (phraseCount.get(p) ?? 0) + 1)
    }
  })
  if (entries.length) files.push({ file: rel, count: entries.length, entries })
}

const frequent = [...phraseCount.entries()]
  .filter(([, n]) => n >= 3)
  .sort((a, b) => b[1] - a[1])
  .slice(0, 60)
  .map(([phrase, n]) => ({ phrase, occurrences: n }))

const inventory = {
  generated_by: 'scripts/i18n-inventory.mjs',
  totals: {
    files: files.length,
    lines: files.reduce((a, f) => a + f.count, 0),
  },
  frequent_phrases: frequent,
  files,
}

writeFileSync(OUT, JSON.stringify(inventory, null, 2) + '\n', 'utf8')
console.log(`清单已写入 scripts/i18n-inventory.json：${inventory.totals.files} 个文件 / ${inventory.totals.lines} 行`)
console.log(`高频短语（≥3 次）${frequent.length} 条，前 10：`)
for (const { phrase, occurrences } of frequent.slice(0, 10)) {
  console.log(`  ${occurrences}× ${phrase}`)
}
