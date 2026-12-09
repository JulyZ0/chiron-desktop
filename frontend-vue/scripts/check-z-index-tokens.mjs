#!/usr/bin/env node
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { stripComments } from './strip-comments.mjs'

const ROOT = fileURLToPath(new URL('..', import.meta.url))

const BASELINE = {}

const BARE_Z_INDEX = /z-index:\s*-?\d+/g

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
  const rel = relative(ROOT, file).split('\\').join('/')
  const hits = stripComments(readFileSync(file, 'utf8')).match(BARE_Z_INDEX)
  if (hits) counts.set(rel, hits.length)
}

const grown = []
for (const [file, n] of counts) {
  const allowed = BASELINE[file] ?? 0
  if (n > allowed) grown.push(`${file}: ${n} 处裸 z-index（基线 ${allowed}）`)
}

const shrinkable = Object.keys(BASELINE).filter(file => !counts.has(file))

for (const file of shrinkable) {
  console.log(`基线可下调（该文件已无裸 z-index）：${file}`)
}

if (grown.length) {
  console.error('z-index token 契约失败 —— 新增浮层请用 src/style.css 的 var(--z-*)：')
  for (const line of grown) console.error(`  ${line}`)
  console.error('')
  console.error('可用 token：--z-content / --z-local / --z-sticky / --z-dropdown / --z-dock')
  console.error('           --z-drawer / --z-overlay / --z-modal / --z-page-bar')
  console.error('           --z-page-overlay / --z-page-panel / --z-palette / --z-viewer / --z-progress')
  process.exit(1)
}

const total = [...counts.values()].reduce((a, b) => a + b, 0)
console.log(`z-index token 契约通过（存量裸数字 ${total} 处，分布在 ${counts.size} 个文件）`)
