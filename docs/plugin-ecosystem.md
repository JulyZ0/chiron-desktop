# 插件生态

> 现状与边界，不写施工日志。修改后请跑 `go run ./cmd/chiron-check doclinks`。

## 1. 现状

| 能力 | 实现 | 端点 |
|---|---|---|
| 插件包列表 | 本地 Go（manifest 校验） | `GET /v1/zcode-plugins` |
| 命令列表 | 本地 Go（内置 + zcode 命令） | `GET /v1/commands` |
| 本地能力搜索 | 本地 Go（zcode 命令 + 技能元数据） | `POST /v1/admin/capabilities/search` |
| 技能列表/安装/运行/升级 | Python 引擎代理 | `/v1/skills*` |
| 市场安装（技能） | 转发引擎 `/v1/skills/install` | `POST /v1/market/install` |

技能包结构：

```
bundled/zcode-plugins/<pkg>/<version>/skills/<skill>/SKILL.md
```

`SKILL.md` 的 frontmatter 至少提供 `name` 与 `description`；
`internal/plugins.ParseSkillMetadata` 负责解析，缺字段时用目录名兜底。

## 2. 边界

- **发现与执行分离**：本地只做插件/命令/技能的发现与搜索；脚本执行、依赖安装、
  权限语义仍在引擎侧。
- **坏包跳过而不是整体失败**：manifest 校验失败的包不会拖垮整个列表。
- **市场内容随仓库分发**：`market/skills/` 是内容，不是运行时；安装落盘由引擎/壳负责。
- **本地搜索不等于能力可用**：搜索命中只说明「发现了这个能力」，不代表当前会话
  有执行它的权限或依赖。

## 3. 下一步

1. **技能元数据缓存**：搜索结果目前每次重读 `SKILL.md`；按 mtime 缓存可省掉重复 IO。
2. **安装/升级本地化**：需要先定义技能目录、依赖边界与回滚策略，再替换转发。
3. **市场内容校验**：给 `market/skills/` 与市场安装包加 SHA256 契约（与随包二进制同一套思路）。
4. **前端接入本地搜索**：技能页当前走 `/v1/skills` 代理；可以在搜索框旁提供
   “本地发现”结果，避免引擎离线时页面空白。
