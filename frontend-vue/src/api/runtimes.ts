// 影子模式运行时管理的 API 层。
//
// 对应后端 internal/api/runtimes.go：
//   GET    /v1/runtimes                    列出「已安装 + 清单里可安装」的全部运行时
//   GET    /v1/runtimes/disk               磁盘占用
//   POST   /v1/runtimes/{kind}/{version}/install
//   POST   /v1/runtimes/{kind}/{version}/verify
//   DELETE /v1/runtimes/{kind}/{version}[?force=1]
//
// 「影子模式」的含义：运行时装在应用私有目录（<userData>/local/runtimes/...），
// 不写系统 PATH、不改注册表、不碰机器上已有的 Python/Node/JDK。每个工作区再有
// 自己的 env 目录，所以 A 项目的依赖不会影响 B 项目，更不会影响本机环境。

import api from './index'

export type RuntimeKind = 'python' | 'node' | 'jdk' | 'uv'

export interface RuntimeEntry {
  kind: RuntimeKind
  version: string
  platform?: string
  installed: boolean
  /** 状态机的当前状态，如 ready / installing / broken */
  state?: string
  /** 状态说明（为什么是 broken 之类） */
  reason?: string
  size_bytes?: number
  /** 有多少个工作区 env 引用它 */
  refs?: number
  last_used_at?: string
  /** 被策略层禁止安装 */
  blocked?: boolean
  block_reason?: string
}

export interface RuntimeListResponse {
  count: number
  entries: RuntimeEntry[]
}

export interface RuntimeDiskEntry {
  kind: RuntimeKind
  version: string
  bytes: number
  refs: number
}

export async function listRuntimes(): Promise<RuntimeListResponse> {
  const { data } = await api.get('/v1/runtimes')
  return data?.data ?? data ?? { count: 0, entries: [] }
}

export async function getRuntimeDiskUsage(): Promise<RuntimeDiskEntry[]> {
  const { data } = await api.get('/v1/runtimes/disk')
  const payload = data?.data ?? data
  return payload?.entries ?? payload ?? []
}

export async function installRuntime(kind: RuntimeKind, version: string): Promise<void> {
  await api.post(`/v1/runtimes/${kind}/${encodeURIComponent(version)}/install`)
}

export async function verifyRuntime(kind: RuntimeKind, version: string): Promise<void> {
  await api.post(`/v1/runtimes/${kind}/${encodeURIComponent(version)}/verify`)
}

export async function removeRuntime(
  kind: RuntimeKind,
  version: string,
  force = false,
): Promise<void> {
  await api.delete(`/v1/runtimes/${kind}/${encodeURIComponent(version)}`, {
    params: force ? { force: 1 } : undefined,
  })
}
