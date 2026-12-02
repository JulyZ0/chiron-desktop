# 来源与许可证

本目录的技能来自 MIT 许可的 `obra/superpowers`：

- 仓库：<https://github.com/obra/superpowers>
- 来源提交：`67f513f3468ad2f7dd2d05ed95ce70fce3156e1d`（2026-07-05）
- 上游路径：`skills/<name>/`
- 许可证：MIT，全文见同目录 [LICENSE](LICENSE)

## 文件对应关系

逐文件比较方式：把本地文件与 `git show <commit>:skills/<path>` 的输出统一去掉 CRLF
后做字节比较。除下表标为“本地修改”的文件外，其余文件与来源提交完全一致。

| 本地目录 | 上游目录 | 状态 |
|---|---|---|
| `brainstorming/` | `skills/brainstorming/` | 一致 |
| `requesting-code-review/` | `skills/requesting-code-review/` | 一致 |
| `systematic-debugging/` | `skills/systematic-debugging/` | `SKILL.md` 本地修改；其余一致 |
| `test-driven-development/` | `skills/test-driven-development/` | 一致 |
| `using-superpowers/` | `skills/using-superpowers/` | 一致 |
| `writing-plans/` | `skills/writing-plans/` | 一致 |

`systematic-debugging/SKILL.md` 的本地修改只调整了“验证完成”引用的位置，并补充
Related skills 与 Real-World Impact 两节；没有改变上游的实质流程。

## 分发要求

分发本目录内容时保留本文件与 `LICENSE`，不要移除上游版权声明。新增或替换技能时
先更新本文件中的来源提交与对应关系。
