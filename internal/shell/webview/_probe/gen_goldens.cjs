// 用真实 .cjs 生成 Go 侧的对拍基准（testdata/goldens.json）。
//
//	node internal/shell/webview/_probe/gen_goldens.cjs
//
// 输出被 view_test.go / highlight_test.go / browser_test.go 读取：Go 实现必须与这些
// 期望值逐字节一致，否则「等价」只是口头声明。
'use strict'

const fs = require('node:fs')
const path = require('node:path')

const root = path.resolve(__dirname, '..', '..', '..', '..')
const electron = path.join(root, 'frontend-vue', 'electron')

const bv = require(path.join(electron, 'browser-view.cjs'))
const bh = require(path.join(electron, 'browser-highlight.cjs'))
const db = require(path.join(electron, 'device-browser.cjs'))
const cdp = require(path.join(electron, 'browser-cdp.cjs'))

const urls = [
  '',
  '   ',
  'about:blank',
  'about:blank#x',
  'http://example.com',
  'https://example.com/a?b=c',
  'HTTP://Example.COM',
  'file:///C:/x.html',
  'javascript:alert(1)',
  'data:text/html,x',
  'ftp://x',
  '//example.com',
  'example.com',
  'http://',
  'chrome://settings',
  '  https://example.com  ',
]

const bounds = [
  { rect: { x: 0, y: 0, width: 100, height: 50 }, options: {} },
  { rect: { x: 10, y: 20, width: 300, height: 200 }, options: { zoomFactor: 1, scaleFactor: 1 } },
  { rect: { x: 10, y: 20, width: 300, height: 200 }, options: { zoomFactor: 1.5, scaleFactor: 2 } },
  { rect: { x: -5.4, y: 7.5, width: 0.2, height: -3 }, options: { scaleFactor: 1.5 } },
  { rect: { x: 'abc', y: null, width: undefined, height: NaN }, options: {} },
  { rect: null, options: { zoomFactor: 0, scaleFactor: -1 } },
  { rect: { x: 1.5, y: 2.5, width: 3.5, height: 4.5 }, options: { zoomFactor: 2, scaleFactor: 1 } },
]

const states = [
  { visible: true, minimized: false, bounds: { width: 10, height: 10 } },
  { visible: false, minimized: false, bounds: { width: 10, height: 10 } },
  { visible: true, minimized: true, bounds: { width: 10, height: 10 } },
  { visible: true, minimized: false, bounds: { width: 0, height: 10 } },
  { visible: true, minimized: false, bounds: null },
  { visible: true, minimized: false },
  { visible: true, minimized: false, bounds: {} },
]

const ports = [0, -1, 1, 8080, 65535, 65536, 1.5, '9222', null, NaN]

const pickCases = [
  { pages: [], url: '' },
  { pages: ['https://a'], url: '' },
  { pages: ['https://a', 'https://b'], url: '' },
  { pages: ['https://a', 'https://b'], url: 'https://b' },
  { pages: ['https://a', 'https://b'], url: 'https://c' },
  { pages: ['https://a', 'https://b'], url: '', matchIndex: 1 },
  { pages: [null, 'https://a'], url: '' },
  { pages: ['https://a', 'https://b'], url: '', matchIndex: 0, matchUrl: 'https://b' },
]

const networkCases = []
for (const url of [
  '',
  '   ',
  'data:text/html,x',
  'blob:https://x/y',
  'about:blank',
  'file:///c:/x',
  'ftp://x',
  'not a url',
  'http://localhost:3000/x',
  'http://127.0.0.1:8080',
  'http://127.1.2.3:9',
  'http://10.0.0.5',
  'http://192.168.1.1',
  'http://169.254.169.254/latest',
  'http://172.16.0.1',
  'http://172.31.255.255',
  'http://172.32.0.1',
  'http://172.15.0.1',
  'http://[::1]:80',
  'http://0.0.0.0:1',
  'https://example.com',
]) {
  for (const policy of ['inherit', 'offline', '', 'OFFLINE']) {
    networkCases.push({ url, policy, allowed: bv.shouldAllowNetworkRequest(url, policy) })
  }
}

const highlightInputs = [
  {},
  { selector: '#a', label: '点击', action: 'click', seq: 3 },
  { selector: 'text=登录', action: 'type', seq: 0 },
  { selector: 'div > span', label: 'a"b\\c', action: 'click', seq: 2.9 },
  { selector: '<img src=x>', label: '', action: 'navigate', seq: -1 },
  { selector: 'a'.repeat(30), label: 'l'.repeat(10), action: 'x', seq: 'abc' },
]

const validateCases = [
  { body: null, token: 't' },
  { body: { token: 't', action: 'click' }, token: 't' },
  { body: { token: 'x', action: 'click' }, token: 't' },
  { body: { token: 't', action: '   ' }, token: 't' },
  { body: { token: 't', action: 'click' }, token: '' },
  { body: { token: 't', action: 'click', selector: 's'.repeat(2100), label: 'l'.repeat(250), seq: 5.9 }, token: 't' },
  { body: { token: 't', action: 'click', seq: 0 }, token: 't' },
  { body: { token: 't', action: 'click', seq: -3 }, token: 't' },
  { body: { token: 't', action: 'click', seq: 'abc' }, token: 't' },
  { body: [], token: 't' },
  { body: 'just-a-string', token: 't' },
]

const synthesize = (raw) => {
  if (raw === null) return null
  if (typeof raw === 'string') return { token: raw }
  return raw
}

// JSON 数组 / 裸字符串也要覆盖：.cjs 的 typeof 判定与 Go 的解码路径不同。
const parseForGolden = (raw) => {
  if (raw === null) return null
  return raw
}

const goldens = {
  generator: '_probe/gen_goldens.cjs（node 直接跑 frontend-vue/electron/*.cjs）',
  isAllowedNavigationUrl: urls.map(url => ({ url, expected: bv.isAllowedNavigationUrl(url) })),
  toViewBounds: bounds.map(item => ({
    rect: item.rect,
    options: item.options,
    expected: bv.toViewBounds(item.rect, item.options || {}),
  })),
  shouldShowView: states.map(state => ({ state, expected: bv.shouldShowView(state) })),
  cdpEndpoint: ports.map(port => ({ port, expected: bv.cdpEndpoint(port) })),
  pickViewPage: pickCases.map(item => {
    const pages = item.pages.map(url => (url ? { url } : null))
    const options = { url: item.url }
    if (item.matchIndex !== undefined) {
      options.matches = page => page.url === (item.matchUrl || item.pages[item.matchIndex])
    }
    const hit = bv.pickViewPage(pages, options)
    return {
      urls: item.pages,
      url: item.url,
      matchUrl: item.matchUrl || (item.matchIndex !== undefined ? item.pages[item.matchIndex] : null),
      expectedIndex: hit ? item.pages.indexOf(hit.url) : -1,
    }
  }),
  shouldAllowNetworkRequest: networkCases,
  buildHighlightScript: highlightInputs.map(input => ({
    input,
    script: bh.buildHighlightScript(input),
  })),
  buildClearScript: bh.buildClearScript(),
  validateHighlightRequest: validateCases.map(item => {
    const result = bh.validateHighlightRequest(parseForGolden(item.body), item.token)
    return { body: item.body, token: item.token, result }
  }),
  parseActivePort: ['', '   ', '9222\n/x/devtools', '9222\r\nabc', 'abc', '0', '65536', '-1', ' 9222 '].map(content => ({
    content,
    expected: cdp.parseActivePort(content),
  })),
  buildResolverSource: db.buildResolverSource(),
  buildPaintSource: db.buildPaintSource('点击', 0),
  buildPaintSourceSeq: db.buildPaintSource('标签', 7),
  normalizeSelector: ['', '  ', '#id', 'text=登录', 'text="a b"', 'role=button[name="提交"]', 'role=link', 'div.a'].map(raw => ({
    raw,
    expected: db.normalizeSelector(raw),
  })),
}

const outDir = path.join(__dirname, '..', 'testdata')
fs.mkdirSync(outDir, { recursive: true })
const outFile = path.join(outDir, 'goldens.json')
fs.writeFileSync(outFile, JSON.stringify(goldens, null, 2) + '\n', 'utf8')
console.log(`written ${outFile} (${Object.keys(goldens).length} groups)`)
