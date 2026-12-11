import { describe, expect, it } from 'vitest'
import { REDACTED, redactText, redactUnknown, summarizeApiError } from '../redact'

describe('redactText', () => {
  it('打码常见 API key', () => {
    expect(redactText('key=sk-abcdefghijklmnopqrstuvwxyz')).toContain('[REDACTED:openai_key]')
    expect(redactText('token=ghp_abcdefghijklmnopqrstuvwxyz')).toContain('[REDACTED:github_token]')
  })

  it('打码 Bearer 与 JWT', () => {
    expect(redactText('Authorization: Bearer abcdefghijklmnopqrstuvwxyz')).toContain(
      '[REDACTED:bearer_token]',
    )
    expect(
      redactText('eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijk'),
    ).toContain('[REDACTED:jwt]')
  })

  it('打码 JSON 密码字段与 URL 内嵌凭据', () => {
    expect(redactText('{"password":"hunter2hunter2"}')).toContain('[REDACTED:json_secret_field]')
    expect(redactText('https://user:pass@example.com')).toContain('[REDACTED:url_credentials]')
  })

  it('普通文本保持不变，空值归一为空串', () => {
    expect(redactText('hello world')).toBe('hello world')
    expect(redactText(null)).toBe('')
    expect(redactText(42)).toBe('42')
  })
})

describe('redactUnknown', () => {
  it('敏感 header 整体替换', () => {
    expect(redactUnknown({ headers: { Authorization: 'Bearer x', 'X-Api-Key': 'k' } })).toEqual({
      headers: { Authorization: REDACTED, 'X-Api-Key': REDACTED },
    })
  })

  it('保留普通字段并递归打码字符串', () => {
    expect(
      redactUnknown({ message: 'sk-abcdefghijklmnopqrstuvwxyz', count: 2, ok: true }),
    ).toEqual({ message: '[REDACTED:openai_key]', count: 2, ok: true })
  })

  it('超过深度上限时返回 REDACTED', () => {
    let value: unknown = 'sk-abcdefghijklmnopqrstuvwxyz'
    for (let i = 0; i < 8; i++) value = { nested: value }
    expect(JSON.stringify(redactUnknown(value))).toContain(REDACTED)
  })
})

describe('summarizeApiError', () => {
  it('提取状态码、错误码、请求 ID 并打码消息', () => {
    const summary = summarizeApiError({
      response: { status: 401, headers: { 'x-request-id': 'req-1' } },
      code: 'ERR_BAD_REQUEST',
      message: 'bad sk-abcdefghijklmnopqrstuvwxyz',
    })
    expect(summary).toEqual({
      status: 401,
      code: 'ERR_BAD_REQUEST',
      requestId: 'req-1',
      message: 'bad [REDACTED:openai_key]',
    })
  })

  it('缺字段时给出零值', () => {
    expect(summarizeApiError(undefined)).toEqual({
      status: 0,
      code: '',
      requestId: '',
      message: '',
    })
  })
})
