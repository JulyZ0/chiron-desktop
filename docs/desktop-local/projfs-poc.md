# ProjFS 零拷贝影子：PoC 判定与实施门禁

> 状态：**未实施**。本机不具备运行前提（见「环境探测」）。本文是"要不要投 4–6 周"的
> 判定文档，不是设计定稿；代码侧只落了能力探测（`app/shadow/clone.py::projfs_available`）。
>
> 已经落地的**用户态懒拷贝**（`app/shadow/lazy.py`）覆盖了同一目标的一大半：
> 本机实测创建 **5.29 s / 90.1 MB → 3.64 s / 1.5 MB**（详见 §6）。所以在做 ProjFS 之前，
> 先问清"懒拷贝还差什么"，而不是直接比"有没有零拷贝"。

## 1. 为什么考虑它

影子的创建成本是"把整个工作树复制一遍"。本机实测（2410 文件 / 88.5 MB）：

| 目标卷 | 串行 copy+hash | 8 线程 | git checkout | 说明 |
|---|---|---|---|---|
| 健康卷（245 GB 空闲，NTFS） | **3.35 s** | 3.82 s | 4.42 s（+ 再哈希 3.79 s） | 串行已是最快 |
| 近满卷（4.1 GB 空闲，NTFS） | 8.90 s | 5.56 s | — | 慢在目标卷，不是算法 |

加上其余阶段（untracked 0.39 s、ignored 配置 0.41 s、dirty 0.11 s、base commit 0.54 s、
`worktree add` + `read-tree` 0.21 s），健康卷上整次创建约 **6–9 s**。继续压只能靠
"根本别复制"——ProjFS 是 Windows 上唯一能做到这点的官方机制。

## 2. 它到底怎么工作（决定可行性的关键）

ProjFS 让 provider 在**内核层**投影一个目录树：

- 文件先以**占位符**（placeholder）出现，`stat` 立刻可见，**磁盘占用为 0**；
- 首次读取时**水合**（hydrate）：provider 回调里把真实内容写进去；
- 写入落在虚拟化根下的真实文件上（水合后就是普通 NTFS 文件），provider 在**句柄关闭时**
  收到通知，**没有逐写回调**。

推论（很重要）：ProjFS 不是天然的"写时复制层"，它是"按需水合 + 就地写入"。
对我们的场景恰好够用 —— 虚拟化根 = 影子根，没碰过的文件 0 磁盘，改过的文件自然物化。
但**diff 仍必须由我们自己的 manifest 算**，不能指望文件系统。

## 3. 环境探测（本机，2026-12-01）

| 项 | 结果 |
|---|---|
| `%SystemRoot%\System32\ProjectedFSLib.dll` | **不存在** |
| `Get-WindowsOptionalFeature -Online -FeatureName Client-ProjFS` | 需要提权，未执行 |
| dotnet | `C:\Program Files\dotnet\dotnet.exe` ✅ |
| cargo | `D:\scoop\shims\cargo.exe` ✅ |
| C/C++ 编译器（`cl`/`csc`） | 无 |

结论：**本机跑不起来**。启用（管理员，一次性）：

```powershell
Enable-WindowsOptionalFeature -Online -FeatureName Client-ProjFS -NoRestart
# 或：DISM /Online /Enable-Feature /FeatureName:Client-ProjFS /All
# 可能需要重启
```

代码侧的探测走 **DLL 是否存在**，不走 `Get-WindowsOptionalFeature`：后者要提权，而
provider 真正需要的就是这个 DLL —— 它在即说明功能可用。探测结果通过
`VolumeInfo.projfs` 上报，UI 可显示"这台机器支持/不支持零拷贝影子"。

## 4. PoC 判定门禁（3–5 天，先做这四条）

只有**全部**通过才值得投 4–6 周：

1. **零成本创建**：2410 文件的项目，虚拟化根建立 + 目录枚举 ≤ **0.5 s**，
   磁盘占用 ≤ **1 MB**（对照：现在是 6–9 s / 89 MB）。
2. **git 可用**：在该根里 `git status` / `git diff` / `git stash` 正常，且
   `core.fsmonitor`、`core.untrackedCache` 不产生假阳性；水合导致的 mtime 变化
   不会让 `git status` 把整棵树当成已修改。
3. **manifest 语义不变**：水合会改 mtime，而我们的指纹是 `sha256 + (size, mtime_ns)`。
   必须证明 `scan()` 在水合前后给出**同样的 diff 结果**（否则影子会把"被读过"当成"被改过"）。
4. **进程生命周期干净**：provider 崩溃/被杀后目录不锁死、不残留句柄；影子
   discard 能删干净（ProjFS 根被占用时 `rmtree` 会失败，必须有先停 provider 的顺序）。

任一失败 ⇒ 放弃 ProjFS，保留现状（6–9 s 已经在可接受区间，且"换盘"还能再降）。

## 5. 已知风险（写进设计，不是"以后再说"）

- **符号链接投影**：需要 Windows 10 2004+ 且**仅 NTFS 根**；ReFS 根上不可用。
- **需要原生 helper**：provider 是独立进程（Rust/C#/C++），要签名、要崩溃隔离、要随应用升级。
- **文件锁与并发**：provider 与影子写入共用同一棵树，`apply`/`discard` 前必须先停它
  （我们已有 `_reset_runtime_handles`，需要扩到 provider）。
- **杀软**：水合会触发大量按需读，实时扫描可能把"零拷贝"变成"更慢"（本机 AV 已让
  串行复制从 3.35 s 波动到 5 s+）。
- **不可用于大仓库的构建**：`npm install` / 全量 `pytest` 会水合整棵树，退化成一次全量复制
  （只是把成本从"创建时"挪到"构建时"）。这对"每轮都跑测试"的用法是**致命**的。

## 6. 更便宜的中间方案（已实现）

**用户态懒拷贝**（`app/shadow/lazy.py` + `read_through.py`）：创建时只建索引与清单，
tracked 文件不复制；文件在被读时才从真实仓库读（零复制），写才落影子。

本机实测（2410 文件 / 88.5 MB，D: 健康卷）：

| 模式 | 创建 | 磁盘 | `status()` | shell |
|---|---|---|---|---|
| full（复制） | 5.29 s | 90.1 MB | 0.33 s | 可用 |
| **lazy（懒拷贝）** | **3.64 s** | **1.5 MB** | 0.26 s | **不可用**（需先物化） |
| lazy + 物化全部 | 3.64 + 3.43 s | 90.1 MB | — | 恢复可用 |

- 收益：磁盘占用降 **98%**、创建快 **31%**；
- 代价：**shell/git 命令在懒模式下被拒**（外部进程看不到未物化文件，跑构建会得到
  假失败）—— 用户点「物化全部」即恢复，一条明确出口而不是静默错误；
- 剩余瓶颈：创建里最大一块是**为 2410 个文件算 sha256**（清单正确性需要它）。
  下一步可做"延迟哈希"（未物化条目只存 `size+mtime_ns`，diff 时再算），预计把创建
  压到 0.2 s 级 —— 比 ProjFS 少一个数量级的工程量。

判断：如果产品的典型回合是"改几个文件 + 跑测试"，懒拷贝的 shell 限制会让人频繁点
「物化全部」，收益有限；如果典型回合是"读代码 + 少量修改"，懒拷贝已经是可交付的答案。

## 7. 决策建议

1. 先回答"典型回合跑不跑构建"（产品问题，一条数据：每轮是否执行 shell 构建/测试）。
2. 跑构建 ⇒ **不做** ProjFS，维持现状 + 换盘（已实测 2.2×）+ 更快的 base commit（已做）。
3. 不跑构建 ⇒ 先做**用户态懒拷贝**（1–2 天，可回退），再决定要不要 ProjFS。
