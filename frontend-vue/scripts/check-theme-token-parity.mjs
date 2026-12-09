#!/usr/bin/env node

import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { join } from 'node:path'

const ROOT = fileURLToPath(new URL('..', import.meta.url))
const CSS = join(ROOT, 'src', 'style.css')
const THEME_TS = join(ROOT, 'src', 'stores', 'theme.ts')

function balanced(text, openIndex) {
  let depth = 0
  for (let i = openIndex; i < text.length; i++) {
    if (text[i] === '{') depth++
    else if (text[i] === '}') {
      depth--
      if (depth === 0) return text.slice(openIndex + 1, i)
    }
  }
  return ''
}

function stripCssComments(s) {
  return s.replace(/\/\*[\s\S]*?\*\//g, '')
}

function stripTsComments(s) {
  return s.replace(/\/\*[\s\S]*?\*\//g, '').replace(/^\s*\/\/.*$/gm, '')
}

const problems = []

const css = stripCssComments(readFileSync(CSS, 'utf8'))
const cssBlocks = new Map()
const blockRe = /\[data-theme=['"]([a-z]+-(?:light|dark))['"]\]\s*\{/g
for (const m of css.matchAll(blockRe)) {
  const open = m.index + m[0].length - 1
  const names = new Set([...balanced(css, open).matchAll(/(--[a-zA-Z0-9-]+)\s*:/g)].map(x => x[1]))
  cssBlocks.set(m[1], names)
}

if (cssBlocks.size === 0) {
  problems.push('[X] 守卫自身失效：style.css 里没找到任何 [data-theme=...] 块（判据已与写法脱节？）')
} else {
  const [baseName, base] = [...cssBlocks.entries()][0]
  for (const [name, names] of cssBlocks) {
    const missing = [...base].filter(n => !names.has(n)).sort()
    const extra = [...names].filter(n => !base.has(n)).sort()
    if (missing.length || extra.length) {
      problems.push(
        `[X] style.css：${name} 与 ${baseName} 的 token 名不一致` +
        `（缺 ${missing.slice(0, 8).join(', ') || '无'} · 多 ${extra.slice(0, 8).join(', ') || '无'}）`
      )
    }
  }
}

const ts = stripTsComments(readFileSync(THEME_TS, 'utf8'))
const tsObjects = []
const objRe = /(?:lightTokens|darkTokens)\s*:\s*\{/g
for (const m of ts.matchAll(objRe)) {
  const open = m.index + m[0].length - 1
  const keys = new Set(
    [...balanced(ts, open).matchAll(/^\s*([A-Za-z_][A-Za-z0-9_]*)\s*:/gm)].map(x => x[1])
  )
  tsObjects.push(keys)
}

if (tsObjects.length === 0) {
  problems.push('[X] 守卫自身失效：stores/theme.ts 里没找到任何 *Tokens 对象（判据已与写法脱节？）')
} else {
  const base = tsObjects[0]
  tsObjects.forEach((keys, idx) => {
    const missing = [...base].filter(k => !keys.has(k)).sort()
    const extra = [...keys].filter(k => !base.has(k)).sort()
    if (missing.length || extra.length) {
      problems.push(
        `[X] stores/theme.ts：第 ${idx + 1} 个 *Tokens 与第 1 个的键不一致` +
        `（缺 ${missing.slice(0, 8).join(', ') || '无'} · 多 ${extra.slice(0, 8).join(', ') || '无'}）`
      )
    }
  })
}

if (problems.length) {
  console.error(`主题 token 一致性检查失败：${problems.length} 处`)
  for (const p of problems) console.error(`  ${p}`)
  console.error('\n修法：把缺的 token/键补齐到**同一套**里（8 个主题块 / 8 个 token 对象必须齐整）')
  process.exit(1)
}

const n = [...cssBlocks.values()][0]?.size ?? 0
const k = tsObjects[0]?.size ?? 0
console.log(
  `主题 token 一致性通过：style.css ${cssBlocks.size} 个主题块各 ${n} 个 token（名集合一致）· ` +
  `stores/theme.ts ${tsObjects.length} 个 token 对象各 ${k} 个键（键集合一致）`
)
