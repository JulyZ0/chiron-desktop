#!/usr/bin/env node
import { readFileSync, existsSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { join } from 'node:path'

const ROOT = fileURLToPath(new URL('..', import.meta.url))
const NVMRC = join(ROOT, '.nvmrc')

function majorOf(version) {
  const match = /^v?(\d+)/.exec(version.trim())
  return match ? Number(match[1]) : null
}

const expected = existsSync(NVMRC) ? majorOf(readFileSync(NVMRC, 'utf8')) : null
const actual = majorOf(process.versions.node)

if (expected === null) {
  console.log('node 版本检查跳过：缺少 .nvmrc（无法确定 CI 使用的版本）')
  process.exit(0)
}

if (actual !== expected) {
  console.warn(
    `⚠️  node 版本与 CI 不一致：本地 ${process.versions.node}（主版本 ${actual}），` +
      `CI 与 .nvmrc 是 ${expected}。\n` +
      '   `node:test` 的超时/unref 语义在主版本间有差异（见 electron/__tests__/runtime-install.test.cjs 的说明），' +
      '本地绿不代表 CI 绿。\n' +
      `   切到 CI 版本：fnm use（读 .nvmrc）或 nvm use ${expected}`,
  )
  process.exit(0)
}

console.log(`node 版本检查通过：${process.versions.node} 与 .nvmrc 一致`)
