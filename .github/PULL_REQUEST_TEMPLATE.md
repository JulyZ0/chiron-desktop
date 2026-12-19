## 动机

为什么做这个改动？解决什么问题？（正文中文，见 `docs/contributing.md`）

## 改了什么

-

## 影响面

- 是否改动了**对外契约**（HTTP 接口 JSON、SSE 事件字段、前端依赖的 store 形状）：
- 涉及 UI / 接口契约时，前端是否需要同步：
- 是否有破坏性变更（有则在提交信息里写 `!` + `BREAKING CHANGE:`）：

## 验证

贴关键命令输出（本地绿了 CI 才会绿）：

```powershell
go build ./...
go vet ./...
go test ./internal/... ./cmd/... -count=1
go run ./cmd/chiron-check gofmt
go run ./cmd/chiron-check encoding
go run ./cmd/chiron-check doclinks
```

- 新增/改动分支的用例在哪个文件：

## 回滚

涉及行为变更时写清楚怎么回滚；涉及数据库 schema 的注意 SQL 只有 upgrade 方向。

## 清单

- [ ] 提交信息是 conventional commits 格式，说明了「为什么」
- [ ] 新分支已有对应测试
- [ ] 没有静默降级、没有编造的占位数据
- [ ] 改动过文档的话，`doclinks` 已通过，链接指向的文件都存在
- [ ] 未提交任何密钥、`.env` 内容或本地探针残留
