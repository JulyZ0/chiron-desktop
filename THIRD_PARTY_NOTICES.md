# Third-Party Notices

本文件列出 Chiron Desktop 分发内容中**由第三方创作**的部分及其许可。
Chiron Desktop 本体以根目录 [LICENSE](LICENSE)（MIT）发布。

标准许可证全文见 `licenses/`：

| 文件 | SPDX |
|---|---|
| `licenses/MIT.txt` | MIT |
| `licenses/Apache-2.0.txt` | Apache-2.0 |
| `licenses/BSD-2-Clause.txt` | BSD-2-Clause |
| `licenses/BSD-3-Clause.txt` | BSD-3-Clause |
| `licenses/MPL-2.0.txt` | MPL-2.0 |
| `licenses/PostgreSQL.txt` | PostgreSQL |
| `licenses/LGPL-3.0.txt` | LGPL-3.0 |

> `licenses/LGPL-3.0.txt` 目前**没有任何本仓库分发物引用**。保留它是为了许可证全集的完整性；
> 如果后续引入 LGPL 依赖，请在此文件中登记对应条目。

---

## 1. 随包分发的插件资源（`bundled/zcode-plugins/`）

来源：Z.ai（ZCode）插件包，按版本号原样 vendor。许可证与核对状态记录在
`bundled/zcode-plugins/manifest.json`。

| 组件 | 版本 | 许可证 | 状态 |
|---|---|---|---|
| `visualize` | 0.1.2 | Apache-2.0 | ok |
| `design` | 0.8.0 | Apache-2.0 | ok |
| `skill-creator` | 0.1.0 | MIT | ok |
| `browser-use` | 0.5.3 | MIT | ok |
| `computer-use` | 0.6.6 | Apache-2.0 | ok |

版权：`Copyright (c) 2026 Z.ai`（各包 `LICENSE` 文件为准）。

### 1.1 明确**未**分发的内容

`manifest.json` 中以下插件标记为 `license_status: "blocked"`，
原因是上游 `SKILL.md` frontmatter 声明 Proprietary 而 `LICENSE.txt` 写 Apache-2.0，
权属未澄清。**这些插件不在本仓库中**，仓库只保留了拒绝 vendor 的决定记录：

`pdf@0.2.11`、`documents@0.2.10`、`presentations@0.2.10`、`spreadsheets@0.2.10`

### 1.2 `design` 插件内含的第三方设计资源

`design/0.8.0/skills/design/design-resources/` 下逐目录附带上游许可：

| 路径 | 许可证 | 版权 |
|---|---|---|
| `design-skeletons/*`（28 套） | MIT | `Copyright (c) 2026 Zara Zhang` |
| `skills/design-consultation` | MIT | `Copyright (c) 2026 Garry Tan` |
| `skills/design-review` | MIT | `Copyright (c) 2026 Garry Tan` |
| `skills/plan-design-review` | MIT | `Copyright (c) 2026 Garry Tan` |
| `skills/frontend-slides` | MIT | `Copyright (c) 2025 Zara Zhang` |
| `skills/taste-skill` | MIT | `Copyright (c) 2026 Leonxlnx` |

### 1.3 `visualize` 插件内含的前端库

`visualize/0.1.2/skills/visualize/assets/vendor/` 下的打包产物，
各自附有 `.LICENSE` 文件：`d3` 7.9.0、`lucide` 1.17.0（ISC）、
`@floating-ui/core` 1.7.3、`@floating-ui/dom` 1.7.4。

---

## 2. 前端 vendor 资产（`frontend-vue/public/`）

| 资产 | 许可证据 |
|---|---|
| `wasm/model/occt-import-js.*`、`wasm/model/occt*` | 同目录 `LICENSE.occt-import-js.txt`、`LICENSE.occt.txt`（Open CASCADE 系） |
| `wasm/typst/*`（Typst Web 编译器） | 上游 Typst / typst.ts，Apache-2.0 |
| `wasm/typst/fonts/*`（NewCM、Libertinus、DejaVu 系列） | SIL OFL 1.1 / 各自字体许可 |
| `vendor/pdf/fonts/*`（Noto Sans SC 等） | 同目录 `OFL-1.1.txt` |
| `wasm/cad/*` | 由 `@file-viewer/vite-plugin` 在构建时从依赖复制，**不入库**（见 `.gitignore`） |

`frontend-vue/public/vendor/` 与 `frontend-vue/public/wasm/cad/` 是**构建产物**，
由依赖在 build 时生成，不随源码分发。

---

## 3. Go 模块依赖

权威清单是 [go.mod](go.mod) / [go.sum](go.sum)。直接依赖：

| 模块 | 版本 |
|---|---|
| `github.com/coreos/go-oidc/v3` | v3.21.0 |
| `github.com/golang-jwt/jwt/v5` | v5.3.1 |
| `github.com/google/uuid` | v1.6.0 |
| `github.com/gorilla/websocket` | v1.5.4-0.20240701034025-d67f41855da4 |
| `github.com/jackc/pgx/v5` | v5.13.0 |
| `github.com/larksuite/oapi-sdk-go/v3` | v3.14.0 |
| `github.com/minio/minio-go/v7` | v7.4.1 |
| `github.com/redis/go-redis/v9` | v9.24.1 |
| `github.com/rivo/uniseg` | v0.4.7 |
| `github.com/spf13/cobra` | v1.10.2 |
| `github.com/wailsapp/wails/v3` | v3.1.0 |
| `go.opentelemetry.io/otel` | v1.47.0 |
| `golang.org/x/crypto` / `image` / `net` / `oauth2` / `sys` | 见 go.mod |
| `gopkg.in/yaml.v3` | v3.0.1 |

这些模块的许可证**不在本仓库内逐条转录**，避免与上游版本漂移。需要完整清单时，
在有网络的环境用 `go-licenses` 重新生成并与此表对齐：

```bash
go install github.com/google/go-licenses@latest
go-licenses report ./... --template licenses/report.tmpl > THIRD_PARTY_GO.md
```

`licenses/overrides.json` 记录已人工核对上游 `LICENSE` 的例外项：

| 条目 | 许可证 | 依据 |
|---|---|---|
| `github.com/kr/pretty` | MIT | 间接依赖；上游 `LICENSE` 为 MIT，`go-licenses` 未把它列为可链接包 |

> `overrides.json` 中 `python` 段的 `playwright` / `uiautomation` 两项是
> Python 引擎时期的遗留。当前仓库不含 Python 运行时，也无依赖引用它们，可删除。

---

## 4. 前端 npm 依赖

权威清单是 `frontend-vue/pnpm-lock.yaml`。构建产物已做语言统计标记
（见 `.gitattributes`）。生成完整清单：

```bash
cd frontend-vue && pnpm licenses list
```

---

## 5. Skill 市场资源（`market/skills/`）

来源、上游仓库、commit 与逐项许可全文见 [market/skills/PROVENANCE.md](market/skills/PROVENANCE.md)，
含 `market/skills/LICENSE`（`Copyright (c) 2025 Jesse Vincent`）与
`market/skills/LICENSE-ponytail`（`Copyright (c) 2026 DietrichGebert`）。

---

## 维护约定

- 新增或升级 vendor 资产时，同步更新本文件与 `bundled/zcode-plugins/manifest.json`。
- 权属未澄清的第三方资源一律**不入库**，只在 manifest 中登记 `blocked` 及原因（见 §1.1）。
- 本文件与 `licenses/` 不一致时，以各组件目录内的 `LICENSE` 原件为准。
