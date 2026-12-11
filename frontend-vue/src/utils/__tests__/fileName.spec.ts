import { describe, expect, it } from 'vitest'
import { fileTypeBadge, splitFileName } from '../fileName'

describe('splitFileName', () => {
  it('短文件名不拆分', () => {
    expect(splitFileName('a.txt')).toEqual({ head: '', tail: 'a.txt' })
    expect(splitFileName('README')).toEqual({ head: '', tail: 'README' })
  })

  it('长文件名保留尾部 10 个字符与扩展名', () => {
    // stem "verylongfilename"（16 字符）拆成 head "verylo" + tail "ngfilename"，
    // tail 再带扩展名，即 10 个字符 + ".txt"。
    expect(splitFileName('verylongfilename.txt')).toEqual({
      head: 'verylo',
      tail: 'ngfilename.txt',
    })
  })

  it('点开头与末尾点不当作扩展名', () => {
    expect(splitFileName('.env')).toEqual({ head: '', tail: '.env' })
    expect(splitFileName('a.')).toEqual({ head: '', tail: 'a.' })
  })
})

describe('fileTypeBadge', () => {
  it('返回最多 4 位大写扩展名，无扩展名回退 FILE', () => {
    expect(fileTypeBadge('a.png')).toBe('PNG')
    expect(fileTypeBadge('a.typescript')).toBe('TYPE')
    expect(fileTypeBadge('README')).toBe('FILE')
    expect(fileTypeBadge('a.')).toBe('FILE')
  })
})
