# 下载 Windows 安装包需要的两个二进制依赖：PostgreSQL 与 Redis。
#
# 为什么需要它：`package-windows.ps1` 要求 `-PGDir`（含 bin\initdb.exe）与
# `-RedisDir`（含 redis-server.exe），而这两个二进制都不进仓库（PG 解包后 53 MB）。
# 仓库里没有它们，CI 就打不出安装包——这正是之前 release 只发一个 exe 的原因。
#
# 用法：
#   powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/fetch-web-deps.ps1
#   → 产出 tmp/web-deps/pg 与 tmp/web-deps/redis，路径打印在最后两行
#
# 本地已有二进制时跳过下载（不联网也能验证打包链路）：
#   ... -PGSource <已有 pg 目录> -RedisSource <已有 redis 目录>
#
# 版本与 sha256：sha256 留空表示"首次运行只计算并打印"，把打印值填回常量即可锁定。
# 这是刻意的渐进硬化——先让流水线跑通，再锁字节。

param(
    [string]$OutDir = 'tmp/web-deps',
    [string]$PGVersion = '18.6-1',
    [string]$PGUrl = '',
    [string]$PGSha256 = '',
    [string]$RedisVersion = '5.0.14.1',
    [string]$RedisUrl = '',
    [string]$RedisSha256 = '',
    [string]$PGSource = '',
    [string]$RedisSource = ''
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

$stage = Join-Path $repoRoot $OutDir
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
    $extract = Join-Path $stage 'pg-extract'
    if (Test-Path $extract) { Remove-Item $extract -Recurse -Force }
    Write-Host '[fetch] 解包 PostgreSQL'
    Expand-Archive -Path $zip -DestinationPath $extract -Force
    $found = Find-DirContaining $extract 'bin\initdb.exe'
    if (-not $found) { Fail "解包里找不到 bin\initdb.exe：$extract" }
    if (Test-Path $pgTarget) { Remove-Item $pgTarget -Recurse -Force }
    Move-Item $found $pgTarget
    Remove-Item $extract -Recurse -Force -ErrorAction SilentlyContinue
} else {
    Write-Host "[fetch] 复用已解包的 PG：$pgTarget"
}
if (-not (Test-Path (Join-Path $pgTarget 'bin\initdb.exe'))) {
    Fail "PG 目录不完整（缺 bin\initdb.exe）：$pgTarget"
}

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
    $extract = Join-Path $stage 'redis-extract'
    if (Test-Path $extract) { Remove-Item $extract -Recurse -Force }
    Write-Host '[fetch] 解包 Redis'
    Expand-Archive -Path $zip -DestinationPath $extract -Force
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

Write-Host ''
Write-Host "[fetch] PG=$pgTarget"
Write-Host "[fetch] Redis=$redisTarget"
