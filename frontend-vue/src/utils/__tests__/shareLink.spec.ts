import { describe, expect, it } from 'vitest'

import {
  isUsableHttpUrl,
  resolveShareUrl,
  safeShareUrl,
  ShareLinkUnavailableError,
} from '../shareLink'

const TOKEN = '15aumplina0buvsa'

describe('shareLink resolveShareUrl', () => {
  it('用服务端给的对外地址', () => {
    expect(resolveShareUrl('https://chat.example.com/s/abc', 'http://127.0.0.1:8080', 'abc'))
      .toBe('https://chat.example.com/s/abc')
  })

  it('服务端给了 http://local（进程内桥的假 authority）时不复制它，回落到页面 origin', () => {
    expect(resolveShareUrl(`http://local/s/${TOKEN}`, 'https://chat.example.com', TOKEN))
      .toBe(`https://chat.example.com/s/${TOKEN}`)
  })

  it('桌面 WebView 里两端都不可用时报 not-configured（而不是给出打不开的链接）', () => {
    expect(() => resolveShareUrl(`http://local/s/${TOKEN}`, 'http://wails.localhost', TOKEN))
      .toThrow(ShareLinkUnavailableError)
    expect(safeShareUrl(`http://local/s/${TOKEN}`, 'http://wails.localhost', TOKEN)).toBe('')
  })

  it('本机回环地址是真实可用地址（桌面版分享页就是这样打开的）', () => {
    expect(resolveShareUrl(`http://127.0.0.1:52341/s/${TOKEN}`, 'http://wails.localhost', TOKEN))
      .toBe(`http://127.0.0.1:52341/s/${TOKEN}`)
  })

  it('服务端没给地址时用页面 origin，并规范化末尾斜杠', () => {
    expect(resolveShareUrl('', 'https://chat.example.com/', TOKEN))
      .toBe(`https://chat.example.com/s/${TOKEN}`)
    expect(resolveShareUrl(undefined, 'https://chat.example.com', TOKEN))
      .toBe(`https://chat.example.com/s/${TOKEN}`)
  })

  it('相对地址仍按 not-absolute 报错', () => {
    expect(() => resolveShareUrl('/s/abc', 'https://chat.example.com', 'abc'))
      .toThrow(ShareLinkUnavailableError)
  })
})

describe('shareLink isUsableHttpUrl', () => {
  it('拒绝单段裸主机名与 WebView 伪主机', () => {
    expect(isUsableHttpUrl('http://local/s/x')).toBe(false)
    expect(isUsableHttpUrl('http://wails/s/x')).toBe(false)
    expect(isUsableHttpUrl('http://wails.localhost/s/x')).toBe(false)
    expect(isUsableHttpUrl('http://intranet/s/x')).toBe(false)
  })

  it('接受域名、IP、localhost、IPv6', () => {
    expect(isUsableHttpUrl('https://chat.example.com/s/x')).toBe(true)
    expect(isUsableHttpUrl('http://127.0.0.1:8080/s/x')).toBe(true)
    expect(isUsableHttpUrl('http://localhost:8080/s/x')).toBe(true)
    expect(isUsableHttpUrl('http://[::1]:8080/s/x')).toBe(true)
    expect(isUsableHttpUrl('file:///s/x')).toBe(false)
  })
})
