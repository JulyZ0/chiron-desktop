#!/usr/bin/env node
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative } from 'node:path'
import { fileURLToPath } from 'node:url'
import { stripComments } from './strip-comments.mjs'

const ROOT = fileURLToPath(new URL('..', import.meta.url))

const BASELINE = {}

const RULES = [
  { re: /(^|[\s;{])margin-left\s*:/g, hint: 'margin-inline-start' },
  { re: /(^|[\s;{])margin-right\s*:/g, hint: 'margin-inline-end' },
  { re: /(^|[\s;{])padding-left\s*:/g, hint: 'padding-inline-start' },
  { re: /(^|[\s;{])padding-right\s*:/g, hint: 'padding-inline-end' },
  { re: /(^|[\s;{])border-left[a-z-]*\s*:/g, hint: 'border-inline-start' },
  { re: /(^|[\s;{])border-right[a-z-]*\s*:/g, hint: 'border-inline-end' },
  { re: /\btext-align\s*:\s*left\b/g, hint: 'text-align: start' },
  { re: /\btext-align\s*:\s*right\b/g, hint: 'text-align: end' },
]

const SKIP_DIRS = new Set(['__tests__', 'node_modules'])

function walk(dir, out = []) {
  for (const entry of readdirSync(dir)) {
    if (SKIP_DIRS.has(entry)) continue
    const full = join(dir, entry)
    if (statSync(full).isDirectory()) walk(full, out)
    else if (entry.endsWith('.vue') || entry.endsWith('.css')) out.push(full)
  }
  return out
}

const srcDir = join(ROOT, 'src')
const problems = []
const counts = new Map()

for (const file of walk(srcDir)) {
  const rel = relative(srcDir, file).replace(/\\/g, '/')
  const source = stripComments(readFileSync(file, 'utf8'))
  const lines = source.split('\n')

  lines.forEach((line, idx) => {
    for (const { re, hint } of RULES) {
      re.lastIndex = 0
      if (!re.test(line)) continue
      counts.set(rel, (counts.get(rel) || 0) + 1)
      problems.push({ rel, line: idx + 1, hint, text: line.trim() })
    }
  })
}

const offenders = []
for (const [rel, count] of counts) {
  const allowed = BASELINE[rel] ?? 0
  if (count > allowed) offenders.push({ rel, count, allowed })
}

if (offenders.length) {
  console.error('RTL 逻辑属性契约失败 —— 新增了方向性的物理属性：')
  for (const { rel, count, allowed } of offenders) {
    console.error(`\n  ${rel}：${count} 处（基线 ${allowed}）`)
    for (const p of problems.filter(p => p.rel === rel)) {
      console.error(`    L${p.line}  ${p.text.slice(0, 96)}`)
      console.error(`           → 用 ${p.hint}`)
    }
  }
  console.error(
    '\n物理属性（margin-left / padding-right / border-left / text-align: left|right）' +
    '不随 dir="rtl" 镜像。阿拉伯语界面会变成"文字 RTL、布局 LTR"的半翻转状态。',
  )
  console.error('改法要点：LTR 下逻辑属性与原写法计算值完全相同，零视觉回归。')
  process.exit(1)
}

const total = [...counts.values()].reduce((a, b) => a + b, 0)
const files = counts.size
console.log(
  total === 0
    ? 'RTL 逻辑属性契约通过（零物理属性：全仓已改用逻辑属性）'
    : `RTL 逻辑属性契约通过（存量 ${total} 处物理属性，分布在 ${files} 个文件）`,
)
