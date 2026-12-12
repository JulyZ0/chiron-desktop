# 装配 Windows 安装包（内含 PostgreSQL 与 Redis）。
#
# 用法（在仓库根执行）：
#   powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1
#
# 需要：
#   makensis（scoop install nsis）
#   cmd/chiron-desktop/bin/chiron-desktop.exe（先跑 wails3 task build:release）
#   PostgreSQL 二进制目录（见 -PGDir / CHIRON_PG_PACK_DIR；形如 pginstall，含 bin/share/lib）
#
# 产物：<repo>/dist/Chiron-Desktop-Setup-<version>.exe
#
# 设计取舍：
#   - 载荷目录固定在 tmp/package/stage（已 gitignore），构建可重复
#   - PG 二进制不进仓库（53 MB），由参数或环境变量指定来源
#   - 每个资源块缺失时**报错而不是跳过**：半个安装包比没有安装包更难查
param(
    [string]$Version = "",
    [string]$PGDir = $env:CHIRON_PG_PACK_DIR,
    [string]$RedisDir = "",
    [switch]$SkipFrontendCheck,
    # 纯 Go 验证包：不带 python-engine / python-runtime / uv（P7-5 第 3 步）
    [switch]$GoOnly
)

$ErrorActionPreference = 'Stop'

# 脚本在 cmd/chiron-desktop/scripts 下，往上四级才是仓库根。
$repoRoot = Split-Path -Parent (Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $PSCommandPath)))
$desktopDir = Join-Path $repoRoot 'cmd\chiron-desktop'
$stage = Join-Path $repoRoot 'tmp\package\stage'
$outDir = Join-Path $repoRoot 'dist'

if (-not $Version) {
    $Version = (Get-Date -Format 'yyyy.MM.dd')
}

function Fail($message) { throw "package-windows: $message" }

# ---------- 1. 前置检查 ----------

if (-not (Get-Command makensis -ErrorAction SilentlyContinue)) {
    Fail ('找不到 makensis（NSIS 编译器）。安装方式：' +
          'Windows 上 `choco install nsis -y` 或 `scoop install nsis`；' +
          '装完如果仍找不到，把安装目录（如 C:\Program Files (x86)\NSIS）加进 PATH。' +
          'CI 里还需要把它写进 GITHUB_PATH，否则下一个 step 仍看不到。')
}
$exe = Join-Path $desktopDir 'bin\chiron-desktop.exe'
if (-not (Test-Path $exe)) {
    Fail "缺少 $exe。先执行：wails3 task build:release"
}
if (-not $SkipFrontendCheck) {
    $distIndex = Join-Path $desktopDir 'dist\index.html'
    if (-not (Test-Path $distIndex)) {
        Fail "缺少 $distIndex。先执行：wails3 task sync-assets（或 build:release，它会带上）"
    }
}
if (-not $PGDir) {
    Fail "PostgreSQL 二进制目录未指定。用 -PGDir 或 CHIRON_PG_PACK_DIR 指定；" + `
         "可从 PyPI 包 embedded_postgres 的 pginstall 目录取，或用官方 zip 解压。"
}
# 逐项校验，**不能只查 initdb.exe**：一次被中断的解包会留下"initdb 在、
# postgres 与 lib/share 不在"的残骸。弱校验会把它打进安装包，装完就报
# `gateway not ready`（运行时 LocalPGBinaries 找不到 postgres.exe → 判定
# 内置 PG 缺失 → 回退到已删除的 Python 引导器）。
foreach ($rel in @('bin\initdb.exe', 'bin\postgres.exe', 'bin\pg_ctl.exe', 'bin\pg_isready.exe')) {
    if (-not (Test-Path (Join-Path $PGDir $rel))) {
        Fail "PostgreSQL 目录不完整（缺 $rel）：$PGDir"
    }
}
$pgLibCount = (Get-ChildItem (Join-Path $PGDir 'lib') -File -ErrorAction SilentlyContinue | Measure-Object).Count
if ($pgLibCount -lt 10) {
    Fail "PostgreSQL lib/ 不完整（$pgLibCount 个文件）：$PGDir"
}
if (-not $RedisDir) {
    $RedisDir = Join-Path $repoRoot 'desktop-local\bin\redis'
}
foreach ($rel in @('redis-server.exe', 'redis-cli.exe')) {
    if (-not (Test-Path (Join-Path $RedisDir $rel))) {
        Fail "Redis 目录不完整（缺 $rel）：$RedisDir"
    }
}

# ---------- 1.5 纯 Go 打包开关（P7-5 第 3 步） ----------
#
# 默认仍打包 Python 侧（存量用户不受影响）；`-GoOnly` 时不带
# python-engine / python-runtime / uv / desktop-local / pageindex-service。
#
# 注意：desktop-local 与 pageindex-service 目前**还不能去掉**——前者是本地栈的
# 引导器，后者是知识库检索服务（按既定决策留在 Python，改由 runtime-python 按需下载）。
# `-GoOnly` 现在只用于**验证"Go 侧能独立起来"**，不是立即发布的形态。

# `-GoOnly` 的排除集合：**全部 Python 侧内容**。
#
# 之前只排除 python-engine / python-runtime / uv，仍带 desktop-local 与
# pageindex-service——那两者即使带上也跑不起来（没有解释器），等于「带了不能用的代码」。
# 现在一并排除，得到**真正不含 Python 源码的安装包**：
#   聊天/工具/检查点/目标续跑/子代理 + 内置 PG/Redis + Go 建库 全部可用
#   知识库检索不可用（需 runtime-python，见 docs/plans.md 依赖矩阵）
# python-engine 已从仓库删除（P7-5），留在列表里仅用于自检
# 「万一它又出现了」——不是期望的同步源。
$PythonSideDirs = @('python-engine', 'python-runtime', 'uv', 'desktop-local', 'pageindex-service')

# ---------- 2. 装配 staging ----------

if (Test-Path $stage) { Remove-Item $stage -Recurse -Force }
New-Item -ItemType Directory -Force -Path $stage, (Join-Path $stage 'resources') | Out-Null
Copy-Item $exe (Join-Path $stage 'chiron-desktop.exe') -Force

function Sync-Tree($source, $target, [string[]]$excludes = @(), [string[]]$fileExcludes = @()) {
    if (-not (Test-Path $source)) { Fail "缺少资源：$source" }
    $args = @($source, $target, '/E', '/NFL', '/NDL', '/NJH', '/NJS', '/NC', '/NS', '/NP')
    if ($excludes.Count -gt 0) { $args += '/XD'; $args += $excludes }
    if ($fileExcludes.Count -gt 0) { $args += '/XF'; $args += $fileExcludes }
    robocopy @args | Out-Null
    if ($LASTEXITCODE -ge 8) { Fail "复制失败（$LASTEXITCODE）：$source -> $target" }
}

$junk = @('.venv', 'venv', '__pycache__', '.pytest_cache', '.ruff_cache', '.mypy_cache',
          '.h8-pytest-tmp', 'node_modules', '.git', '.idea', 'logs', 'data')
$res = Join-Path $stage 'resources'

# P7 收口前仍然随包的 Python 侧（P7-5 删除）
if ($GoOnly) {
    Write-Host "[package] -GoOnly：跳过 $($PythonSideDirs -join ', ')（纯 Go 验证包）" -ForegroundColor Yellow
} else {
    Sync-Tree (Join-Path $repoRoot 'frontend-vue\assets\uv') (Join-Path $res 'uv')
    Sync-Tree (Join-Path $repoRoot 'frontend-vue\assets\python-runtime') (Join-Path $res 'python-runtime')
}
# desktop-local（引导器）与 pageindex-service（知识库检索）：
# 完整包**必须带**；`-GoOnly` 包不带（没有解释器，带上只是死代码）。
if (-not $GoOnly) {
    Sync-Tree (Join-Path $repoRoot 'desktop-local') (Join-Path $res 'desktop-local') $junk '*.pyc'
    Sync-Tree (Join-Path $repoRoot 'pageindex-service') (Join-Path $res 'pageindex-service') $junk '*.pyc'
}
Sync-Tree (Join-Path $repoRoot 'bundled\zcode-plugins') (Join-Path $res 'zcode-plugins')

# 迁移：**只带静态 SQL**（Go 侧建库，见 docs/plans.md §P7-5）。
# `migrations/versions/*.py` 与 `env.py` 属于 Alembic（Python）链，不再随包：
# Go 侧 `internal/db/applyschema.go` 直接执行 sql/*.sql 并读 head.txt 算版本，
# 缺 .py 时会自动回落到 head.txt（ExpectedSchemaHead）。
$migrationsRes = Join-Path $res 'migrations'
New-Item -ItemType Directory -Force -Path $migrationsRes | Out-Null
Sync-Tree (Join-Path $repoRoot 'migrations\sql') (Join-Path $migrationsRes 'sql')

# P7-1：PG 与 Redis 内置
Sync-Tree $PGDir (Join-Path $res 'pg')

# 自检（P7-5 第 3 步）：`-GoOnly` 的载荷里**不允许**出现 Python 侧目录。
# 放在装配末尾而不是开头：读完所有同步语句之后再验，防止后面又加回来。
if ($GoOnly) {
    foreach ($dir in $PythonSideDirs) {
        $leaked = Join-Path $res $dir
        if (Test-Path $leaked) {
            Fail "-GoOnly 载荷里不该有 $dir（实际存在：$leaked）"
        }
    }
    Write-Host "[package] -GoOnly 自检通过：载荷不含 $($PythonSideDirs -join ', ')" -ForegroundColor Green
}
Sync-Tree $RedisDir (Join-Path $res 'redis')

# 二进制契约：记录随包 PG/Redis 的 SHA256 与大小，运行时启动前校验。
# 清单必须与 internal/shell/stack 的校验范围一致（PG 四件套 + Redis 两件）。
$lockFiles = @(
    'pg/bin/initdb.exe', 'pg/bin/postgres.exe', 'pg/bin/pg_ctl.exe', 'pg/bin/pg_isready.exe',
    'redis/redis-server.exe', 'redis/redis-cli.exe'
) | Where-Object { Test-Path (Join-Path $res $_) }
if (-not $lockFiles) { Fail '二进制契约：resources 下没有可记录的 PG/Redis 文件' }
$lock = [ordered]@{ version = 1; files = [ordered]@{} }
foreach ($rel in $lockFiles) {
    $path = Join-Path $res $rel
    $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $path).Hash.ToLowerInvariant()
    $lock.files[$rel.Replace('\', '/')] = [ordered]@{
        sha256 = $hash
        size   = (Get-Item -LiteralPath $path).Length
    }
}
$lockJson = $lock | ConvertTo-Json -Depth 4
$utf8NoBom = New-Object System.Text.UTF8Encoding($false)
[System.IO.File]::WriteAllText((Join-Path $res 'binaries.lock.json'), $lockJson, $utf8NoBom)
Write-Host "[package] 二进制契约：记录 $($lockFiles.Count) 个文件" -ForegroundColor Green

# 按需下载清单（P7-5 之后安装包不带 Python 运行时，用清单换取体积）
# 设置 CHIRON_RUNTIME_PYTHON_MANIFEST=<runtime-python.json> 即会打进 resources。
if ($env:CHIRON_RUNTIME_PYTHON_MANIFEST) {
    $manifestSrc = $env:CHIRON_RUNTIME_PYTHON_MANIFEST
    if (-not (Test-Path $manifestSrc)) { Fail "CHIRON_RUNTIME_PYTHON_MANIFEST 指向的文件不存在：$manifestSrc" }
    $manifestDir = Join-Path $res 'runtime-python'
    New-Item -ItemType Directory -Force -Path $manifestDir | Out-Null
    Copy-Item $manifestSrc (Join-Path $manifestDir 'runtime-python.json') -Force
}

# ---------- 3. 编译安装包 ----------

New-Item -ItemType Directory -Force -Path $outDir | Out-Null
$outFile = Join-Path $outDir ("Chiron-Desktop-Setup-{0}.exe" -f $Version)
$nsi = Join-Path $desktopDir 'build\installer.nsi'
Push-Location (Split-Path -Parent $nsi)
try {
    makensis "/DSTAGE=$stage" "/DOUTFILE=$outFile" "/DAPPVERSION=$Version" $nsi
    if ($LASTEXITCODE -ne 0) { Fail "makensis 失败（$LASTEXITCODE）" }
} finally {
    Pop-Location
}

$sizeMB = [math]::Round((Get-Item $outFile).Length / 1MB, 1)
$stageMB = [math]::Round(((Get-ChildItem $stage -Recurse -File | Measure-Object Length -Sum).Sum) / 1MB, 1)
Write-Host ("package-windows: {0}（载荷 {1} MB，安装包 {2} MB）" -f $outFile, $stageMB, $sizeMB)
