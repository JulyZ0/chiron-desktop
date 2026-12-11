import { describe, expect, it } from 'vitest'
import { canSendCredentials, classifyApiUrl, isLoopbackHostname } from '../apiUrlPolicy'

describe('isLoopbackHostname', () => {
  it('识别 loopback', () => {
    for (const host of ['localhost', '127.0.0.1', '127.8.9.10', '[::1]']) {
      expect(isLoopbackHostname(host)).toBe(true)
    }
  })

  it('公网与私网地址不是 loopback', () => {
    expect(isLoopbackHostname('example.com')).toBe(false)
    expect(isLoopbackHostname('10.0.0.1')).toBe(false)
  })
})

describe('classifyApiUrl', () => {
  it('拒绝空值、不可解析与非法 scheme', () => {
    expect(classifyApiUrl('')).toMatchObject({ ok: false, reason: 'empty' })
    expect(classifyApiUrl('not a url')).toMatchObject({ ok: false, reason: 'unparsable' })
    expect(classifyApiUrl('ftp://example.com')).toMatchObject({ ok: false, reason: 'scheme' })
  })

  it('拒绝 URL 内嵌凭据', () => {
    expect(classifyApiUrl('https://user:pass@example.com')).toMatchObject({
      ok: false,
      reason: 'credentials-in-url',
    })
  })

  it('http 默认只允许 loopback', () => {
    expect(classifyApiUrl('http://example.com')).toMatchObject({
      ok: false,
      reason: 'insecure-scheme',
    })
    expect(classifyApiUrl('http://127.0.0.1:8080')).toMatchObject({
      ok: true,
      isLoopback: true,
      url: 'http://127.0.0.1:8080',
    })
  })

  it('https 返回 origin', () => {
    expect(classifyApiUrl('https://api.example.com/v1/chat')).toEqual({
      ok: true,
      url: 'https://api.example.com',
      isLoopback: false,
    })
  })

  it('allowInsecure 放开非 loopback 的 http', () => {
    expect(classifyApiUrl('http://example.com:9000', { allowInsecure: true })).toMatchObject({
      ok: true,
      isLoopback: false,
    })
  })
})

describe('canSendCredentials', () => {
  it('https 与 loopback 允许携带凭据', () => {
    expect(canSendCredentials('https://example.com')).toEqual({ ok: true })
    expect(canSendCredentials('http://127.0.0.1:8080')).toEqual({ ok: true })
  })

  it('非 loopback 的 http 默认拒绝', () => {
    expect(canSendCredentials('http://example.com')).toMatchObject({
      ok: false,
      reason: 'plaintext-non-loopback',
    })
    expect(canSendCredentials('http://example.com', { allowInsecure: true })).toEqual({ ok: true })
  })
})
