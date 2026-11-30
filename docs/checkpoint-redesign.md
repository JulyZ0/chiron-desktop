# 检查点（还原点）重构设计：分支车道 + D+ 保真 + 元数据边界

> 状态：设计稿（未实施）
> 范围：`python-engine/app/agent/checkpoint_*`、`internal/api/checkpoint_*`、`frontend-vue/src/components/workbench/CheckpointTimeline.vue`
> 目标：解决分支切换、稀疏检出、LFS/filter、黑名单、文件系统元数据与暂存区一致性问题。

## 1. 决策摘要

| 主题 | 决策 |
|---|---|
| 检查点模型 | Lane（分支车道）+ Segment（段）+ Transition（转移边） |
| 分支检测 | 每个钩子前后比对 `branch/head`；快照期间变化则失败重试 |
| 跨分支回滚 | 引导切到目标分支再回滚；脏工作区先 stash；分支已删则 detached |
| 内容保真 | D+：普通文件 Git tree + 配置重放；敏感路径存原始字节 |
| 敏感路径 | `filter`、`working-tree-encoding`、`ident`、LFS |
| LFS | 优先本机对象；缺失时允许 lazy fetch；失败标 unsupported |
| 未跟踪/ignored | 纳入 CAS；排除密钥 + 内置/项目黑名单 |
| 已跟踪命中黑名单 | **阻止建检查点** + 项目级不可关闭警告 + 每回合失败点 |
| 警告自动消除 | 路径不再出现在 `git ls-files` |
| Filter | 项目级信任开关；默认只允许 LFS，其它中和 |
| 暂存区 | 默认不改；结果页询问；可记住项目偏好；改 index 前备份 patch |
| 元数据 | 同机 NTFS best-effort：空目录/mtime/ACL/ADS/硬链接；跨机器降级 |
| 实施顺序 | 设计评审 → 迁移与模型 → D+/安全 → filter/index → 元数据 |

## 2. 当前模型的问题

1. `project_checkpoints` 以 `session_id + seq` 为主键派生，一个 turn 只有 `pre_turn` / `post_turn` 两个点，隐含“turn 内分支不变”。
2. 回合中切分支后，pre 属于 A、post 属于 B，但时间线仍把它们当同一回合的一对点，回滚语义不成立。
3. `ORDER BY seq DESC` 只是临时修正为 `created_at`；缺少分支/段的结构化表达。
4. 稀疏检出下 `git add -u` 会漏掉 cone 外被直接修改的文件；`add --sparse -u` 又会把缺失的 cone 外文件记成删除。
5. 空仓库（无 HEAD）里已暂存文件既不在 tree 也不在 untracked 清单。
6. LFS 只存指针；restore 依赖 smudge/网络/凭据。
7. filter 的 clean/smudge 在服务端执行项目配置命令，缺少信任边界。
8. 回滚只写工作区、不改 index；后续“只提交已暂存”可能提交旧内容。
9. 文件系统元数据（ACL/ADS/硬链接/mtime/空目录）完全没有模型。
10. 黑名单仅覆盖未跟踪噪声；已跟踪的 `node_modules/` 等会拖大快照且无警告。

## 3. 目标模型

### 3.1 实体

```text
Lane        一条仓库分支线：(workspace_id, repo_key, branch_name) 或 detached:<head>
Segment     一条 lane 上连续的检查点区间；分支变化即切段
Node        一次快照：lane + segment + branch + head + tree + raw + metadata
Transition  节点之间的转移：sequence / branch_switch / detected_switch
```

一个 turn 可以包含多个 segment。**不再存在“一个 turn 一对可整体回滚的点”的假设。**

### 3.2 Trigger

| Trigger | 说明 |
|---|---|
| `pre_turn` | 回合开始前 |
| `post_turn` | 回合正常结束后 |
| `branch_leave` | 受控切分支前（网关切分支端点） |
| `branch_enter` | 受控切分支后 |
| `detected_switch` | 外部/agent shell 切分支，在下一个钩子发现 |
| `pre_restore` | 回滚前自动备份 |
| `manual` | 用户/接口手动建点 |

### 3.3 分支切换状态机

```text
observe(branch, head)
  ├─ 与上一个节点相同 → 同 lane、同 segment
  ├─ branch 变化
  │    ├─ 受控：branch_leave(A) → checkout → branch_enter(B)
  │    └─ 外部：下一个钩子发现 → 新 lane + segment，节点 trigger=detected_switch
  └─ 快照期间变化 → state=failed, error_code=branch_changed → 重试一次
```

- `branch_leave` 只在 Chiron 控制的切分支端点触发；当前网关切分支在活跃 run 期间会被拒绝，因此主要发生在回合之间。
- 外部/agent shell 切换无法取得切换前状态，只能前向记录；`detected_switch` 节点明确标注这一点。
- 同一分支但 HEAD 前进（正常提交、rebase、force-push）不切 lane；按 branch 名继续。

### 3.4 时间线

- 按 branch 泳道展示；当前分支默认展开。
- 节点之间画 `sequence` / `branch_switch` / `detected_switch` 边。
- 跨分支 turn 显示 `turn N · segment 0/1` 与“本回合跨分支”徽标。
- 回滚按钮绑定到节点，不绑定到 turn。

## 4. 数据模型与迁移

### 4.1 新表

```sql
CREATE TABLE checkpoint_lanes (
  id varchar(64) PRIMARY KEY,
  tenant_id smallint NOT NULL,
  user_id varchar(36),
  workspace_id varchar(64) NOT NULL,
  repo_key varchar(64) NOT NULL DEFAULT '',
  branch_name varchar(255) NOT NULL DEFAULT '',
  detached_sha varchar(64) NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (workspace_id, repo_key, branch_name, detached_sha)
);
CREATE INDEX ix_checkpoint_lanes_workspace ON checkpoint_lanes (workspace_id, created_at DESC);

CREATE TABLE checkpoint_transitions (
  id varchar(64) PRIMARY KEY,
  tenant_id smallint NOT NULL,
  workspace_id varchar(64) NOT NULL,
  from_node_id varchar(64),
  to_node_id varchar(64),
  kind varchar(32) NOT NULL,          -- branch_switch | detected_switch
  from_branch varchar(255) NOT NULL DEFAULT '',
  to_branch varchar(255) NOT NULL DEFAULT '',
  from_head varchar(64) NOT NULL DEFAULT '',
  to_head varchar(64) NOT NULL DEFAULT '',
  detected_by varchar(16) NOT NULL DEFAULT '', -- tool | external
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ix_checkpoint_transitions_project ON checkpoint_transitions (workspace_id, created_at DESC);

CREATE TABLE checkpoint_raw_files (
  checkpoint_id varchar(64) NOT NULL REFERENCES project_checkpoints(id) ON DELETE CASCADE,
  path varchar(1024) NOT NULL,
  sha256 varchar(64) NOT NULL,
  mode varchar(8) NOT NULL DEFAULT '100644',
  size bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (checkpoint_id, path)
);
CREATE INDEX ix_checkpoint_raw_sha ON checkpoint_raw_files (sha256);

CREATE TABLE checkpoint_fs_metadata (
  checkpoint_id varchar(64) NOT NULL REFERENCES project_checkpoints(id) ON DELETE CASCADE,
  path varchar(1024) NOT NULL,
  kind varchar(16) NOT NULL,          -- file | dir | symlink
  mode integer NOT NULL DEFAULT 0,
  size bigint NOT NULL DEFAULT 0,
  mtime_ns bigint,
  acl_sha256 varchar(64),
  ads_manifest jsonb,
  link_group varchar(64),
  PRIMARY KEY (checkpoint_id, path)
);
CREATE INDEX ix_checkpoint_fs_link_group ON checkpoint_fs_metadata (link_group);

CREATE TABLE project_checkpoint_settings (
  workspace_id varchar(64) PRIMARY KEY,
  index_mode varchar(24) NOT NULL DEFAULT 'ask', -- ask | keep | unstage | stage
  trust_filters boolean NOT NULL DEFAULT false,
  extra_blacklist jsonb NOT NULL DEFAULT '[]'::jsonb,
  metadata_tier smallint NOT NULL DEFAULT 1,      -- 1 code | 2 +dirs/mtime | 3 +acl/ads/hardlink
  updated_at timestamptz NOT NULL DEFAULT now()
);
```

### 4.2 `project_checkpoints` 扩展

```sql
ALTER TABLE project_checkpoints
  ADD COLUMN IF NOT EXISTS lane_id varchar(64),
  ADD COLUMN IF NOT EXISTS segment_id integer NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS trigger varchar(32) NOT NULL DEFAULT 'pre_turn',
  ADD COLUMN IF NOT EXISTS parent_node_id varchar(64),
  ADD COLUMN IF NOT EXISTS branch_from varchar(255) NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS head_before varchar(64) NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS head_after varchar(64) NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS branch_changed boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS exactness varchar(16) NOT NULL DEFAULT 'legacy'; -- legacy | code | selective

CREATE INDEX IF NOT EXISTS ix_checkpoint_nodes_lane
  ON project_checkpoints (lane_id, created_at DESC);
CREATE INDEX IF NOT EXISTS ix_checkpoint_nodes_project
  ON project_checkpoints (workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS ix_checkpoint_nodes_parent
  ON project_checkpoints (parent_node_id);
```

### 4.3 回填

1. 为每个 `(workspace_id, repo_key, branch_name)` 生成 lane：
   ```sql
   INSERT INTO checkpoint_lanes (id, tenant_id, user_id, workspace_id, repo_key, branch_name, created_at, last_seen_at)
   SELECT md5(concat_ws('|', workspace_id, coalesce(repo_key,''), coalesce(branch_name,''))),
          min(tenant_id), min(user_id), workspace_id, coalesce(repo_key,''), coalesce(branch_name,''),
          min(created_at), max(created_at)
     FROM project_checkpoints
    GROUP BY workspace_id, repo_key, branch_name;
   ```
2. 回填节点：
   ```sql
   UPDATE project_checkpoints c
      SET lane_id = md5(concat_ws('|', c.workspace_id, coalesce(c.repo_key,''), coalesce(c.branch_name,''))),
          trigger = CASE c.kind WHEN 'pre_turn' THEN 'pre_turn'
                               WHEN 'post_turn' THEN 'post_turn'
                               ELSE c.kind END,
          head_before = coalesce(c.head_sha,''),
          head_after = coalesce(c.head_sha,'')
    WHERE c.lane_id IS NULL;
   ```
3. `parent_node_id`：按 `(session_id, created_at)` 取前一个节点；没有则为空。
4. 老节点 `exactness='legacy'`，`checkpoint_raw_files` 为空；UI 标注“旧检查点，按当前 Git 配置回滚”。
5. `project_checkpoint_settings` 为空时按默认值读取，不强制插入。

### 4.4 兼容策略

- 旧引擎不传 `lane/segment/trigger`：网关按 `repo_key + branch_name` 懒创建 lane，`segment_id=0`，`trigger=kind`。
- 旧节点 `backend/repo_key` 可能为空（0021 之前）：lane 的 `repo_key=''`，回滚沿用 legacy 探测。
- 新 UI 对 `exactness='legacy'` 显示提示；不声称 D+ 精确保真。
- Down migration 只删新表/列；CAS/refs 不清理（与现有 downgrade 语义一致）。

## 5. 引擎设计

### 5.1 快照流水线

```text
1. 观察 branch/head（before）
2. 已跟踪黑名单检查（git ls-files ∩ built-in/project blacklist）
   └─ 命中 → CheckpointRecord(state=failed, error_code=tracked_blacklisted)
              不写 tree/CAS，不上报成功；网关落失败点 + 项目警告
3. 收集忽略+未跟踪文件（git ls-files -o，不加 --exclude-standard）
   └─ 排除 SECRET_GLOBS、内置/项目黑名单、超限、超长路径
4. Sparse-aware tree
   └─ read-tree HEAD（失败按 no-HEAD 处理）
   └─ git add -u（保留缺失的 cone 外 HEAD 条目）
   └─ 对用户 index 中 skip-worktree 且工作区存在的路径：
        git add --sparse --pathspec-from-file=-（仅存在的路径）
   └─ 无 HEAD：staged paths = git ls-files -z，从工作区补树
5. D+ 敏感路径
   └─ 解析目标 tree 的 .gitattributes（GIT_ATTR_SOURCE/--source）
      找出 filter / working-tree-encoding / ident / LFS
   └─ 读取这些路径的工作区原始字节 → CAS → checkpoint_raw_files
   └─ LFS：工作区是 pointer 时按策略 smudge/pull 或标 lfs_pending
6. 记录 config 指纹：core.autocrlf/core.eol/core.safecrlf/core.attributesFile
7. 观察 branch/head（after）
   └─ 变化 → state=failed, error_code=branch_changed；重试一次后仍变化则失败
8. 计算 byte_size、file_count、repo_key、backend、mode、raw 清单
9. 写 commit/ref（parent = 同会话上一个检查点；lane parent 由网关填）
10. 上报
```

### 5.2 Sparse 细节

- 不能直接用 `git add --sparse -u`：实测会把**缺失**的 cone 外条目记成删除。
- 正确做法：
  1. 正常 `add -u`；
  2. 从用户 index 读 `S`（skip-worktree）路径；
  3. 只对 `(root/path).is_file()` 的路径执行 `git add --sparse -- <paths>`；
  4. 缺失的 cone 外路径保持 HEAD 内容。
- 老 Git 不支持 `--sparse`：检测失败后回退普通 `add -u`，并在结果标 `sparse_unsupported` 警告。
- 回滚：按当前 sparse cone 过滤目标路径；cone 外路径列入 `sparse_skipped`，不写工作区。

### 5.3 空仓库

- 无 HEAD 时 `_staged_added_paths` 返回 `git ls-files -z` 全部条目；
- 第 3.5 步从工作区补进 tree；
- 若文件已被删除但仍在 index，跳过并计入 `skipped_count`（无法从工作区取内容）。

### 5.4 D+ 敏感路径

- 判定：
  - 目标 tree 的 `.gitattributes`（优先） + 当前 `info/attributes` / global attributes；
  - 属性键：`filter`、`working-tree-encoding`、`ident`；
  - LFS：`filter=lfs` 或 `filter.lfs`。
- 采集：
  - 工作区存在 → 读原始字节（受大小/路径限制）→ CAS + mode。
  - 工作区缺失（sparse）→ 不采集，标 `sparse_absent`；回滚时按 sparse 跳过。
- 回滚：
  - `checkpoint_raw_files` 有记录 → 直接写 raw；
  - 没有（legacy）→ 走 tree + filter；
  - raw blob 缺失/损坏 → 该文件 failed，不写半截。

### 5.5 Filter 策略

- 项目设置 `trust_filters=false`（默认）：
  - 只允许 `filter.lfs.*`；
  - 其它 driver：`git -c filter.<name>.clean=cat -c filter.<name>.smudge=cat -c filter.<name>.required=false`；
  - `filter.<name>.process` 也中和；
  - 被中和的路径在结果标 `unsupported`，不声称恢复。
- `trust_filters=true`：
  - 允许项目自定义 filter；
  - 建点/回滚前写审计（项目、driver 列表、操作者）；
  - UI 持续显示“本项目已信任自定义 filter”提示。
- 建点与回滚使用**同一策略**，避免 clean/smudge 不对称。
- 所有 filter 子进程受统一超时（现有 120s）与输出上限约束。

### 5.6 LFS

- 建点：
  - 工作区是真实内容 → D+ 直接存 raw（自包含）；
  - 工作区是 pointer → 记录 `lfs_pending`，不盲目存 pointer 为内容。
- 回滚：
  1. `checkpoint_raw_files` 有真实内容 → 直接写；
  2. 否则本机 LFS 对象存在 → `git lfs smudge`；
  3. 否则允许 lazy fetch → `git lfs fetch --include=<path>` 后 smudge；
  4. 仍失败 → `unsupported` + 原因。
- 网络请求设置独立超时与审计；不因单文件失败中断整个回滚。

### 5.7 回滚写入

- 目标路径解析：拒绝绝对路径、`..`、symlink/junction 父目录逃逸。
- 目标为目录、目标是文件：明确失败，不 `shutil.move` 塞进目录。
- 原子写：在 `dest.parent` 创建临时文件 → `os.replace`；同卷原子，跨卷不再直接 `copy2` 到目标。
- 只读目标：先清只读位，替换后按目标 mode 恢复。
- 模式：tree/raw 的 `100644/100755` 恢复；未跟踪 raw 存 mode。
- 大小写冲突：检测同一物理文件的写/删冲突，删操作跳过并报告。
- 长路径：Windows `\\?\`；保留名/尾随点空格标 `unsupported`。
- 元数据顺序：内容 → ADS → 硬链接 → mtime → ACL（ACL 最后，避免中途拒绝写入）。

### 5.8 元数据（Tier）

- Tier 1：内容 + 执行位（默认）。
- Tier 2：+ 空目录 + mtime。
- Tier 3：+ ACL + ADS + 硬链接（仅同机 NTFS）。
- 采集：
  - 空目录：`os.walk` 记录 `kind=dir`；
  - mtime：`st_mtime_ns`；
  - ACL：`GetNamedSecurityInfo`/`SetNamedSecurityInfo` 或 `icacls` 导出 SDDL；
  - ADS：`FindFirstStreamW`/`FindNextStreamW`，流内容进 CAS；
  - 硬链接：`GetFileInformationByHandle`（Windows）/`st_dev+st_ino`（POSIX），记录 `link_group`。
- 恢复：
  - 逐项 best-effort，失败写 `unsupported` 列表；
  - 跨机器/远程：ACL/ADS/硬链接降级为 unsupported，仅内容+执行位+空目录。
- 安全：ACL 恢复可能改变访问权限；仅管理员/项目 owner 可开启 Tier 3，并审计。
- 设备镜像协议需扩展 `stat/streams/acl/link` 能力；未扩展前 client 项目自动降级 Tier 2。

### 5.9 黑名单

- 内置默认（用户给定 + 现有 NOISE_GLOBS）：
  ```text
  *.exe *.dll *.dylib *.test *.out go.work build/
  __pycache__/ *.py[cod] .pytest_cache/ .ruff_cache/ *.egg-info/
  node_modules/ .next/ out/
  .idea/ .vscode/ *.swp *.swo *~
  ```
- 项目 `extra_blacklist` 追加。
- 作用范围：
  - 未跟踪/ignored：直接排除，不进 CAS；
  - 已跟踪：**不排除**，但 `git ls-files` 与黑名单有交集时阻止建点。
- 阻止结果：
  - `CheckpointRecord(state=failed, error_code=tracked_blacklisted, error=前 N 条路径)`
  - 不写 tree/CAS；网关落失败节点；
  - 项目级警告 `checkpoint_health.tracked_blacklisted` 不可关闭；
  - 每回合失败点保留（用户选择），前端合并展示“原因相同”的连续失败点，避免刷屏。
- 消除：路径不再出现在 `git ls-files`（`git rm --cached` + `.gitignore`、移出或删除）。

## 6. 网关设计

### 6.1 上报

`POST /v1/internal/checkpoints` 新增：

```json
{
  "lane": {"repo_key": "...", "branch_name": "...", "detached_sha": "", "head_before": "...", "head_after": "..."},
  "segment_hint": 0,
  "trigger": "pre_turn",
  "exactness": "selective",
  "tracked_blacklisted": ["node_modules/x.js"],
  "raw_files": [{"path": "...", "sha256": "...", "mode": "100755", "size": 123}],
  "fs_metadata": [{"path": "...", "kind": "file", "mode": 420, "mtime_ns": 0, "acl_sha256": "", "ads": [], "link_group": ""}],
  "config_fingerprint": {"core.autocrlf": "true", "core.eol": "native"}
}
```

网关职责：

1. 归属查询（同现有）；
2. lane `find-or-create`；
3. 计算 `segment_id`：
   - 上一个节点同 lane → 同 segment；
   - 不同 lane 或 `branch_changed` → `segment_id+1`，插入 transition；
4. `parent_node_id` = 同 lane 上一节点；跨 lane 时写 transition；
5. 事务内写主记录 + untracked + raw + fs_metadata；
6. 失败点（`tracked_blacklisted` / `branch_changed`）不写清单，只写状态。

### 6.2 查询

`GET /v1/session-map/projects/{id}/checkpoints`

响应扩展：

```json
{
  "checkpoints": [...],
  "lanes": [{"id","branch_name","detached_sha","head_sha","node_count"}],
  "transitions": [{"from","to","kind","from_branch","to_branch","detected_by"}],
  "health": {"tracked_blacklisted": ["..."], "can_checkpoint": false},
  "stats": {...}
}
```

- 支持 `lane_id`、`trigger`、`since` 过滤；
- 默认按 `created_at DESC`，节点上限 200，提供 `before` 游标分页。

### 6.3 回滚

现有 `POST /v1/checkpoints/{id}/restore` 扩展：

- 请求：
  ```json
  {
    "mode": "direct|switch|force",
    "stash_dirty": true,
    "allow_delete": false,
    "paths": null
  }
  ```
- `direct`：同 lane 才允许；
- `switch`：
  1. 检查目标 branch/head；
  2. 工作区脏且 `stash_dirty` → `git stash push -u -m "chiron: before restore <id>"`；
  3. `git switch <branch>`；分支已删 → `git switch --detach <head_sha>`；
  4. 重新校验 tree/raw 可读；
  5. 调引擎 restore；
  6. 停留目标分支；
- `force`：仅高级，结果 `mixed_branch=true`，UI 二次确认；
- 预检端点：
  `POST /v1/checkpoints/{id}/preflight` → `{checkpoint_branch, current_branch, checkpoint_head, current_head, clean, action_required, lanes}`。
- 回滚继续持有项目写锁、活跃 run 检查、Git 操作中检查与审计。

### 6.4 暂存区

新增：

```text
POST /v1/checkpoints/{id}/index
  { "action": "reset|stage", "paths": ["..."] }
GET  /v1/checkpoints/{id}/index-patch
```

- 执行前 `git diff --cached --binary -- <paths>` 存 CAS，生成下载 token；
- `reset`：`git reset -- <paths>`；
- `stage`：`git add -- <paths>`；
- 项目锁 + 审计；
- 结果返回新 `index_stale`。

### 6.5 设置与健康

```text
GET/PATCH /v1/session-map/projects/{id}/checkpoint-settings
GET       /v1/session-map/projects/{id}/checkpoint-health
```

- `checkpoint-health` 现算：`git ls-files` ∩ 黑名单；
- 不可关闭警告数据源；
- `can_checkpoint=false` 时建点接口返回 `tracked_blacklisted`。

### 6.6 GC / retention

- 引用集合扩展：
  - `checkpoint_untracked.sha256`
  - `checkpoint_raw_files.sha256`
  - `checkpoint_fs_metadata.acl_sha256`
  - `checkpoint_fs_metadata.ads_manifest[].sha256`
  - index patch CAS
- 删除节点时级联删 raw/fs/transitions；refs 按现有 prune。
- Lane 无节点且超过保留期可清理（可选）。

## 7. 前端设计

### 7.1 时间线

- 泳道：每个 lane 一列/一段，标题 `branch · head短sha`；detached 显示 `detached @sha`。
- 节点：kind/trigger 图标；失败态红色；`detected_switch` 虚线边。
- 跨分支 turn：`turn N · segment 0/1` + “本回合跨分支”徽标。
- 当前 branch 泳道默认展开，其余折叠。
- 保留刷新按钮；支持游标加载更多。

### 7.2 黑名单警告

- 项目/工作台顶部不可关闭横幅：
  > N 个已跟踪文件命中内置黑名单，检查点已暂停。请 `git rm --cached <path>` 并加入 `.gitignore`，或移出项目。
- 展示前 5 条路径 + “查看全部”；
- 自动消失条件：后端 health 为空；
- 每次阻止建点落失败节点；连续同因失败在 UI 合并为一条“连续 N 次未保护”。

### 7.3 回滚对话框

- 同 lane：现有确认 + 预回滚备份说明。
- 跨 lane：
  - 展示目标分支/HEAD、当前分支/HEAD；
  - 工作区脏 → “先 stash 当前改动”勾选（默认开）；
  - 主按钮“切换到 A 并回滚”；次按钮“取消”；
  - 高级折叠：“仅覆盖当前工作区（会混合分支）”；
- 分支已删：提示将 detached 到 `head_sha`；
- 进度：stash → switch → restore → index 状态。

### 7.4 暂存区结果

- 结果区新增“暂存区”块：
  - 保留暂存区（默认）
  - 取消这些路径的暂存
  - 把回滚结果加入暂存
  - “以后整点回滚都这样处理” + 项目设置
- 改 index 前提示“已备份 patch”，提供下载；
- `index_stale` 路径可展开。

## 8. 迁移与发布

### 8.1 迁移版本

- `0022_checkpoint_lanes.py`
  - 新表；
  - `project_checkpoints` 扩列；
  - 回填 lanes/trigger/head_before/head_after；
  - 索引。
- `0023_checkpoint_raw_metadata.py`（可合并到 0022，建议拆分便于回滚）
  - `checkpoint_raw_files`
  - `checkpoint_fs_metadata`
  - `project_checkpoint_settings`

### 8.2 发布顺序

1. 先发布迁移（旧代码兼容：新列有默认值，旧写入不填）。
2. 发布网关：兼容旧引擎（缺 lane/segment/raw 时按 legacy 处理）。
3. 发布引擎：开始上报 lane/segment/D+。
4. 发布前端：泳道/警告/回滚对话框。
5. 打开 feature flag `checkpoint_v2`（默认按 workspace 灰度）。

### 8.3 回滚

- 关闭 flag 后前端回旧时间线；
- 旧引擎/网关回滚不影响已写新表；
- Down migration 删除新表/列，raw/fs 数据丢失（文档明确）；
- refs/CAS 清理仍走现有 GC。

## 9. 测试计划

### 9.1 Python

- sparse：cone 外修改被捕获；缺失 cone 外条目不被记删除；老 Git 无 `--sparse` 回退。
- unborn HEAD：已暂存文件进 tree。
- 黑名单：tracked 命中阻止建点；untracked/ignored 排除；警告消除条件。
- D+：filter/working-tree-encoding/ident/LFS 路径 raw；普通文件仍 tree。
- 分支：before/after 变化 → failed/retry；pre A/post B 两节点。
- filter：LFS 允许、其它中和；信任开关；超时。
- 回滚：只读、跨卷、类型变化、symlink/junction、大小写、长路径。
- 元数据：空目录/mtime/ACL/ADS/硬链接（Windows CI 条件跳过）。

### 9.2 Go

- ingest lane/segment/transition 计算；
- 冲突/重复/事务；
- preflight/switch restore/stash/detach；
- index reset/stage + patch + 审计；
- health/blacklist；
- GC 引用集合扩展；
- migration 回填。

### 9.3 前端

- 泳道渲染、跨分支徽标、transition 边；
- 黑名单横幅不可关闭、自动消失；
- 跨分支回滚对话框、stash 勾选；
- index 三选一 + 记住偏好 + patch 下载。

### 9.4 E2E

- 回合中外部切分支 → pre A/post B；
- 快照期间切分支 → failed 重试；
- 同分支回滚；
- 跨分支引导切换 + stash；
- tracked blacklist 阻止 + 修复后恢复；
- D+ 敏感文件 raw 回滚。

## 10. 风险与开放问题

| 风险 | 缓解 |
|---|---|
| ACL/ADS/硬链接 API 依赖与权限 | Tier 3 仅 Windows 本机、管理员开启、best-effort、审计 |
| 跨机器元数据无意义 | 自动降级 Tier 2，标 unsupported |
| D+ 敏感路径识别不全 | target tree attrs + info/global attrs；`check-attr --source` 兼容 |
| 外部写文件导致快照不一致 | before/after 检测；项目锁仅覆盖 Chiron 操作；必要时提示 |
| Filter 命令执行安全 | 默认只允许 LFS；项目信任开关 + 审计 + 超时 |
| LFS lazy fetch 慢/失败 | 单文件超时、结果 unsupported、不阻塞其它文件 |
| 黑名单阻止建点导致项目无保护 | 项目横幅强制可见 + 每回合失败点 + 修复指引 |
| D+ raw 存储增长 | 仅 filter/encoding/ident/LFS；大小限制；GC 引用 |
| 泳道 UI 复杂 | 默认折叠非当前分支；节点上限 200 + 游标分页 |
| 老检查点 exactness=legacy | UI 明确“按当前 Git 配置回滚”，不承诺逐字节 |

## 11. 验收标准

- 分支切换后时间线不再出现“一个 turn 一对点”的错误语义；pre A / post B 分属两个 lane/segment。
- 快照期间分支变化不会产生混合节点。
- sparse 仓库 cone 外修改可回滚；缺失 cone 外文件不被误删。
- 空仓库已暂存文件可回滚。
- LFS/filter/encoding 敏感文件按 D+ 策略回滚；失败原因可解释。
- tracked 黑名单命中时无法建点，项目横幅不可关闭，修复后自动消失。
- 跨分支回滚走引导切换；脏工作区先 stash；不默认产生混合状态。
- 回滚后暂存区问题可显式处理，改 index 前有 patch 备份。
- Tier 3 元数据在同机 NTFS 下 best-effort；跨机器明确降级。

## 12. 实施进度（Phase 1）

已完成：

- 迁移 `0022_checkpoint_lanes.py`：lanes/transitions/raw/fs/settings 表、`project_checkpoints` 扩列、老数据回填（lane/trigger/parent/head）。
- 引擎：快照前后读取 `branch/head`；不一致返回 `state=failed`、`error_code=branch_changed`；记录 trigger/head_before/head_after/branch_before/after/branch_changed/exactness。
- 网关 ingest：lane find-or-create、segment 推导、parent_node_id、跨 lane transition、branch_changed（仅同一 turn 内）。
- 网关 list：返回 `lanes`/`transitions`；节点包含 lane/segment/trigger/parent/branch/head 字段。
- 网关 restore：`mode=switch` + `stash_dirty`；工作区脏时 stash、分支已删时 detach；新增 `POST /v1/checkpoints/{cid}/preflight`。
- 前端：时间线按 lane 分泳道、跨分支切换提示、`branch_changed` 徽标；回滚前调用 preflight，跨 lane 弹“切换并回滚”。
- 测试：引擎 branch_changed、Go lane/transition id、前端泳道分组。

与设计稿的偏差：

- lane id 使用 MD5（与迁移 SQL 的 `md5(concat_ws(...))` 对齐），不是 SHA-256。
- `trigger` 仍保留 `pre_turn/post_turn/pre_restore`；跨分支信息由 `branch_changed` + transition 表达，未单独落 `detected_switch` trigger。
- `project_checkpoints.branch_before` 未落列（当前用 `head_before` + `branch_from` 表达）；如需审计快照前后分支，可再加列。
- 黑名单阻止/health、D+ raw、filter 信任、index 操作、ACL/ADS/硬链接、分页尚未实施（Phase 2–4）。

### Phase 2 进展（部分）

已完成：

- **Sparse checkout**：新增 `git sparse-checkout check-rules` 判定 cone 外路径；只对工作区实际存在的 cone 外已跟踪文件执行 `git add --sparse`，缺失文件保持 HEAD 内容，不会被记成删除。
- **空仓库**：无 HEAD 时 `_staged_added_paths` 返回 index 全部条目，首次提交前的已暂存文件会进 tree。
- **只读 / 跨卷写**：回滚改为目标同目录临时文件 + `os.replace`；替换前清只读位；不再用跨盘 `shutil.move`。
- **黑名单**：内置黑名单（构建产物/依赖/IDE/临时文件）+ ignored 文件纳入 CAS；已跟踪命中黑名单时阻止建点，返回 `error_code=tracked_blacklisted`。
- **Health**：新增 `GET /v1/session-map/projects/{id}/checkpoint-health`；前端不可关闭横幅列出命中路径，路径不再被 `git ls-files` 跟踪后自动消失。
- **D+ raw**：建点时用目标 tree 的 attributes 识别 `filter`/`working-tree-encoding`/`ident`，把工作区原始字节写入 CAS 与 `checkpoint_raw_files`；回滚优先写 raw，tree diff 与 raw diff 合并；预览同样按 raw 比较；LFS pointer 不存 raw。
- **GC**：引用集合并入 `checkpoint_raw_files.sha256`。
- **回滚尊重 sparse**：cone 外目标路径不写（写了也会被 `git sparse-checkout reapply` 删掉），预览与回滚结果都返回 `sparse_skipped`。
- **D+ 配置重放**：建点记录 `core.autocrlf/core.eol/core.safecrlf`（迁移 0023 `project_checkpoints.git_config`，经 ingest 落库）；回滚用 `git -c` 重放，用户改过 EOL 设置后回滚字节仍与建点时刻一致。
- **Filter 信任**：共享 git guard 默认中和所有仓库 filter；恢复路径显式恢复受信任 driver 的真实命令（`lfs` 永远信任，项目 `trust_filters=true` 时全部信任），其余继续置空。`restore` 返回 `filters_neutralized`。
- **LFS lazy fetch**：smudge 失败且目标 blob 是 LFS 指针时，尝试 `git lfs fetch --include=<path>` 后重试一次；成功记入 `lfs_fetched`，失败保留原始错误并逐文件报告。

尚未完成（Phase 2 剩余）：

- `project_checkpoint_settings` 的读写 API / 前端设置页：`trust_filters`、`index_mode`、`extra_blacklist`、`metadata_tier` 目前只能直接改库（回滚已按 `trust_filters` 生效）。
- `ignored` 文件的额外黑名单配置（`extra_blacklist`）尚未接到引擎；当前只有内置列表。
- 跨卷/只读已修，但“快照期间外部写”仍只能 before/after 检测，没有文件系统快照。

### Phase 3 进展（部分）

已完成：

- **引擎 `POST /v1/checkpoints/index`**：`mode=stage|reset` + `paths`；先用 `git diff --cached --binary --no-ext-diff` 导出旧暂存补丁（`--relative` 统一项目根口径），再 `git add --sparse` 或 `git reset --`；返回 `done`/`failed`/`patch_bytes`/`patch_text`（超过 2 MB 只回报大小）。
- **网关 `POST /v1/checkpoints/{cid}/index`**：与回滚同一套归属校验、client 设备写权限、活跃 run 阻断、项目 Git 写锁、merge/rebase 检查；只转发白名单字段并写审计 `checkpoint.index`。
- **前端**：回滚结果里 `index_stale` 非空时给出「同步暂存区到快照 / 丢弃暂存改动」两个动作（默认仍是不动）；服务端提前导出的补丁可下载为 `chiron-index-backup.patch`。

- **项目偏好 API/UI**：`GET/PUT /v1/session-map/projects/{id}/checkpoint-settings`；前端折叠面板可设置 `index_mode`（每次询问/自动同步/自动丢弃）与 `trust_filters`。回滚完成时按 `index_mode` 自动执行索引动作（补丁仍会导出）。
- **游标分页**：列表端点支持 `cursor`（`created_at|seq|id` 行比较，tie-break 与 ORDER BY 一致）与 `limit`；响应带 `has_more`/`next_cursor`，前端「加载更早的还原点」追加而非替换。

- **补丁留存与下载**：补丁按 `patches/<checkpoint_id>/<sha256>` 落盘（内容寻址、按检查点分目录，避免"知道摘要就能读"）；`POST /v1/checkpoints/patch`（内部）+ `GET /v1/checkpoints/{cid}/index-patch/{sha}`（归属校验）取回；超过 2 MB 时前端凭 `patch_sha` 下载。GC 按保留期回收补丁（不入引用集合，过期即删）。
- **项目偏好接入引擎**：异步上报成功后按会话反查 `project_checkpoint_settings`，把 `extra_blacklist`/`metadata_tier` 预热到 `state_dir/project-settings/<root-hash>.json`；同步建点路径读取缓存：额外黑名单同时作用于未跟踪排除与"已跟踪命中即阻止建点"。

### Phase 4 进展（部分）

已完成：

- **文件系统元数据**：`checkpoint_fs_metadata` 按层级采集与恢复 ——
  - 层级 1（默认）：空目录；
  - 层级 2：再加 mode/mtime；
  - 层级 3：再加硬链接分组与 Windows ADS（流内容进 CAS）。
  建点只 stat 快照内路径；回滚最后应用元数据（空目录 → 硬链接 → mtime/ADS），硬链接用"同目录临时链接 + `os.replace`"避免"删了没链上"的窗口。
- **上报/落库**：hooks 上报 `fs_metadata`，网关在同一事务内整体替换 `checkpoint_fs_metadata`。
- **ACL**（层级 3）：Windows 用 ctypes 调 `GetNamedSecurityInfoW` 取安全描述符（owner/group/DACL）自相对二进制、POSIX 读 `system.posix_acl_access` xattr；字节写进 CAS，`acl_sha256` 即摘要。回滚用 `SetFileSecurityW` / `os.setxattr` 写回；无权限/不支持都只记入 `metadata_failed`，不影响内容恢复。
- **设备镜像元数据协议**：设备 `walk` 条目新增可选 `meta{mtime_ns,mode}`；新建镜像时把设备 mtime/mode 落到镜像并存入 `<project>.meta.json` 基线；回写阶段对"内容未变但元数据变了"的文件发 `setmeta` op（旧代理返回 unsupported，只记一次 debug，不发内容、不覆盖数据）。设备元数据为空时不进入该阶段，避免对旧代理刷无用 RPC。

尚未完成（Phase 4 剩余）：

- 跨机器降级策略的显式提示（哪些元数据在目标机器上无法复现）。
- 设备侧 ACL/硬链接：需要设备代理支持读取安全描述符与建链接，当前协议只传 mtime/mode。
- 设置页的其它入口（目前只在还原点面板内）。
