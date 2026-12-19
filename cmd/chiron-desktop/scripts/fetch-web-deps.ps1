# 下载 Windows 安装包需要的二进制依赖：PostgreSQL、Redis、ripgrep，
# 以及 Scoop 依赖管理的随包资源（scoop-vendor.zip / MinGit / 7zr.exe）。
#
# 为什么需要它：`package-windows.ps1` 要求 `-PGDir`（含 bin\initdb.exe）、
# `-RedisDir`（含 redis-server.exe）、`-RgDir`（含 rg.exe）与 `-ScoopDepsDir`
# （含 scoop-vendor.zip / mingit.zip / 7zr.exe），而这些二进制都不进仓库。
# 仓库里没有它们，CI 就打不出安装包，Scoop 功能在真实安装包里也起不来。
#
# 用法：
#   powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/fetch-web-deps.ps1
#   → 产出 tmp/web-deps/pg、redis、rg 与 scoop，路径打印在最后几行
#
# 本地已有二进制时跳过下载（不联网也能验证打包链路）：
#   ... -PGSource <pg 目录> -RedisSource <redis 目录> -RipgrepSource <rg 目录>
#       -ScoopSource <Scoop 源码目录或 zip> -MinGitSource <MinGit 目录或 zip>
#
# 版本与 sha256：sha256 留空表示"首次运行只计算并打印"，把打印值填回常量即可锁定。
# 这是刻意的渐进硬化——先让流水线跑通，再锁字节。
# Scoop 本体跟随 master（上游没有版本化 release）；MinGit 固定版本以保证可复现。

param(
    [string]$OutDir = 'tmp/web-deps',
    [string]$PGVersion = '18.6-1',
    [string]$PGUrl = '',
    [string]$PGSha256 = 'fbe23da234ee31547bf8a36d29dfd81e82b849df2d2b78d2eecb43d360252f8c',
    [string]$RedisVersion = '5.0.14.1',
    [string]$RedisUrl = '',
    [string]$RedisSha256 = '018ea18a35876383cbb5f4cd0258adfc87747cf9d619bce1cf73a2e36f720ccf',
    [string]$RipgrepVersion = '16.0.0',
    [string]$RipgrepUrl = '',
    [string]$RipgrepSha256 = 'f418ae83e63046a94a7b5f3a44bf3a169f66e689164856ecee02547131c73931',
    [string]$ScoopUrl = '',
    [string]$ScoopSha256 = '',
    [string]$MinGitVersion = '2.47.1',
    [string]$MinGitUrl = '',
    [string]$MinGitSha256 = '',
    [string]$PGSource = '',
    [string]$RedisSource = '',
    [string]$RipgrepSource = '',
    [string]$ScoopSource = '',
    [string]$SevenZipUrl = 'https://www.7-zip.org/a/7zr.exe',
    [string]$SevenZipSha256 = '',
    [string]$MinGitSource = ''
)

$ErrorActionPreference = 'Stop'
# 脚本在 cmd/chiron-desktop/scripts 下，往上**四级**才是仓库根
# （scripts → chiron-desktop → cmd → 仓库根）。少一层就会把 cwd 落到
# cmd/chiron-desktop，后面所有 `tmp/...` 相对路径全部找不到。
$repoRoot = Split-Path -Parent (Split-Path -Parent (Split-Path -Parent (Split-Path -Parent $PSCommandPath)))
Set-Location $repoRoot

function Fail($message) { throw "fetch-web-deps: $message" }

if (-not $PGUrl) {
    $PGUrl = "https://get.enterprisedb.com/postgresql/postgresql-$PGVersion-windows-x64-binaries.zip"
}
if (-not $RedisUrl) {
    $RedisUrl = "https://github.com/tporadowski/redis/releases/download/v$RedisVersion/Redis-x64-$RedisVersion.zip"
}
if (-not $RipgrepUrl) {
    $RipgrepUrl = "https://github.com/BurntSushi/ripgrep/releases/download/$RipgrepVersion/ripgrep-$RipgrepVersion-x86_64-pc-windows-msvc.zip"
}
if (-not $ScoopUrl) {
    # Scoop 上游没有版本化 release；vendor 生成后按 sha256 记录实际字节，
    # 需要完全可复现时用 -ScoopSource 指向固定 commit 的源码目录。
    $ScoopUrl = 'https://github.com/ScoopInstaller/Scoop/archive/refs/heads/master.zip'
}
if (-not $MinGitUrl) {
    $MinGitUrl = "https://github.com/git-for-windows/git/releases/download/v$MinGitVersion.windows.1/MinGit-$MinGitVersion-64-bit.zip"
}

$stage = if ([System.IO.Path]::IsPathRooted($OutDir)) { $OutDir } else { Join-Path $repoRoot $OutDir }
New-Item -ItemType Directory -Force -Path $stage | Out-Null

function Get-Archive($url, $target) {
    if (Test-Path $target) {
        Write-Host "[fetch] 复用已下载：$target"
        return
    }
    Write-Host "[fetch] 下载 $url"
    # 大文件（PG 约 343 MB）用 Invoke-WebRequest 会占满内存，改用 HttpClient 流式落盘
    Add-Type -AssemblyName System.Net.Http
    $client = [System.Net.Http.HttpClient]::new()
    $client.Timeout = [TimeSpan]::FromMinutes(20)
    try {
        $response = $client.GetAsync($url, [System.Net.Http.HttpCompletionOption]::ResponseHeadersRead).GetAwaiter().GetResult()
        if (-not $response.IsSuccessStatusCode) {
            Fail "下载失败（$($response.StatusCode)）：$url"
        }
        $stream = $response.Content.ReadAsStreamAsync().GetAwaiter().GetResult()
        $file = [System.IO.File]::Create($target)
        try { $stream.CopyTo($file) } finally { $file.Dispose(); $stream.Dispose() }
    } finally {
        $client.Dispose()
    }
    $size = [math]::Round((Get-Item $target).Length / 1MB, 1)
    Write-Host "[fetch] 完成：$target（$size MB）"
}

function Assert-Sha256($path, $expected, $label) {
    $actual = (Get-FileHash -Path $path -Algorithm SHA256).Hash.ToLower()
    if ($expected) {
        if ($actual -ne $expected.ToLower()) {
            Fail "$label sha256 不符：$actual != $expected"
        }
        Write-Host "[fetch] $label sha256 校验通过"
    } else {
        Write-Host "[fetch] $label sha256 = $actual（未锁定；可填回脚本常量）" -ForegroundColor Yellow
    }
}

# 在解包目录里找含指定文件的子目录（zip 顶层可能多套一层 pgsql/ 或 Redis-x64-x.y.z/）
function Find-DirContaining($root, $relative) {
    if (Test-Path (Join-Path $root $relative)) { return $root }
    foreach ($dir in (Get-ChildItem $root -Directory)) {
        if (Test-Path (Join-Path $dir.FullName $relative)) { return $dir.FullName }
    }
    return ''
}

# ---------- PostgreSQL ----------
$pgTarget = Join-Path $stage 'pg'
if ($PGSource) {
    Write-Host "[fetch] 用现成的 PG 目录：$PGSource"
    if (Test-Path $pgTarget) { Remove-Item $pgTarget -Recurse -Force }
    Copy-Item $PGSource $pgTarget -Recurse -Force
} elseif (-not (Test-Path (Join-Path $pgTarget 'bin\initdb.exe'))) {
    $zip = Join-Path $stage "pg-$PGVersion.zip"
    Get-Archive $PGUrl $zip
    Assert-Sha256 $zip $PGSha256 'PostgreSQL'
    Write-Host '[fetch] 解包 PostgreSQL（只取 bin/lib/share）'
    # 不能用 Expand-Archive：EnterpriseDB 的 zip 里 pgAdmin 那部分路径很深，
    # PowerShell 5.1 的 Expand-Archive 解到一半会抛
    # "Cannot find path ...\pgsql\bin\clusterdb.exe because it does not exist"，
    # 因为它自己的中间清理逻辑在超长路径上失败（实测复现）。
    # 直接读 zip 条目、只解我们要的三个子目录：既绕开超长路径，也省掉
    # pgAdmin / StackBuilder / doc / include / symbols 这些用不上的 200+ MB。
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    # 先解到临时目录，成功了再整体替换。直接往 $pgTarget 写会撞上
    # "The process cannot access the file ... because it is being used by another
    #  process"——Defender 会立刻扫描刚落盘的 .exe，或者上一次失败留下句柄。
    $staging = Join-Path $stage 'pg-new'
    if (Test-Path $staging) { Remove-Item $staging -Recurse -Force -ErrorAction SilentlyContinue }
    New-Item -ItemType Directory -Force -Path $staging | Out-Null
    $pgTarget = $staging
    $archive = [System.IO.Compression.ZipFile]::OpenRead($zip)
    try {
        $wanted = @('bin/', 'lib/', 'share/')
        $entries = $archive.Entries | Where-Object {
            # 条目形如 pgsql/bin/initdb.exe；顶层目录名可能变，所以按"第二段"判断
            $parts = $_.FullName -split '/'
            if ($parts.Count -lt 3) { return $false }
            $sub = $parts[1] + '/'
            return ($wanted -contains $sub) -and ($_.Name -ne '')
        }
        if (-not $entries) { Fail "zip 里找不到 bin/lib/share：$zip" }
        $count = 0
        foreach ($entry in $entries) {
            $parts = $entry.FullName -split '/'
            # 去掉顶层目录（pgsql/），落到 pgTarget 下
            $relative = ($parts[1..($parts.Count - 1)] -join [System.IO.Path]::DirectorySeparatorChar)
            $dest = Join-Path $pgTarget $relative
            $destDir = Split-Path -Parent $dest
            if (-not (Test-Path $destDir)) { New-Item -ItemType Directory -Force -Path $destDir | Out-Null }
            $attempt = 0
            while ($true) {
                try {
                    [System.IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $dest, $true)
                    break
                } catch {
                    # 文件被杀软/索引器短暂占用时重试几次；连续失败才认输
                    $attempt++
                    if ($attempt -ge 4) { throw }
                    Start-Sleep -Milliseconds 250
                }
            }
            $count++
        }
        Write-Host "[fetch] 解出 $count 个文件"
    } finally {
        $archive.Dispose()
    }
    # 整体替换：先把旧的挪开（删不掉就改名，Windows 允许对占用目录改名）
    $pgTarget = Join-Path $stage 'pg'
    if (Test-Path $pgTarget) {
        $trash = Join-Path $stage ("pg-old-" + [guid]::NewGuid().ToString('N').Substring(0, 8))
        try {
            Move-Item $pgTarget $trash -ErrorAction Stop
            Remove-Item $trash -Recurse -Force -ErrorAction SilentlyContinue
        } catch {
            Remove-Item $pgTarget -Recurse -Force -ErrorAction SilentlyContinue
        }
    }
    Move-Item $staging $pgTarget
    $found = $pgTarget
} else {
    Write-Host "[fetch] 复用已解包的 PG：$pgTarget"
}
# **只查 initdb.exe 是不够的**：一次被中断的 Expand-Archive 会留下"只有部分 bin/"的
# 残骸，initdb.exe 在、postgres.exe 和 lib/share 都不在。这种半成品能通过弱校验、
# 被打进安装包，装完就报 `gateway not ready`——因为运行时 LocalPGBinaries 找不到
# postgres.exe，于是判定"内置 PG 缺失"并回退到已删除的 Python 引导器。
# 所以这里把运行时真正需要的四样都验一遍。
$pgRequired = @(
    'bin\initdb.exe',
    'bin\postgres.exe',
    'bin\pg_ctl.exe',
    'bin\pg_isready.exe'
)
foreach ($rel in $pgRequired) {
    if (-not (Test-Path (Join-Path $pgTarget $rel))) {
        Fail "PG 目录不完整（缺 $rel）：$pgTarget"
    }
}
$pgLib = (Get-ChildItem (Join-Path $pgTarget 'lib') -File -ErrorAction SilentlyContinue | Measure-Object).Count
$pgShare = (Get-ChildItem (Join-Path $pgTarget 'share') -Recurse -File -ErrorAction SilentlyContinue | Measure-Object).Count
if ($pgLib -lt 10) { Fail "PG lib/ 不完整（$pgLib 个文件，至少要 10 个）：$pgTarget" }
if ($pgShare -lt 100) { Fail "PG share/ 不完整（$pgShare 个文件，至少要 100 个）：$pgTarget" }
Write-Host "[fetch] PG 完整性通过（lib $pgLib 个 / share $pgShare 个）"

# ---------- Redis ----------
$redisTarget = Join-Path $stage 'redis'
if ($RedisSource) {
    Write-Host "[fetch] 用现成的 Redis 目录：$RedisSource"
    if (Test-Path $redisTarget) { Remove-Item $redisTarget -Recurse -Force }
    Copy-Item $RedisSource $redisTarget -Recurse -Force
} elseif (-not (Test-Path (Join-Path $redisTarget 'redis-server.exe'))) {
    $zip = Join-Path $stage "redis-$RedisVersion.zip"
    Get-Archive $RedisUrl $zip
    Assert-Sha256 $zip $RedisSha256 'Redis'
    Write-Host '[fetch] 解包 Redis'
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $extract = Join-Path $stage 'redis-extract'
    if (Test-Path $extract) { Remove-Item $extract -Recurse -Force }
    [System.IO.Compression.ZipFile]::ExtractToDirectory($zip, $extract)
    $found = Find-DirContaining $extract 'redis-server.exe'
    if (-not $found) { Fail "解包里找不到 redis-server.exe：$extract" }
    if (Test-Path $redisTarget) { Remove-Item $redisTarget -Recurse -Force }
    Move-Item $found $redisTarget
    Remove-Item $extract -Recurse -Force -ErrorAction SilentlyContinue
} else {
    Write-Host "[fetch] 复用已解包的 Redis：$redisTarget"
}
if (-not (Test-Path (Join-Path $redisTarget 'redis-server.exe'))) {
    Fail "Redis 目录不完整（缺 redis-server.exe）：$redisTarget"
}

# ---------- ripgrep ----------
#
# 桌面安装包内置 rg.exe：grep_files 优先用它，找不到时自动回退内置扫描。
# 放在 resources/bin 下，运行时按「可执行文件同目录/resources/bin/rg.exe」探测。
$rgTarget = Join-Path $stage 'rg'
if ($RipgrepSource) {
    Write-Host "[fetch] 用现成的 ripgrep 目录：$RipgrepSource"
    if (Test-Path $rgTarget) { Remove-Item $rgTarget -Recurse -Force }
    Copy-Item $RipgrepSource $rgTarget -Recurse -Force
} elseif (-not (Test-Path (Join-Path $rgTarget 'rg.exe'))) {
    $zip = Join-Path $stage "ripgrep-$RipgrepVersion.zip"
    Get-Archive $RipgrepUrl $zip
    Assert-Sha256 $zip $RipgrepSha256 'ripgrep'
    Write-Host '[fetch] 解包 ripgrep'
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $extract = Join-Path $stage 'rg-extract'
    if (Test-Path $extract) { Remove-Item $extract -Recurse -Force }
    [System.IO.Compression.ZipFile]::ExtractToDirectory($zip, $extract)
    $found = Find-DirContaining $extract 'rg.exe'
    if (-not $found) { Fail "解包里找不到 rg.exe：$extract" }
    if (Test-Path $rgTarget) { Remove-Item $rgTarget -Recurse -Force }
    Move-Item $found $rgTarget
    Remove-Item $extract -Recurse -Force -ErrorAction SilentlyContinue
} else {
    Write-Host "[fetch] 复用已解包的 ripgrep：$rgTarget"
}
if (-not (Test-Path (Join-Path $rgTarget 'rg.exe'))) {
    Fail "ripgrep 目录不完整（缺 rg.exe）：$rgTarget"
}

# ---------- Scoop 依赖管理资源 ----------
#
# 运行时 bootstrap 需要三样东西（internal/scoop/bootstrap.go）：
#   1. scoop-vendor.zip：vendored scoop 本体（顶层 scoop.ps1 + lib/ + support/）
#   2. 7zr.exe：scoop 解压 zip 用，bootstrap 会复制到 <SCOOP>\support\7zip\
#   3. mingit.zip：系统没有 git 时解包到 <SCOOP>\support\git\
# 三者缺一个，管理页的「初始化」就会报 scoop.vendor_missing。
$scoopTarget = Join-Path $stage 'scoop'
New-Item -ItemType Directory -Force -Path $scoopTarget | Out-Null
$vendorZip = Join-Path $scoopTarget 'scoop-vendor.zip'
$sevenZipExe = Join-Path $scoopTarget '7zr.exe'
$mingitZip = Join-Path $scoopTarget 'mingit.zip'

Add-Type -AssemblyName System.IO.Compression.FileSystem

function Test-ZipContains($zipPath, [string[]]$entries) {
    $archive = [System.IO.Compression.ZipFile]::OpenRead($zipPath)
    try {
        $names = @($archive.Entries | ForEach-Object { $_.FullName -replace '\\', '/' })
        foreach ($entry in $entries) {
            if (-not ($names -contains $entry)) { return $false }
        }
        return $true
    } finally {
        $archive.Dispose()
    }
}

function Assert-ZipContains($zipPath, [string[]]$entries, $label) {
    $archive = [System.IO.Compression.ZipFile]::OpenRead($zipPath)
    try {
        # Compress-Archive 在 Windows PowerShell 5.1 里可能用反斜杠作条目分隔符，
        # 统一成 / 再比较，避免自检把合法 zip 判成缺文件。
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

# 1. Scoop 本体。ScoopSource 可以是目录或 zip；目录里允许有 Scoop-master/ 一层。
$scoopSourceDir = ''
if ($ScoopSource) {
    Write-Host "[fetch] 用现成的 Scoop 源码：$ScoopSource"
    if (Test-Path $ScoopSource -PathType Container) {
        $scoopSourceDir = $ScoopSource
    } else {
        $extract = Join-Path $stage 'scoop-src'
        if (Test-Path $extract) { Remove-Item $extract -Recurse -Force }
        [System.IO.Compression.ZipFile]::ExtractToDirectory($ScoopSource, $extract)
        $scoopSourceDir = $extract
    }
} elseif (-not (Test-Path $vendorZip) -or -not (Test-ZipContains $vendorZip @('scoop.ps1', 'lib/core.ps1', 'libexec/scoop-bucket.ps1'))) {
    if (Test-Path $vendorZip) {
        # 旧版 vendor 只打了 lib/bin，没有 libexec；直接复用会让 bucket add 失败。
        Write-Host "[fetch] 已有 vendor 缺少 libexec，重新生成：$vendorZip"
        Remove-Item $vendorZip -Force
    }
    $archivePath = Join-Path $stage 'scoop-master.zip'
    Get-Archive $ScoopUrl $archivePath
    Assert-Sha256 $archivePath $ScoopSha256 'Scoop'
    $extract = Join-Path $stage 'scoop-src'
    if (Test-Path $extract) { Remove-Item $extract -Recurse -Force }
    [System.IO.Compression.ZipFile]::ExtractToDirectory($archivePath, $extract)
    $scoopSourceDir = $extract
} else {
    Write-Host "[fetch] 复用已生成的 Scoop vendor：$vendorZip"
}

if ($scoopSourceDir) {
    # GitHub archive 顶层是 Scoop-master/；其它来源可能是扁平目录。
    # 上游已把入口从根 scoop.ps1 移到 bin/scoop.ps1（根仍保留 lib/schema.json）。
    $root = $scoopSourceDir
    $hasRootEntry = Test-Path (Join-Path $root 'scoop.ps1')
    $hasBinEntry = Test-Path (Join-Path $root 'bin\scoop.ps1')
    if (-not $hasRootEntry -and -not $hasBinEntry) {
        $candidate = Get-ChildItem $root -Directory |
            Where-Object {
                (Test-Path (Join-Path $_.FullName 'scoop.ps1')) -or
                (Test-Path (Join-Path $_.FullName 'bin\scoop.ps1'))
            } |
            Select-Object -First 1
        if (-not $candidate) { Fail "Scoop 源码里找不到 scoop.ps1 或 bin\scoop.ps1：$root" }
        $root = $candidate.FullName
    }
    $build = Join-Path $stage 'scoop-vendor-build'
    if (Test-Path $build) { Remove-Item $build -Recurse -Force }
    New-Item -ItemType Directory -Force -Path $build | Out-Null
    # CHANGELOG.md 是 bin/scoop.ps1 解析 --version 的数据源，必须一起进 vendor。
    # libexec 是 bin/scoop.ps1 分发子命令（bucket/install/...）的脚本目录；
    # 新布局里没有它，连 `scoop bucket add` 都跑不起来。
    foreach ($item in @('lib', 'libexec', 'support', 'schema.json', 'bin', 'CHANGELOG.md')) {
        $from = Join-Path $root $item
        if (Test-Path $from) { Copy-Item $from (Join-Path $build $item) -Recurse -Force }
    }
    if (Test-Path (Join-Path $root 'scoop.ps1')) {
        Copy-Item (Join-Path $root 'scoop.ps1') (Join-Path $build 'scoop.ps1') -Force
    } else {
        # bin/scoop.ps1 用 $PSScriptRoot\..\lib 定位库文件；转发脚本保持该相对路径成立。
        $loader = @(
            '#Requires -Version 5',
            '& "$PSScriptRoot\bin\scoop.ps1" @args',
            'if ($null -ne $LASTEXITCODE) { exit $LASTEXITCODE }'
        )
        Set-Content -Path (Join-Path $build 'scoop.ps1') -Value $loader -Encoding ASCII
    }
    if (-not (Test-Path (Join-Path $build 'scoop.ps1'))) {
        Fail 'vendor 构建失败：缺少 scoop.ps1'
    }
    if (-not (Test-Path (Join-Path $build 'lib\core.ps1'))) {
        Fail 'vendor 构建失败：缺少 lib\core.ps1'
    }
    # Scoop 解压 zip 依赖 support\7zip\7zr.exe。旧版仓库自带该文件；
    # 上游 master 已移除 support/，因此缺失时从 7-Zip 官方下载单文件 7zr.exe。
    $seven = Join-Path $build 'support\7zip\7zr.exe'
    if (Test-Path $seven) {
        Copy-Item $seven $sevenZipExe -Force
    } elseif (-not (Test-Path $sevenZipExe) -or ((Get-Item $sevenZipExe).Length -lt 100KB)) {
        if (Test-Path $sevenZipExe) { Remove-Item $sevenZipExe -Force }
        Get-Archive $SevenZipUrl $sevenZipExe
        Assert-Sha256 $sevenZipExe $SevenZipSha256 '7zr'
    }
    if (Test-Path $vendorZip) { Remove-Item $vendorZip -Force }
    Compress-Archive -Path (Join-Path $build '*') -DestinationPath $vendorZip -CompressionLevel Optimal
    Remove-Item $build -Recurse -Force -ErrorAction SilentlyContinue
    Remove-Item (Join-Path $stage 'scoop-src') -Recurse -Force -ErrorAction SilentlyContinue
}
Assert-ZipContains $vendorZip @('scoop.ps1', 'lib/core.ps1', 'libexec/scoop-bucket.ps1') 'Scoop vendor'
if (-not (Test-Path $sevenZipExe)) { Fail "缺少 7zr.exe：$sevenZipExe" }
$sevenSize = (Get-Item $sevenZipExe).Length
if ($sevenSize -lt 100KB) { Fail "7zr.exe 体积异常（$sevenSize 字节）：$sevenZipExe" }

# 2. MinGit。MinGitSource 可以是 zip 或目录（目录会重新压成 zip）。
if ($MinGitSource) {
    Write-Host "[fetch] 用现成的 MinGit：$MinGitSource"
    if (Test-Path $MinGitSource -PathType Container) {
        $mingitBuild = Join-Path $stage 'mingit-build'
        if (Test-Path $mingitBuild) { Remove-Item $mingitBuild -Recurse -Force }
        Copy-Item $MinGitSource $mingitBuild -Recurse -Force
        if (Test-Path $mingitZip) { Remove-Item $mingitZip -Force }
        Compress-Archive -Path (Join-Path $mingitBuild '*') -DestinationPath $mingitZip -CompressionLevel Optimal
        Remove-Item $mingitBuild -Recurse -Force -ErrorAction SilentlyContinue
    } else {
        Copy-Item $MinGitSource $mingitZip -Force
    }
} elseif (-not (Test-Path $mingitZip)) {
    Get-Archive $MinGitUrl $mingitZip
    Assert-Sha256 $mingitZip $MinGitSha256 'MinGit'
} else {
    Write-Host "[fetch] 复用已下载的 MinGit：$mingitZip"
}
$mingitArchive = [System.IO.Compression.ZipFile]::OpenRead($mingitZip)
try {
    $names = @($mingitArchive.Entries | ForEach-Object { $_.FullName -replace '\\', '/' })
    if (-not ($names -contains 'cmd/git.exe') -and -not ($names -contains 'bin/git.exe')) {
        Fail "MinGit zip 里找不到 cmd/git.exe 或 bin/git.exe：$mingitZip"
    }
} finally {
    $mingitArchive.Dispose()
}
Write-Host "[fetch] Scoop 资源完整（vendor + 7zr + MinGit）"

Write-Host ''
Write-Host "[fetch] PG=$pgTarget"
Write-Host "[fetch] Redis=$redisTarget"
Write-Host "[fetch] ripgrep=$rgTarget"
Write-Host "[fetch] Scoop=$scoopTarget"
