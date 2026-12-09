#!/usr/bin/env node
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { stripComments } from './strip-comments.mjs'

const ROOT = fileURLToPath(new URL('..', import.meta.url))

const BASELINE = {}

const COLOR_LITERAL = /#[0-9a-fA-F]{3,8}\b|\brgba?\(|\bhsla?\(/g
const TOKEN_DEFINITION = /^\s*--[a-z0-9-]+\s*:/
const VAR_WITH_FALLBACK = /var\(--[^)]*\)/g

const SCRIPT_BLOCK = /<script[\s\S]*?<\/script>/g
function stripScriptBlocks(source) {
  return source.replace(SCRIPT_BLOCK, m => m.replace(/[^\n]/g, ' '))
}

function walk(dir) {
  const out = []
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) out.push(...walk(full))
    else if (/\.(vue|css)$/.test(entry)) out.push(full)
  }
  return out
}

const counts = new Map()
for (const file of walk(join(ROOT, 'src'))) {
  let n = 0
  for (const line of stripComments(stripScriptBlocks(readFileSync(file, 'utf8'))).split('\n')) {
    if (TOKEN_DEFINITION.test(line)) continue
    n += (line.replace(VAR_WITH_FALLBACK, 'VAR').match(COLOR_LITERAL) || []).length
  }
  if (n > 0) counts.set(relative(ROOT, file).split('\\').join('/'), n)
}

const grown = []
for (const [file, n] of counts) {
  const allowed = BASELINE[file] ?? 0
  if (n > allowed) grown.push(`${file}: ${n} 处硬编码色值（基线 ${allowed}）`)
}

for (const file of Object.keys(BASELINE)) {
  if (!counts.has(file)) console.log(`基线可下调（该文件已清零）：${file}`)
}

if (grown.length) {
  console.error('主题 token 契约失败 —— 请改用 src/style.css 的 CSS 变量：')
  for (const line of grown) console.error(`  ${line}`)
  console.error('')
  console.error('常用：--text-primary/--text-secondary/--text-tertiary · --bg-page/--bg-card/--bg-hover')
  console.error('      --border · --primary · --shadow-* · --bubble-user')
  process.exit(1)
}

const total = [...counts.values()].reduce((a, b) => a + b, 0)
console.log(`主题 token 契约通过（存量硬编码 ${total} 处，分布在 ${counts.size} 个文件）`)
