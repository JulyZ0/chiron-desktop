---
layout: home

hero:
  name: Chiron Desktop
  text: Windows 桌面 AI 工作台
  tagline: 纯 Go 运行时，本地优先，开箱即用
  actions:
    - theme: brand
      text: 快速开始
      link: /development
    - theme: alt
      text: 架构
      link: /architecture

features:
  - title: 纯 Go 运行时
    details: 不再依赖 Python 引擎；安装包只带 migrations / pg / redis / zcode-plugins。
  - title: 本地优先
    details: 会话、记忆、知识库、媒体都落在本机 PostgreSQL，Redis 负责队列与事件。
  - title: 安全边界
    details: SSRF 校验、沙箱环境白名单、审批、检查点受保护路径、本地 PG 仅监听 loopback。
  - title: 可观测
    details: /metrics 与指标目录端点；进程级 gauge 与引擎实例状态。
---
