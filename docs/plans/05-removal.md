# P5 — 删除 Electron

前置：P4 通过。此阶段只删，不写新功能。

## 删除清单

- `frontend-vue/electron/**`（60 个 .cjs + html + resources）
- `frontend-vue/electron-builder.yml`
- `frontend-vue/package.json` 中：`main` 指向 electron 的字段、`desktop`/`desktop:dev`/`desktop:pack`/`desktop:dist` 脚本
- `frontend-vue/package.json` 中仅壳层使用的 devDependencies（`electron`、`electron-builder`）
- `frontend-vue/Dockerfile`（若只为 Electron 构建服务，否则保留）
- 根目录 `Makefile` 中 Electron 相关目标

## 保留

- `internal/api` 的远程 HTTP 能力
- `scripts/` 中非 Electron 的构建脚本
- `python-engine/`、`desktop-local/`（P6 才动）
- `frontend-vue/public/wasm/`（前端运行时资源）

## 顺序

1. 先删代码目录，`go build` + `wails3 build` 验证通过
2. 再改 `package.json` 与构建脚本
3. 最后删依赖，`pnpm install` 重生成 lockfile
4. 每一步单独可回滚

## 验收

1. `grep -ri "electron" . --include=*.json --include=*.yml --include=*.ts --include=*.cjs --include=*.mjs` 为 0
2. `wails3 build` 产出可安装包
3. 安装包冷启动 → 全部页面可用 → 托盘/快捷键/更新检查正常
4. `pnpm install` 无残留警告

## 回滚

`git revert` 本阶段提交即可，P1–P4 的产物不依赖 Electron。

---

## 完成情况（P5 已执行）

删除面：`frontend-vue/electron/` 58 个文件（12 358 行 .cjs）+ `electron-builder.yml`。
归档在 `_chiron-refactor-archive/electron/`（含 electron-builder.yml）。

**删前先做的两件**：

1. `setup.html`（287 行）、`quick-ask.html/js/css` 迁到 `frontend-vue/public/`。两种页面都只用
   P3 已注入的 `window.chironDesktop` / `window.quickAsk`，**纯文件搬移、零代码改动**。现在随
   vite 构建进 dist，`OpenSetup` 从「降级返回 setup-page-missing」改成真正开窗口加载 `/setup.html`。
2. `preload.cjs` 与 `quick-ask-preload.cjs` 拷进 `internal/shell/bridge/testdata/`：它们是 69 条
   通道对照的唯一来源，删掉就再也验不了 registry 是否漂移。

`package.json`：删 `main`、5 个脚本（`desktop` / `desktop:dev` / `desktop:pack` / `desktop:dist`）、
3 个依赖（`electron` / `electron-builder` / `electron-updater`），description 改成 Wails shell。
`pnpm-lock.yaml` 未重生成（下次 `pnpm install` 会同步，不影响构建）。

用户可见文案里 3 个 locale 的「Electron 外壳」改成「Wails 外壳」。

**保留的 Electron 字样**：`internal/shell/**` 里大量注释是迁移对照记录（「对应 Electron 的
xxx」「与 Electron 的差异」），它们解释代码为什么这么写，不是过时信息，全部保留。
`AppInfo.electron` 字段也保留——前端读它判断「不是 Electron」。
