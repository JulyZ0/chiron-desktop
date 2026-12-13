# 装配 Windows 安装包（内含 PostgreSQL 与 Redis）。
#
# 用法（在仓库根执行）：
#   powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/package-windows.ps1
#
# 需要：
#   makensis（scoop install nsis）
#   cmd/chiron-desktop/bin/chiron-desktop.exe（先跑 wails3 task build:release）
#   PostgreSQL 二进制目录（见 -PGDir / CHIRON_PG_PACK_DIR；形如 pginstall，含 bin/share/lib）
#   Redis 二进制目录（见 -RedisDir / CHIRON_REDIS_PACK_DIR；含 redis-server.exe）
#   ripgrep 目录（见 -RgDir / CHIRON_RG_PACK_DIR；含 rg.exe，可由 fetch-web-deps.ps1 下载）
#   Scoop 资源目录（见 -ScoopDepsDir；含 scoop-vendor.zip / mingit.zip / 7zr.exe，
#   由 fetch-web-deps.ps1 生成）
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
    [string]$RgDir = $env:CHIRON_RG_PACK_DIR,
    [string]$ScoopDepsDir = $env:CHIRON_SCOOP_DEPS_DIR,
    [string]$RuntimeIndex = $env:CHIRON_RUNTIME_INDEX,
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
    $RedisDir = $env:CHIRON_REDIS_PACK_DIR
}
if (-not $RedisDir) {
    Fail "Redis 二进制目录未指定。用 -RedisDir 或 CHIRON_REDIS_PACK_DIR 指定（需含 redis-server.exe/redis-cli.exe）。"
}
foreach ($rel in @('redis-server.exe', 'redis-cli.exe')) {
    if (-not (Test-Path (Join-Path $RedisDir $rel))) {
        Fail "Redis 目录不完整（缺 $rel）：$RedisDir"
    }
}
if (-not $RgDir) {
    $RgDir = Join-Path $repoRoot 'tmp\web-deps\rg'
}
if (-not (Test-Path (Join-Path $RgDir 'rg.exe'))) {
    Fail ("ripgrep 目录不完整（缺 rg.exe）：$RgDir。" +
          "先跑 cmd/chiron-desktop/scripts/fetch-web-deps.ps1，或用 -RgDir / CHIRON_RG_PACK_DIR 指定。")
}

# Scoop 依赖管理资源：缺任意一样，真实安装包里「初始化」都会失败，
# 所以这里与 PG/Redis 同级硬失败，而不是运行时才暴露 scoop.vendor_missing。
if (-not $ScoopDepsDir) {
    $ScoopDepsDir = Join-Path $repoRoot 'tmp\web-deps\scoop'
}
$scoopFiles = @('scoop-vendor.zip', 'mingit.zip', '7zr.exe')
foreach ($file in $scoopFiles) {
    if (-not (Test-Path (Join-Path $ScoopDepsDir $file))) {
        Fail ("Scoop 资源不完整（缺 $file）：$ScoopDepsDir。" +
              "先跑 cmd/chiron-desktop/scripts/fetch-web-deps.ps1，或用 -ScoopDepsDir 指定。")
    }
}
Add-Type -AssemblyName System.IO.Compression.FileSystem
function Assert-ZipContains($zipPath, [string[]]$entries, $label) {
    $archive = [System.IO.Compression.ZipFile]::OpenRead($zipPath)
    try {
        # Compress-Archive 在 Windows PowerShell 5.1 里可能用反斜杠作条目分隔符。
        $names = @($archive.Entries | ForEach-Object { $_.FullName -replace '\\', '/' })
        foreach ($entry in $entries) {
            if (-not ($names -contains $entry)) {
                Fail "$label 缺少 $entry：$zipPath"
            }
        }
    } finally {
        $archive.Dispose()
    }
}
Assert-ZipContains (Join-Path $ScoopDepsDir 'scoop-vendor.zip') @('scoop.ps1', 'lib/core.ps1', 'libexec/scoop-bucket.ps1') 'Scoop vendor'
$mingitZip = Join-Path $ScoopDepsDir 'mingit.zip'
$mingitArchive = [System.IO.Compression.ZipFile]::OpenRead($mingitZip)
try {
    $mingitNames = @($mingitArchive.Entries | ForEach-Object { $_.FullName -replace '\\', '/' })
    if (-not ($mingitNames -contains 'cmd/git.exe') -and -not ($mingitNames -contains 'bin/git.exe')) {
        Fail "MinGit zip 里找不到 cmd/git.exe 或 bin/git.exe：$mingitZip"
    }
} finally {
    $mingitArchive.Dispose()
}
if ((Get-Item (Join-Path $ScoopDepsDir '7zr.exe')).Length -lt 100KB) {
    Fail "7zr.exe 体积异常：$ScoopDepsDir\7zr.exe"
}

# ---------- 1.5 Python 侧排除（P7-5 收口） ----------
#
# Python 引擎、随包 Python 运行时、uv、desktop-local 引导器与 pageindex-service
# 都已从仓库/打包流程移除。`-GoOnly` 现在只是兼容开关：安装包**始终**是纯 Go。
# 知识库检索改为可选外部服务，由用户自行部署 pageindex-service 并在设置里填端点。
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
if ($GoOnly) {
    Write-Host "[package] -GoOnly 已默认：安装包始终不含 Python 侧内容" -ForegroundColor Yellow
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

# 自检：载荷里**不允许**出现任何 Python 侧目录。
# 放在装配末尾而不是开头：读完所有同步语句之后再验，防止后面又加回来。
foreach ($dir in $PythonSideDirs) {
    $leaked = Join-Path $res $dir
    if (Test-Path $leaked) {
        Fail "载荷里不该有 $dir（实际存在：$leaked）"
    }
}
Write-Host "[package] 自检通过：载荷不含 $($PythonSideDirs -join ', ')" -ForegroundColor Green
Sync-Tree $RedisDir (Join-Path $res 'redis')

# ripgrep 随包：grep_files 的快速路径；运行时探测不到时自动回退内置扫描。
$binRes = Join-Path $res 'bin'
New-Item -ItemType Directory -Force -Path $binRes | Out-Null
Copy-Item (Join-Path $RgDir 'rg.exe') (Join-Path $binRes 'rg.exe') -Force
Write-Host '[package] 已内置 ripgrep：resources\bin\rg.exe' -ForegroundColor Green

# Scoop 依赖管理：vendor 本体 + MinGit + 7zr。运行时 bootstrap 从这里取，
# 由 internal/scoop 解包到 <dataDir>\scoop，不写用户 PATH / HKCU。
$scoopRes = Join-Path $res 'scoop'
New-Item -ItemType Directory -Force -Path $scoopRes | Out-Null
foreach ($file in $scoopFiles) {
    Copy-Item (Join-Path $ScoopDepsDir $file) (Join-Path $scoopRes $file) -Force
}
Write-Host '[package] 已内置 Scoop 资源：resources\scoop\{scoop-vendor.zip,mingit.zip,7zr.exe}' -ForegroundColor Green

# 二进制契约：记录随包 PG/Redis/ripgrep 的 SHA256 与大小，运行时启动前校验。
# 清单必须与 internal/shell/stack 的校验范围一致（PG 四件套 + Redis 两件 + rg）。
$lockFiles = @(
    'pg/bin/initdb.exe', 'pg/bin/postgres.exe', 'pg/bin/pg_ctl.exe', 'pg/bin/pg_isready.exe',
    'redis/redis-server.exe', 'redis/redis-cli.exe', 'bin/rg.exe'
) | Where-Object { Test-Path (Join-Path $res $_) }
if (-not $lockFiles) { Fail '二进制契约：resources 下没有可记录的 PG/Redis/ripgrep 文件' }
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

# 运行时清单：管理页与 execute_python 的受管运行时依赖它。
# 来源优先级：-RuntimeIndex > dist/runtimes/index.json。
# 缺失不阻断打包，但明确告警——客户端会返回 runtime.index_unavailable，
# 而不是悄悄回落到系统解释器。
$runtimeIndexPath = $RuntimeIndex
if (-not $runtimeIndexPath) {
    $candidate = Join-Path $repoRoot 'dist\runtimes\index.json'
    if (Test-Path $candidate) { $runtimeIndexPath = $candidate }
}
if ($runtimeIndexPath) {
    if (-not (Test-Path $runtimeIndexPath)) {
        Fail "运行时清单不存在：$runtimeIndexPath"
    }
    $runtimeRes = Join-Path $res 'runtimes'
    New-Item -ItemType Directory -Force -Path $runtimeRes | Out-Null
    Copy-Item $runtimeIndexPath (Join-Path $runtimeRes 'index.json') -Force
    Write-Host '[package] 已内置运行时清单：resources\runtimes\index.json' -ForegroundColor Green
} else {
    Write-Warning ('未提供 runtimes/index.json：管理页会显示 runtime.index_unavailable，' +
                   'execute_python 回落系统解释器。用 -RuntimeIndex 或 CHIRON_RUNTIME_INDEX 指定。')
}

# ---------- 3. 编译安装包 ----------

# 安装程序/卸载程序图标：installer.nsi 的 Icon / UninstallIcon / MUI_ICON。
# 传绝对路径而不是让 .nsi 猜相对目录 —— makensis 是按当前工作目录解析相对路径的，
# 而本脚本用 Push-Location 把 cwd 切到了 build/，两边一错位就会打进错的文件或直接报错。
$appIcon = Join-Path $repoRoot 'assets\appicon\appicon.ico'
if (-not (Test-Path $appIcon)) {
    Fail "缺少安装包图标 $appIcon（assets/appicon/ 应随仓库分发）。"
}

New-Item -ItemType Directory -Force -Path $outDir | Out-Null
$outFile = Join-Path $outDir ("Chiron-Desktop-Setup-{0}.exe" -f $Version)
$nsi = Join-Path $desktopDir 'build\installer.nsi'
Push-Location (Split-Path -Parent $nsi)
try {
    makensis "/DSTAGE=$stage" "/DOUTFILE=$outFile" "/DAPPVERSION=$Version" "/DAPPICON=$appIcon" $nsi
    if ($LASTEXITCODE -ne 0) { Fail "makensis 失败（$LASTEXITCODE）" }
} finally {
    Pop-Location
}

$sizeMB = [math]::Round((Get-Item $outFile).Length / 1MB, 1)
$stageMB = [math]::Round(((Get-ChildItem $stage -Recurse -File | Measure-Object Length -Sum).Sum) / 1MB, 1)
Write-Host ("package-windows: {0}（载荷 {1} MB，安装包 {2} MB）" -f $outFile, $stageMB, $sizeMB)
