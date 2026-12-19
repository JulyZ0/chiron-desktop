#!/usr/bin/env node
// 发布流水线用：把 tag 版本写进 frontend-vue/package.json，并打印规范化后的版本号。
//
// 为什么需要它：
//   版本号的**唯一事实来源是 git tag**。package.json 里那份是给人看/给工具读的元数据，
//   不该手工维护（历史上它停在 0.261129.09，和任何一次发布都对不上）。
//   发布时由 CI 从 tag 推导并注入，构建产物与 tag 永远一致。
//
// 为什么在 CI 里注入却不影响二进制版本：
//   这一步会改动被跟踪文件，工作区随即变"脏"，`git describe` 会带 -dirty。
//   所以流水线同时导出 `CHIRON_VERSION`（本脚本打印的值），
//   `cmd/chiron-check version` 优先读它（见 buildVersion）。
//
// 用法：
//   node scripts/set-package-version.mjs v0.2.0          # 写入并打印 0.2.0
//   node scripts/set-package-version.mjs V0.261214.03    # 报错：不符合 semver（前导零）
//   node scripts/set-package-version.mjs --check 0.2.0   # 只校验，不写文件
import { readFileSync, writeFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import path from 'node:path'

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const packagePath = path.join(repoRoot, 'frontend-vue', 'package.json')

// 严格 semver（npm 规则：数字段不允许前导零）。
const SEMVER = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$/

function fail(message) {
  console.error(`set-package-version: ${message}`)
  process.exit(1)
}

const args = process.argv.slice(2)
const checkOnly = args[0] === '--check'
const raw = (checkOnly ? args[1] : args[0] ?? '').trim()
if (!raw) {
  fail('缺少版本号。用法：node scripts/set-package-version.mjs v0.2.0')
}

// tag 常见写法带 v/V 前缀；package.json 里不能带。
const version = raw.replace(/^[vV]/, '')

if (!SEMVER.test(version)) {
  fail(
    `"${raw}" 不是合法的语义化版本（package.json 必须写 ${'`'}X.Y.Z${'`'}）。\n` +
      '  数字段不能有前导零：`V0.261214.03` 这种日期式 tag 请改用 `v0.2.0`；\n' +
      '  预发布版本可以写 `v0.2.0-rc.1`。',
  )
}

const original = readFileSync(packagePath, 'utf8')
const parsed = JSON.parse(original)
const previous = parsed.version

if (checkOnly) {
  console.log(`${previous} -> ${version}（仅校验，未写文件）`)
  process.exit(0)
}

parsed.version = version
// 保留原本的 2 空格缩进与结尾换行：package.json 的格式不该被版本注入改掉。
writeFileSync(packagePath, `${JSON.stringify(parsed, null, 2)}\n`, 'utf8')
console.log(version)
