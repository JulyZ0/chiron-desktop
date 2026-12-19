import { describe, expect, it } from 'vitest'
import { MIME_EXTENSION, previewFileName, urlExtension } from '../previewSource'

describe('urlExtension', () => {
  it('桌面进程内桥的 blob: 地址没有扩展名', () => {
    expect(
      urlExtension('blob:http://127.0.0.1:8080/1e9c7d3a-0000-4000-8000-000000000000'),
    ).toBe('')
  })

  it('签名直链会忽略 query，并取最后一段', () => {
    expect(urlExtension('/media/s/8f14e45fceea167a5a36dedd4bea2543')).toBe('')
    expect(urlExtension('/media/s/8f14e45fceea167a5a36dedd4bea2543.docx')).toBe('docx')
    expect(
      urlExtension('/media/s/8f14e45fceea167a5a36dedd4bea2543.docx?exp=1&sig=abc'),
    ).toBe('docx')
  })

  it('大小写归一，并识别反斜杠路径', () => {
    expect(urlExtension('/a/图纸.DWG')).toBe('dwg')
    expect(urlExtension('C:\\tmp\\报告.OFD')).toBe('ofd')
  })

  it('没有扩展名或只有点开头时返回空串', () => {
    expect(urlExtension('')).toBe('')
    expect(urlExtension('/media/s/42')).toBe('')
    expect(urlExtension('/a/.gitignore')).toBe('')
  })
})

describe('previewFileName', () => {
  it('名字自带扩展名时原样返回', () => {
    expect(previewFileName('年度报告.docx', 'application/octet-stream', 'id-1')).toBe(
      '年度报告.docx',
    )
  })

  it('名字没扩展名时用 MIME 兜底', () => {
    expect(
      previewFileName(
        '年度报告',
        'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
        'id-1',
      ),
    ).toBe('年度报告.docx')
    expect(previewFileName('发票', 'application/ofd', 'id-2')).toBe('发票.ofd')
  })

  it('名字为空时退回 id，并尽力补扩展名', () => {
    expect(previewFileName('', 'application/pdf', 'asset-9')).toBe('asset-9.pdf')
  })

  it('MIME 和名字都没有扩展名时，保持名字不变（由 viewer 自行降级）', () => {
    expect(previewFileName('mystery', 'application/octet-stream', 'id-3')).toBe('mystery')
    expect(previewFileName('', undefined, 'id-4')).toBe('id-4')
  })

  it('覆盖用户报告里声明的关键格式', () => {
    const declared = [
      'pdf',
      'ofd',
      'docx',
      'xlsx',
      'pptx',
      'zip',
      'eml',
      'epub',
      'md',
      'txt',
      'geojson',
      'glb',
      'dxf',
      'dwg',
      'excalidraw',
      'drawio',
      'umd',
      'olb',
      'dra',
      'ttf',
    ]
    for (const ext of declared) {
      expect(urlExtension(`media/${ext === 'md' ? 'note' : 'file'}.${ext}`)).toBe(ext)
    }
    // MIME 兜底表本身也应该可用
    expect(MIME_EXTENSION['application/pdf']).toBe('pdf')
  })
})
