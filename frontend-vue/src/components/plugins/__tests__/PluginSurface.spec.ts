import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import PluginSurface from '../PluginSurface.vue'

describe('PluginSurface', () => {
  it('使用 chiron-plugin:// 并保持 sandbox 不放宽到 same-origin', () => {
    const wrapper = mount(PluginSurface, {
      props: { plugin: 'demo', entry: 'ui/index.html', title: 'Demo' },
    })
    const frame = wrapper.get('iframe')
    expect(frame.attributes('src')).toBe('chiron-plugin://demo/ui/index.html')
    expect(frame.attributes('sandbox')).toBe('allow-scripts')
    expect(frame.attributes('sandbox')).not.toContain('allow-same-origin')
    expect(frame.attributes('title')).toBe('Demo')
  })

  it('按路径段编码，避免把 entry 当成跨插件路径', () => {
    const wrapper = mount(PluginSurface, {
      props: { plugin: 'space name', entry: '/a b/index.html' },
    })
    expect(wrapper.get('iframe').attributes('src')).toBe(
      'chiron-plugin://space%20name/a%20b/index.html',
    )
  })

  it('默认 entry 为 index.html', () => {
    const wrapper = mount(PluginSurface, { props: { plugin: 'demo' } })
    expect(wrapper.get('iframe').attributes('src')).toBe('chiron-plugin://demo/index.html')
  })
})
