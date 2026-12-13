# 插件生态

> 现状与边界，不写施工日志。修改后请跑 `go run ./cmd/chiron-check doclinks`。

## 1. 现状

| 能力 | 实现 | 端点 |
|---|---|---|
| 插件包列表 | 本地 Go（manifest 校验） | `GET /v1/zcode-plugins` |
| 命令列表 | 本地 Go（内置 + zcode 命令） | `GET /v1/commands` |
| 本地能力搜索 | 本地 Go（zcode 命令 + 技能元数据） | `POST /v1/admin/capabilities/search` |
| 技能列表/安装/运行/升级 | 本地 Go（`internal/api/skill_local.go`） | `/v1/skills*` |
| 市场安装（技能） | 本地 Go（写 `<数据目录>/skills`） | `POST /v1/market/install` |

技能包结构：

```
bundled/zcode-plugins/<pkg>/<version>/skills/<skill>/SKILL.md
```

`SKILL.md` 的 frontmatter 至少提供 `name` 与 `description`；
`internal/plugins.ParseSkillMetadata` 负责解析，缺字段时用目录名兜底。

## 2. 边界

- **发现与执行分离**：本地负责发现、安装、启停与 prompt 渲染；shell 类技能
  （`metadata.exec.command`）仍要执行器在位，没有就返回结构化错误而不是假装成功。
- **坏包跳过而不是整体失败**：manifest 校验失败的包不会拖垮整个列表。
- **市场内容随仓库分发**：`market/skills/` 是内容，不是运行时；安装落盘由壳负责。
- **一个技能根**：安装与列表都走 `<数据目录>/skills`（可用 `CHIRON_SKILLS_DIR` 覆盖）。
  写在一处、扫在另一处会让「装成功但看不见」；停用只改 `<技能>/.skill.json` 的
  `enabled`，不动目录，所以列表里仍然是「已安装未启用」。
- **本地搜索不等于能力可用**：搜索命中只说明「发现了这个能力」，不代表当前会话
  有执行它的权限或依赖。

## 3. 下一步

1. **技能元数据缓存**：搜索结果目前每次重读 `SKILL.md`；按 mtime 缓存可省掉重复 IO。
2. **技能升级**：本地没有上游版本来源，`upgrade` 只对内置技能回「随应用升级」，
   其余 409；要真正升级得先定一个版本清单契约。
3. **市场内容校验**：给 `market/skills/` 与市场安装包加 SHA256 契约（与随包二进制同一套思路）。
4. **AI 生成技能**：`POST /v1/skills/generate` 需要一次模型调用，本地数据面拿不到
   编排器，当前明确回 503。
