# 性能基线

> 基准只用于**相对回归**：同一台机器、同一 Go 版本下比较，不承诺跨机器绝对数字。改后跑 `go run ./cmd/chiron-check doclinks`。

## 关键路径

价格同步解析（`internal/pricing`，6 个价格源、每次同步解析全部模型）、凭据脱敏（`internal/subagent`，每次 dispatch/日志过 11 条正则）、能力搜索（`internal/core`，能力目录可能上千条、O(n) 评分）。

## 运行

```powershell
go test -bench . -benchmem ./internal/pricing/... ./internal/subagent/... ./internal/core/...
```

## 基线（2026-12-14，Windows amd64，Ryzen 9 8945HX，32 线程）

同日对三条关键路径做过优化（提前算替换串、命中闸门、索引排序、免分配小写），
下表是**优化后**的实测值，右列是同日同机 `HEAD` 的对照值（同一进程内交替跑，
排除机器状态差异）。

| 基准 | ns/op | B/op | allocs/op | 同日优化前 ns/op |
|---|---:|---:|---:|---:|
| `BenchmarkParsePortkey`（50 个模型） | 5,006 | 1,024 | 52 | 7,455 |
| `BenchmarkNormalizeModel` | 91.2 | 24 | 1 | 301 |
| `BenchmarkSanitizeReason` | 4,500 | 1,033 | 20 | 4,500（未改动） |
| `BenchmarkRedactText`（约 2 KB 文本） | 96,773 | 14,757 | 71 | 345,000 |
| `BenchmarkSearchCapabilities`（1,000 个能力） | 119,348 | 38,331 | 1,006 | 233,000 |

> 取 5 次运行的**中位数**。注意：基准若排在进程里第一个跑，会因预热不足偏高
> 数倍；比较新旧实现请用 `-count` 交错跑同一条命令，别拿两次独立运行的数比。
> 吞吐类基准仍可达 2× 波动，回归比较请固定负载与电源模式。

## 回归门禁

同一台机器上关键基准劣化超过 **20%** 时，PR 需说明原因或附 profile；冷启动不看 benchmark，看 `startup.log` / `runtime-state.json` 的 `StartupMS`；新增关键路径（如 SSE 投影、检查点快照）时补一条 benchmark，不要只写「手动测过」。
