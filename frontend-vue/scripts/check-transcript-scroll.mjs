#!/usr/bin/env node

import { readdirSync, readFileSync, statSync } from 'node:fs'
import { join, relative, posix } from 'node:path'

const ROOT = new URL('..', import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, '$1')
const SRC = join(ROOT, 'src')

const SANCTIONED = {
  'components/chat/transcriptViewport.ts': '契约 §1.1 的唯一写者',
}

const NOT_TRANSCRIPT = {
  'components/AgentCollabPanel.vue': 'Agent 协作日志自己的 logContainer',
  'components/chat/ReasoningBlock.vue': '思考块自己的滚动框',
  'composables/useVirtualList.ts': '通用虚拟列表（非消息列表）',
  'views/ChatView.vue':
    '统一任务模式的 .unified-list（**第二条渲染路径**，不经 transcriptViewport；' +
    '属已知问题，修法是把该模式也复用 MessageList）',
}

const EXEMPT = {
  '__tests__': '测试文件',
}

const ASSIGN = /\.scrollTop\s*=(?!=)/

function walk(dir) {
  const out = []
  for (const name of readdirSync(dir)) {
    const full = join(dir, name)
    if (statSync(full).isDirectory()) out.push(...walk(full))
    else if (/\.(ts|vue|mts)$/.test(name)) out.push(full)
  }
  return out
}

function stripComments(text) {
  return text.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^:])\/\/[^\n]*/g, '$1')
}

const findings = []
for (const file of walk(SRC)) {
  const rel = posix.join(...relative(SRC, file).split(/[\\/]/))
  const code = stripComments(readFileSync(file, 'utf8'))
  if (!ASSIGN.test(code)) continue
  findings.push(rel)
}

const classified = { ...SANCTIONED, ...NOT_TRANSCRIPT }
const isExempt = rel => Object.keys(EXEMPT).some(k => rel.includes(k))
const unclassified = findings.filter(rel => !(rel in classified) && !isExempt(rel))

if (unclassified.length) {
  console.error('FAIL: 以下文件直接写 scrollTop，但未归类（契约 §1.1：别处直写一律视为缺陷）：')
  for (const rel of unclassified) console.error('  ' + rel)
  console.error(
    '\n要么改成经 transcriptViewport 提交"意图"，要么在 scripts/check-transcript-scroll.mjs ' +
      '的 NOT_TRANSCRIPT 里写明"写的是哪个别的容器"。'
  )
  process.exit(1)
}

const stale = Object.keys(classified).filter(rel => !findings.includes(rel))
if (stale.length) {
  console.error('FAIL: 下列文件已归类但已不再写 scrollTop，请清理清单：' + stale.join(', '))
  process.exit(1)
}

console.log(
  `transcript 单写者守卫通过（${findings.length} 处 scrollTop 赋值，全部已归类：` +
    `单写者 ${Object.keys(SANCTIONED).length} · 非 transcript ${Object.keys(NOT_TRANSCRIPT).length}）`
)
