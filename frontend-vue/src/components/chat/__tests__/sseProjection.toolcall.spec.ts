import { describe, expect, it } from 'vitest'
import type { ChatItem } from '../chat-types'
import { projectToolCall, projectToolResult } from '../sseProjection'

function calls(items: ChatItem[]) {
  return items.filter((it): it is Extract<ChatItem, { kind: 'tool_call' }> => it.kind === 'tool_call')
}

describe('projectToolCall / projectToolResult 的 id 一致性', () => {
  it('调用与结果用同一个 id 时，卡片收尾成 done', () => {
    const items: ChatItem[] = []
    projectToolCall(items, { tool_call_id: 'call_1', name: 'read_file', arguments: '{}' })
    projectToolResult(items, { tool_call_id: 'call_1', content: 'ok' })

    expect(calls(items)).toHaveLength(1)
    expect(calls(items)[0].status).toBe('done')
    expect(items.filter(it => it.kind === 'tool_result')).toHaveLength(1)
  })

  it('调用帧只给 id、结果帧只给 tool_call_id 也能对上', () => {
    const items: ChatItem[] = []
    projectToolCall(items, { id: 'abc', name: 'grep_files' })
    projectToolResult(items, { tool_call_id: 'abc', content: 'match' })

    expect(calls(items)[0].status).toBe('done')
    expect(calls(items)).toHaveLength(1)
  })

  it('重放/补发同一次调用不会插出两条（桌面端重连会重发）', () => {
    const items: ChatItem[] = []
    projectToolCall(items, { tool_call_id: 'dup', name: 'ls', arguments: '{}' })
    projectToolCall(items, { tool_call_id: 'dup', name: 'ls', arguments: '{"a":1}' })

    expect(calls(items)).toHaveLength(1)
    expect(calls(items)[0].arguments).toBe('{"a":1}')
  })

  it('结果帧没有 id 时认领最后一个 running 的调用（不再永久卡住）', () => {
    const items: ChatItem[] = []
    projectToolCall(items, { tool_call_id: 'a', name: 'ls' })
    projectToolCall(items, { tool_call_id: 'b', name: 'read_file' })
    projectToolResult(items, { content: 'done' })

    expect(calls(items)[1].status).toBe('done')
    expect(calls(items)[0].status).toBe('running')
  })

  it('两边都没有 id 时用自增序号，同毫秒也不撞', () => {
    const items: ChatItem[] = []
    projectToolCall(items, { name: 'ls' })
    projectToolCall(items, { name: 'ls' })
    const ids = calls(items).map(it => it.id)

    expect(new Set(ids).size).toBe(2)
    expect(ids.every(id => /^call_\d+$/.test(id))).toBe(true)
  })

  it('结果为空时不插结果卡，但调用仍收尾', () => {
    const items: ChatItem[] = []
    projectToolCall(items, { tool_call_id: 'x', name: 'ls' })
    projectToolResult(items, { tool_call_id: 'x' })

    expect(calls(items)[0].status).toBe('done')
    expect(items.filter(it => it.kind === 'tool_result')).toHaveLength(0)
  })
})
