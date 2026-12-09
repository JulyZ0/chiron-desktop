#!/usr/bin/env node
import { readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { stripComments } from './strip-comments.mjs'

const ROOT = fileURLToPath(new URL('..', import.meta.url))
const BASELINE_PATH = join(ROOT, 'scripts/font-size-baseline.json')

const RAW_PX = /(?<![\w-])font-size\s*:\s*\d+(?:\.\d+)?px\b/g

function walk(dir) {
  const out = []
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) out.push(...walk(full))
    else if (/\.(vue|css)$/.test(entry)) out.push(full)
  }
  return out
}

function scan() {
  const counts = {}
  for (const file of walk(join(ROOT, 'src'))) {
    const rel = relative(ROOT, file).replaceAll('\\', '/')
    const source = stripComments(readFileSync(file, 'utf8'))
    const n = (source.match(RAW_PX) ?? []).length
    if (n > 0) counts[rel] = n
  }
  return counts
}

const current = scan()
const write = process.argv.includes('--write')

if (write) {
  const sorted = Object.fromEntries(Object.entries(current).sort(([a], [b]) => a.localeCompare(b)))
  writeFileSync(BASELINE_PATH, `${JSON.stringify(sorted, null, 2)}\n`)
  const total = Object.values(sorted).reduce((a, b) => a + b, 0)
  console.log(`字号棘轮基线已写入：${Object.keys(sorted).length} 个文件 / ${total} 处裸 px`)
  process.exit(0)
}

let baseline
try {
  baseline = JSON.parse(readFileSync(BASELINE_PATH, 'utf8'))
} catch {
  console.error('字号棘轮基线缺失或损坏：scripts/font-size-baseline.json')
  process.exit(1)
}

const failures = []
for (const [file, n] of Object.entries(current)) {
  const allowed = baseline[file] ?? 0
  if (n > allowed) {
    failures.push(`${file}: ${n} 处裸 px 字号（基线 ${allowed}）`)
  }
}

const totalCurrent = Object.values(current).reduce((a, b) => a + b, 0)
const totalBaseline = Object.values(baseline).reduce((a, b) => a + b, 0)

if (failures.length) {
  console.error('字号棘轮失败：新增或上调了裸 px font-size')
  for (const line of failures) console.error(`  - ${line}`)
  console.error('改用 src/style.css 的字号 token（--fs-xs … --fs-display）；')
  console.error('确实无法迁移的先写进 baseline 并说明原因（只允许下调）。')
  process.exit(1)
}

console.log(
  `字号棘轮通过：裸 px ${totalCurrent} 处（基线 ${totalBaseline}）/ ${Object.keys(current).length} 个文件`,
)
if (totalCurrent < totalBaseline) {
  console.log('  基线可以下调：node scripts/check-font-size-ratchet.mjs --write')
}
