import { defineConfig } from 'vitepress'

export default defineConfig({
  title: 'Chiron Desktop',
  description: 'Windows 桌面 AI 工作台：纯 Go 运行时，本地优先',
  lang: 'zh-CN',
  cleanUrls: true,
  themeConfig: {
    nav: [
      { text: '指南', link: '/development' },
      { text: '路线图', link: '/roadmap' },
      { text: 'GitHub', link: 'https://github.com/JulyZ0/chiron-desktop' },
    ],
    sidebar: [
      {
        text: '架构与运行',
        items: [
          { text: '架构', link: '/architecture' },
          { text: '开发指南', link: '/development' },
          { text: '配置', link: '/configuration' },
          { text: '排障', link: '/troubleshooting' },
        ],
      },
      {
        text: '质量与发布',
        items: [
          { text: '性能基线', link: '/performance' },
          { text: 'CI', link: '/ci' },
          { text: '发布', link: '/release' },
          { text: '贡献', link: '/contributing' },
        ],
      },
      {
        text: '规划',
        items: [
          { text: '路线图', link: '/roadmap' },
          { text: '跨平台', link: '/platform-support' },
          { text: '插件生态', link: '/plugin-ecosystem' },
        ],
      },
    ],
    socialLinks: [
      { icon: 'github', link: 'https://github.com/JulyZ0/chiron-desktop' },
    ],
  },
})
