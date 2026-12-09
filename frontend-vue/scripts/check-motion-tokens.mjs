#!/usr/bin/env node
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { stripComments } from './strip-comments.mjs'

const ROOT = fileURLToPath(new URL('..', import.meta.url))

const BASELINE = {}

const DURATION = /(\d+(?:\.\d+)?)(m?s)/g
const USES_TOKEN = /var\(--dur/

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
  for (const line of stripComments(readFileSync(file, 'utf8')).split('\n')) {
    if (!/transition:|animation:/.test(line) || USES_TOKEN.test(line)) continue
    const positive = [...line.matchAll(DURATION)].some(m => parseFloat(m[1]) > 0)
    if (positive) n++
  }
  if (n > 0) counts.set(relative(ROOT, file).split('\\').join('/'), n)
}

const grown = []
for (const [file, n] of counts) {
  const allowed = BASELINE[file] ?? 0
  if (n > allowed) grown.push(`${file}: ${n} 处硬编码动效时长（基线 ${allowed}）`)
}

for (const file of Object.keys(BASELINE)) {
  if (!counts.has(file)) console.log(`基线可下调（该文件已清零）：${file}`)
}

if (grown.length) {
  console.error('动效 token 契约失败 —— 请改用 src/style.css 的时长 token：')
  for (const line of grown) console.error(`  ${line}`)
  console.error('')
  console.error('--dur-fast: 100ms（颜色/边框 hover、tooltip）')
  console.error('--dur-normal: 200ms（popover、菜单、小入场）')
  console.error('--dur-slow: 350ms（抽屉、模态、面板滑动）')
  console.error('缓动：--ease-out / --ease-in-out')
  process.exit(1)
}

const total = [...counts.values()].reduce((a, b) => a + b, 0)
console.log(`动效 token 契约通过（存量硬编码 ${total} 处，分布在 ${counts.size} 个文件）`)
