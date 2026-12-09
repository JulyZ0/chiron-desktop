import { api, updateConversation } from '../../api'
import { t } from '../../i18n'

import { branchConversation } from './api'
import type { BranchRequest, SessionMapNode } from './types'

export function followupContent(text: string): string {
  return t('chat.sessionmap.followup', { text })
}

export interface MapActionDeps {
  buildLlmConfig?: () => Record<string, unknown>
}

export interface CreatedSession {
  id: string
  title: string
}

function llmConfigWith(deps: MapActionDeps, extra: Record<string, unknown> = {}): Record<string, unknown> {
  const base = deps.buildLlmConfig?.() ?? {}
  return { ...base, ...extra }
}

export async function createSession(
  title: string,
  deps: MapActionDeps = {},
  defaultTitle = '',
): Promise<CreatedSession> {
  const name = title.trim() || defaultTitle || t('chat.sessionmap.newSession')
  const { data } = await api.post('/v1/conversations', {
    title: name,
    llm_config: llmConfigWith(deps),
  })
  const payload = (data?.data ?? data) as { id?: string; title?: string } | null
  if (!payload?.id) {
    throw new Error(t('errors.failed_to_create_session'))
  }
  return { id: payload.id, title: payload.title || name }
}

export async function sendMessage(
  sessionId: string,
  text: string,
  options: { followup?: boolean; deps?: MapActionDeps } = {},
): Promise<void> {
  const { followup = false, deps = {} } = options
  const content = followup ? followupContent(text) : text
  await api.post('/submit', {
    content,
    session_id: sessionId,
    llm_config: llmConfigWith(deps, { client_msg_id: crypto.randomUUID() }),
  })
}

export type ForkTier = 'full' | 'condensed' | 'custom'

export type ForkMode = 'full' | 'condensed'

export interface ForkOptions {
  tier: ForkTier
  fromIndex: number
  mode?: ForkMode
}

export interface ForkOutcome extends CreatedSession {
  copied: number
  condensing: boolean
  mode: 'truncate' | 'condense'
}

export function buildForkRequest(options: ForkOptions): BranchRequest {
  const { tier, fromIndex, mode } = options
  if (!Number.isInteger(fromIndex) || fromIndex <= 0) {
    throw new Error(t('chat.sessionmap.invalidForkPoint'))
  }
  if (tier === 'full') {
    return { from_index: fromIndex, mode: 'truncate' }
  }
  if (tier === 'condensed') {
    return { from_index: fromIndex, mode: 'condense', keep_tail: 0 }
  }
  const useCondense = mode !== 'full'
  return useCondense
    ? { from_index: fromIndex, mode: 'condense' }
    : { from_index: fromIndex, mode: 'truncate' }
}

export async function forkSession(
  sessionId: string,
  options: ForkOptions,
  title: string,
): Promise<ForkOutcome> {
  const request = buildForkRequest(options)
  const result = await branchConversation(sessionId, { ...request, title })
  if (!result?.session_id) {
    throw new Error(t('errors.fork_failed'))
  }
  return {
    id: result.session_id,
    title,
    copied: typeof result.copied === 'number' ? result.copied : request.from_index,
    condensing: !!result.condensed && result.branch_state === 'pending',
    mode: request.mode,
  }
}

export async function updateSessionMeta(
  sessionId: string,
  patch: { title?: string; tag?: string; alias?: string },
): Promise<void> {
  await updateConversation(sessionId, patch)
}

export function newNodeId(): string {
  return `n-${crypto.randomUUID()}`
}

const NODE_OFFSET_X = 260
const NODE_OFFSET_Y = 0

export interface NewNodeInput {
  sessionId: string
  title?: string
  parentNodeId?: string
  branchFromSeq?: number
}

export function appendNode(nodes: readonly SessionMapNode[], input: NewNodeInput): SessionMapNode[] {
  const parent = input.parentNodeId ? nodes.find(n => n.id === input.parentNodeId) : undefined
  const node: SessionMapNode = {
    id: newNodeId(),
    session_id: input.sessionId,
    ...(input.parentNodeId ? { parent_node_id: input.parentNodeId, edge_kind: 'branch' } : {}),
    x: parent ? parent.x + NODE_OFFSET_X : 80,
    y: parent ? parent.y + NODE_OFFSET_Y : 80,
    ...(input.title ? { title: input.title } : {}),
    ...(input.branchFromSeq && input.branchFromSeq > 0 ? { branch_from_seq: input.branchFromSeq } : {}),
  }
  return [...nodes, node]
}

export function removeNode(nodes: readonly SessionMapNode[], nodeId: string): SessionMapNode[] {
  const doomed = new Set([nodeId])
  let grew = true
  while (grew) {
    grew = false
    for (const node of nodes) {
      const parent = node.parent_node_id
      if (parent && doomed.has(parent) && !doomed.has(node.id)) {
        doomed.add(node.id)
        grew = true
      }
    }
  }
  return nodes.filter(n => !doomed.has(n.id))
}

export function moveNode(
  nodes: readonly SessionMapNode[],
  nodeId: string,
  position: { x: number; y: number },
): SessionMapNode[] {
  return nodes.map(n => (n.id === nodeId ? { ...n, x: Math.round(position.x), y: Math.round(position.y) } : n))
}

export function toggleNodeCollapsed(nodes: readonly SessionMapNode[], nodeId: string): SessionMapNode[] {
  return nodes.map(n => (n.id === nodeId ? { ...n, collapsed: !n.collapsed } : n))
}
