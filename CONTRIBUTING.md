# 参与贡献

感谢你愿意花时间。这个仓库只交付 **Windows 桌面壳**（Wails v3 + Go + Vue 3），
本地优先，不依赖外部服务。

不同平台会在非 Windows 路径上走降级分支，这是设计，不是缺口。

## 先读这三份

| 文档 | 为什么先读它 |
|---|---|
| [docs/architecture.md](docs/architecture.md) | **包依赖方向是强制的**，违反它 `go build` 直接失败 |
| [docs/contributing.md](docs/contributing.md) | 完整的代码约定、注释要求、提交前必跑清单 |
| [docs/development.md](docs/development.md) | 本地怎么跑起来、怎么排障 |

## 五分钟上手

需要：Go 1.26.12+、Node 26（见 `frontend-vue/.nvmrc`）、pnpm。

```powershell
# 后端
go build ./...
go test ./internal/... ./cmd/... -count=1

# 前端
cd frontend-vue
pnpm install
pnpm run build      # 含 check:ui（13 个契约检查）+ vue-tsc + vite build
pnpm test
```

CI 跑的就是这些命令，本地绿了 CI 才会绿。完整流水线见 [docs/ci.md](docs/ci.md)。

## 提交前自检

```powershell
go build ./... ; go vet ./...
go test ./internal/... ./cmd/... -count=1
go run ./cmd/chiron-check gofmt
go run ./cmd/chiron-check encoding
go run ./cmd/chiron-check doclinks
```

**不要**用 `gofmt -l` 直接判断：Windows 上 CRLF 会产生假红灯，用上面的 `chiron-check gofmt`。

## 代码约定（摘要）

完整表格见 [docs/contributing.md](docs/contributing.md) 第 4 节。最容易踩的三条：

- **注释写"为什么"**，不写"是什么"。踩过的坑要留证据（错误文本、实测数字）。
- **禁止静默降级**：降级必须打日志并对外暴露。
- **禁止编造数据**：没有的值就留空，不要填 0 充数。

## 提 PR

- 说明**动机、影响面、验证方式**，贴关键命令输出。
- 行为有变更的，写清**怎么回滚**。
- 动到 UI 或接口契约的，说明前端是否需要同步。
- 一个 PR 只做一件事。顺手的格式化/重命名请单独开一个。

## 报告安全问题

**不要开公开 issue。** 按 [SECURITY.md](SECURITY.md) 走 GitHub Security Advisories 私下报告。

## 第三方内容

新增或升级 vendor 资产（`bundled/`、`frontend-vue/public/wasm/`）时，
同步更新 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) 与
`bundled/zcode-plugins/manifest.json`。

权属不清晰的第三方资源一律**不入库**，只在 manifest 里登记 `blocked` 和原因。

## 行为准则

参与本项目即表示同意遵守 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)。
