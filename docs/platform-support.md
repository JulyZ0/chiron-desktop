# 跨平台支持

> 结论：**Windows 是当前唯一交付形态**。macOS / Linux 不是打开 `GOOS` 开关，
> 而是四块独立工作，其中安全边界成本最高。
> 修改后请跑 `go run ./cmd/chiron-check doclinks`。

## 1. 代码事实（2026-12）

| 事实 | 数据 |
|---|---|
| Windows-only 源文件 | 31 个 `*_windows.go`：isolation 12、shell/device 3、shell/secure 4、shell/ops 2、shell/stack 1、cmd 1、webview probe 1 等 |
| 直接依赖 Win32 | 18 个文件 import `golang.org/x/sys/windows` |
| 安装包 | 只有 `cmd/chiron-desktop/build/installer.nsi`（NSIS） |
| 本地栈二进制 | 固定 `resources/pg/bin/*.exe`、`resources/redis/redis-server.exe` |
| 交叉编译探测 | `GOOS=linux/darwin CGO_ENABLED=0 go build -tags purego ./...` 与 `GOOS=linux ... go vet -tags purego ./...` **已通过**（2026-12）；Windows 回归 38 包通过 |

构建层已通，但**运行时行为未验证**：本地栈仍按 `.exe` 找二进制、Job Object 租约在非 Windows 回退到显式 Stop、沙箱在 Linux/macOS 上需要显式降级。

## 2. 四块工作

| 块 | Windows 现状 | macOS / Linux 缺口 | 风险 |
|---|---|---|---|
| 壳与系统集成 | Wails v3 + 窗口/托盘/单实例/标题栏；31 个 windows 文件 | Wails 本身跨平台，但 isolation 沙箱、DPAPI、Windows Hello、PowerShell、进程树、ACL 都需要等价实现 | 高 |
| 本地栈 | 内置 PG/Redis，端口动态分配；`pg_ctl` 优雅停止；Job Object kill-on-close 租约 | 二进制从 `.exe` 换成 Unix 可执行文件；进程租约改为进程组/`setpgid`；数据目录权限从 DACL 换成 `chmod`/`umask`；`pg_ctl` 参数差异 | 中 |
| 打包与发布 | NSIS 安装包；`-GoOnly` 载荷自检；PG/Redis 不进仓库 | macOS `.app`/dmg + 签名/公证；Linux deb/AppImage；CI 增加 `macos-latest` / `ubuntu-latest` | 中 |
| 安全边界 | AppContainer / Job Object / DACL / DPAPI / Windows Hello / PowerShell | macOS Keychain + App Sandbox + notarization；Linux Secret Service + seccomp/AppArmor。**不能只移植 UI** | 高 |

## 3. 建议顺序

1. **Linux 开发者预览**：先解决 `buildguard` 的 CGO/purego 与 `acl_other` 的 `dataDirPerm`，
   本地栈用 Unix 二进制启动；沙箱**显式降级**并在启动日志/设置页标注「未沙箱」。
2. **macOS**：Wails 支持较好，但需要 Keychain、签名与公证；先做只读/无写入场景。
3. **完整沙箱等价物**：最后做。AppContainer 的隔离语义没有一一对应的跨平台 API，
   需要重新设计边界（用户确认 + 路径白名单 + 进程租约 + 网络策略）。

## 4. 非目标

- 不在跨平台完成前声称「支持 macOS/Linux」。
- 不为「跨平台好看」在 Windows 路径上提前加抽象层。
- 不承诺 Windows 之外的运行时按需下载（Python/Node/JDK 的分发是独立问题）。
- 不在 Linux/macOS 上默认关闭沙箱后仍宣称「安全边界一致」。

## 5. Linux 预览的验收标准

- `GOOS=linux CGO_ENABLED=0 go build -tags purego ./...` 通过。**已完成（2026-12）**。
- 本地栈在 Ubuntu 上拉起 PG/Redis（对应平台二进制），`go test ./...` 通过。
- 产出 deb 或 AppImage，安装后可启动并完成一次对话。
- 启动日志明确输出 `sandbox=unavailable (preview)`，设置页同步展示。
