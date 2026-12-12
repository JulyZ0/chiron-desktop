# 性能基线

> 基准只用于**相对回归**：同一台机器、同一 Go 版本下比较，不承诺跨机器绝对数字。
> 修改后请跑 `go run ./cmd/chiron-check doclinks`。

## 关键路径

| 路径 | 包 | 原因 |
|---|---|---|
| 价格同步解析 | `internal/pricing` | 6 个价格源，每次同步解析全部模型 |
| 凭据脱敏 | `internal/subagent` | 每次 dispatch/日志都要过 11 条正则 |
| 能力搜索 | `internal/core` | 能力目录可能上千条，搜索是 O(n) 评分 |

## 运行

```powershell
go test -bench . -benchmem ./internal/pricing/... ./internal/subagent/... ./internal/core/...
```

## 基线（2026-12-12，Windows amd64，Ryzen 9 8945HX，32 线程）

| 基准 | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| `BenchmarkParsePortkey`（50 个模型） | 7,288 | 2,224 | 52 |
| `BenchmarkNormalizeModel` | 278.0 | 184 | 5 |
| `BenchmarkSanitizeReason` | 4,954 | 1,030 | 20 |
| `BenchmarkRedactText`（约 2 KB 文本） | 299,334 | 59,735 | 141 |
| `BenchmarkSearchCapabilities`（1,000 个能力） | 203,950 | 302,966 | 1,009 |

> 单次运行。同一台机器上重复跑，吞吐类基准波动可达 2×；回归比较请固定负载与电源模式。

## 回归门禁

- 同一台机器上，关键基准劣化超过 **20%** 时，PR 需要说明原因或附 profile。
- 冷启动不看 benchmark：看 `startup.log` / `runtime-state.json` 里的 `StartupMS`。
- 新增关键路径（如 SSE 投影、检查点快照）时补一条 benchmark，不要只写「手动测过」。
