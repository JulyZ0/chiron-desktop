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
