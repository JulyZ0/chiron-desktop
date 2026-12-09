#!/usr/bin/env node

import { spawnSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

export const GATEWAY_PACKAGE = './cmd/chiron'

export const GATEWAY_OUTPUT_DIR = 'assets/gateway'

export const GOOS_BY_PLATFORM = {
  win32: 'windows',
  darwin: 'darwin',
  linux: 'linux',
  freebsd: 'freebsd',
}

export function gatewayArtifactName(platform = process.platform) {
  return platform === 'win32' ? 'chiron.exe' : 'chiron'
}

export function gatewayOutputDir(root = defaultRepoRoot()) {
  return path.join(root, 'frontend-vue', ...GATEWAY_OUTPUT_DIR.split('/'))
}

export function planGatewayBuild(input = {}) {
  const platform = input.platform || process.platform
  const root = input.root || defaultRepoRoot()
  const goos = input.goos || GOOS_BY_PLATFORM[platform] || platform
  const goarch = input.goarch || 'amd64'
  const dir = gatewayOutputDir(root)
  const output = path.join(dir, gatewayArtifactName(platform))
  return {
    goBin: input.goBin || 'go',
    cwd: root,
    dir,
    output,
    goos,
    goarch,
    args: ['build', '-mod=mod', '-ldflags', '-s -w', '-o', output, GATEWAY_PACKAGE],
    env: { CGO_ENABLED: '0' },
  }
}

export function defaultRepoRoot() {
  const here = path.dirname(fileURLToPath(import.meta.url))
  return path.resolve(here, '..', '..')
}

export function inspectArtifact(output) {
  let stat
  try {
    stat = fs.statSync(output)
  } catch {
    return { ok: false, reason: `产物不存在：${output}` }
  }
  if (!stat.isFile()) return { ok: false, reason: `产物不是普通文件：${output}` }
  if (stat.size === 0) return { ok: false, reason: `产物是空文件：${output}` }
  return { ok: true, size: stat.size }
}

export function buildGateway(input = {}) {
  const plan = planGatewayBuild(input)
  fs.mkdirSync(plan.dir, { recursive: true })
  const result = spawnSync(plan.goBin, plan.args, {
    cwd: plan.cwd,
    stdio: 'inherit',
    env: { ...process.env, GOOS: plan.goos, GOARCH: plan.goarch, ...plan.env, ...(input.env || {}) },
  })

  if (result.error) {
    const hint =
      result.error.code === 'ENOENT'
        ? `找不到 \`${plan.goBin}\`。装 Go（${'https://go.dev/dl/'}），或用 GO_BIN 指到具体可执行文件；` +
          '不能跳过这一步 —— 跳过等于打一个没有业务入口的安装包。'
        : `调用 ${plan.goBin} 失败：${result.error.message}`
    throw new Error(hint)
  }
  if (result.status !== 0) {
    throw new Error(`go build 退出码 ${result.status}（GOOS=${plan.goos} GOARCH=${plan.goarch}）`)
  }

  const check = inspectArtifact(plan.output)
  if (!check.ok) throw new Error(check.reason)
  return { ...plan, size: check.size }
}

function main() {
  const goos = String(process.env.GOOS || '').trim()
  const goarch = String(process.env.GOARCH || '').trim()
  const built = buildGateway({
    goos: goos || undefined,
    goarch: goarch || undefined,
    goBin: String(process.env.GO_BIN || '').trim() || undefined,
  })
  const tag = goos ? `${built.goos}-${built.goarch}` : 'host'
  process.stderr.write(
    `网关已就位：${built.output}（${tag}，${(built.size / 1024 / 1024).toFixed(1)} MB）\n`,
  )
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    main()
  } catch (err) {
    process.stderr.write(`::error::${err.message}\n`)
    process.exitCode = 1
  }
}
