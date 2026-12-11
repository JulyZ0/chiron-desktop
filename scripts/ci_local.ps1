# 本地跑通 CI/CD 全流程
#
# 为什么需要它：`.github/workflows/` 里的步骤只能在推送后才知道结果，
# 一轮"推送→等 CI→看日志"要好几分钟。这个脚本按 workflow 的**同一步骤顺序**
# 在本地执行，失败点当场可见。
#
# 与 CI 的差异只有两处，都是环境差异而非逻辑差异：
#   1. 工具链版本：脚本优先用 tmp/toolchain 下按 CI 版本准备的 node/pnpm
#      （由 tmp/setup_node26.py 准备）。找不到就用系统的。
#   2. 不执行 checkout / Setup Go 这类"准备 runner"的步骤。
#
# 用法：
#   powershell -NoProfile -File scripts/ci_local.ps1                # 全部
#   powershell -NoProfile -File scripts/ci_local.ps1 -SkipWails     # 跳过耗时最长的构建
#   powershell -NoProfile -File scripts/ci_local.ps1 -Only go,docs  # 只跑指定分组
#
# 分组：go / frontend / docs / wails / runtime
#   runtime 用假文件验证 release.yml 的 runtime-assets job（不联网下载二进制）

param(
    [string[]]$Only = @('go', 'frontend', 'docs', 'wails', 'runtime'),
    [switch]$SkipWails
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

# `powershell -File script.ps1 -Only go,docs` 会把整串当一个参数传进来，
# 所以这里要再拆一次；否则分组一个都匹配不上，脚本"什么都没跑"却报成功。
$Only = $Only |
    ForEach-Object { $_ -split ',' } |
    ForEach-Object { $_.Trim() } |
    Where-Object { $_ -ne '' }
if ($SkipWails) { $Only = $Only | Where-Object { $_ -ne 'wails' } }
if (-not $Only) {
    Write-Host '::error::没有要跑的分组（-Only 解析后为空）'
    exit 1
}
Write-Host "分组：$($Only -join ', ')"

# ── 工具链：优先用与 CI 同版本的 ───────────────────────────────────
$toolchain = Join-Path $root 'tmp/toolchain'
$nodeDir = Get-ChildItem -Path $toolchain -Directory -Filter 'node-v26*' -ErrorAction SilentlyContinue |
    Select-Object -First 1
$pnpmDir = Join-Path $toolchain 'pnpm-12'
if ($nodeDir -and (Test-Path (Join-Path $nodeDir.FullName 'node.exe'))) {
    $env:PATH = "$($nodeDir.FullName);$env:PATH"
    Write-Host "使用工具链 node：$($nodeDir.Name)"
} else {
    Write-Host '⚠️  未找到 tmp/toolchain 下的 node，使用系统 node（可能与 CI 不一致）'
}
if (Test-Path (Join-Path $pnpmDir 'pnpm.cmd')) {
    $env:PATH = "$pnpmDir;$env:PATH"
    Write-Host "使用工具链 pnpm：$(Split-Path -Leaf $pnpmDir)"
}

# ── 结果收集 ───────────────────────────────────────────────────────
$script:results = @()

function Invoke-Step {
    param(
        [string]$Group,
        [string]$Name,
        [scriptblock]$Action,
        [switch]$AllowFailure
    )
    $started = Get-Date
    Write-Host ''
    Write-Host "▶ [$Group] $Name" -ForegroundColor Cyan
    $code = 0
    try {
        & $Action
        if ($LASTEXITCODE -ne $null) { $code = $LASTEXITCODE }
    } catch {
        Write-Host "  异常：$($_.Exception.Message)" -ForegroundColor Red
        $code = 1
    }
    $seconds = [math]::Round(((Get-Date) - $started).TotalSeconds, 1)
    if ($code -ne 0 -and -not $AllowFailure) {
        Write-Host "  ✗ 失败（exit $code, ${seconds}s）" -ForegroundColor Red
        $script:results += [pscustomobject]@{ Group = $Group; Step = $Name; OK = $false; Exit = $code; Seconds = $seconds }
        throw "步骤失败：[$Group] $Name"
    }
    $mark = if ($code -eq 0) { '✓' } else { '⚠（允许失败）' }
    Write-Host "  $mark 完成（exit $code, ${seconds}s）" -ForegroundColor $(if ($code -eq 0) { 'Green' } else { 'Yellow' })
    $script:results += [pscustomobject]@{ Group = $Group; Step = $Name; OK = ($code -eq 0); Exit = $code; Seconds = $seconds }
}

# ── go（ci.yml 的 go job + release.yml 的质量门禁）────────────────
if ($Only -contains 'go') {
    Invoke-Step go 'git 换行配置' { git config --global core.autocrlf false }
    Invoke-Step go 'go build ./...' { go build ./... }
    Invoke-Step go 'go vet ./...' { go vet ./... }
    Invoke-Step go 'go test ./internal/... ./cmd/...' {
        $output = go test ./internal/... ./cmd/... -count=1 2>&1 | Out-String
        $output | Write-Host
        # 只认 "FAIL" 行首或 "--- FAIL"，避免把测试里的字符串误判为失败
        if ($output -match '(?m)^(FAIL|--- FAIL)') { $global:LASTEXITCODE = 1 } else { $global:LASTEXITCODE = 0 }
    }
    Invoke-Step go 'gofmt（LF blob 校验）' { python scripts/check_gofmt.py }
    Invoke-Step go 'golangci-lint unused' {
        golangci-lint run --no-config --default=none --enable=unused ./internal/... ./cmd/...
    }
}

# ── frontend（ci.yml 的 frontend job）──────────────────────────────
if ($Only -contains 'frontend') {
    Invoke-Step frontend 'pnpm install --frozen-lockfile' {
        Push-Location frontend-vue
        try { pnpm install --frozen-lockfile } finally { Pop-Location }
    }
    Invoke-Step frontend 'pnpm build' {
        Push-Location frontend-vue
        try { pnpm run build } finally { Pop-Location }
    }
    Invoke-Step frontend 'pnpm test' {
        Push-Location frontend-vue
        try { pnpm run test } finally { Pop-Location }
    }
    Invoke-Step frontend '清理构建副作用' {
        # 插件会真的创建这个目录；不清理它，下次 `git add -A` 就会误提交。
        $junk = Join-Path $root 'frontend-vue/dummy-non-existing-folder'
        if (Test-Path $junk) { Remove-Item -Recurse -Force $junk }
        # public/wasm/model 下的文件被构建覆盖，是**预期**的（仓库里那份是
        # 上一次提交的快照）。这里只提示，不自动 checkout——万一本地有真实改动，
        # 自动还原会把它一起丢掉。
        Push-Location $root
        try {
            $dirty = git status --porcelain frontend-vue/public/wasm/model 2>$null
            if ($dirty) {
                Write-Host '  提示：public/wasm/model 被构建改写（预期）。如需还原：' -ForegroundColor Yellow
                Write-Host '        git checkout -- frontend-vue/public/wasm/model'
            }
        } finally { Pop-Location }
        $global:LASTEXITCODE = 0
    }
}

# ── docs（ci.yml 的 docs job）──────────────────────────────────────
if ($Only -contains 'docs') {
    Invoke-Step docs '文档链接' { python scripts/check_doc_links.py }
    Invoke-Step docs '文档行号引用' { python scripts/check_doc_line_refs.py }
    Invoke-Step docs '注释卫生（不 gate）' { python scripts/check_comment_hygiene.py } -AllowFailure
    Invoke-Step docs '迁移口径（python-engine）' { python scripts/inventory_python_engine_refs.py --check }
    Invoke-Step docs '文本编码（UTF-8/BOM/U+FFFD）' { python scripts/check_text_encoding.py }
}

# ── wails（release.yml 的构建段）───────────────────────────────────
if ($Only -contains 'wails') {
    Invoke-Step wails '准备 embed 目录' {
        $dir = 'cmd/chiron-desktop/dist'
        New-Item -ItemType Directory -Force -Path $dir | Out-Null
        Set-Content -Path (Join-Path $dir '.ci-placeholder') -Value 'ci placeholder'
    }
    Invoke-Step wails '同步前端产物' {
        powershell -NoProfile -ExecutionPolicy Bypass -File cmd/chiron-desktop/scripts/sync-assets.ps1
    }
    Invoke-Step wails 'wails3 build:release' { wails3 task build:release }
    Invoke-Step wails '记录产物' {
        $exe = 'cmd/chiron-desktop/bin/chiron-desktop.exe'
        if (-not (Test-Path $exe)) { throw "产物不存在：$exe" }
        $size = [math]::Round((Get-Item $exe).Length / 1MB, 1)
        Write-Host "  产物：$exe（$size MB）"
    }
}

# ── runtime（release.yml 的 runtime-assets job，用假文件不联网）────
if ($Only -contains 'runtime') {
    $vendor = Join-Path $root 'tmp/ci-runtime-vendor'
    $indexPath = Join-Path $root 'tmp/ci-runtime-index.json'
    Invoke-Step runtime '铺假文件并生成 index' {
        python -c @"
import io, os, sys
sys.path.insert(0, r'$root/scripts')
import build_runtime_index as b
m = b.parse_manifest(b.MANIFEST)
vendor = r'$vendor'
for entry in (m.get('runtimes') or []) + (m.get('components') or []):
    target = os.path.join(vendor, entry['file'].replace('/', os.sep))
    os.makedirs(os.path.dirname(target), exist_ok=True)
    io.open(target, 'wb').write(b'fake-' + entry.get('version','x').encode())
"@
        python scripts/build_runtime_index.py --vendor-dir $vendor --out $indexPath --base-url 'https://example.test/releases/download/v1'
    }
    Invoke-Step runtime 'index 完整性校验应通过' {
        python scripts/check_runtime_index.py $indexPath
    }
    Invoke-Step runtime '破坏后应被拦住（负向验证）' {
        python -c @"
import io, json
path = r'$indexPath'
data = json.load(io.open(path, encoding='utf-8'))
data['runtimes'][0]['sha256'] = 'tooshort'
json.dump(data, io.open(path, 'w', encoding='utf-8'))
"@
        python scripts/check_runtime_index.py $indexPath
        if ($LASTEXITCODE -eq 0) {
            throw 'index.json 被破坏后校验竟然通过——负向验证失败'
        }
        # 负向验证"失败"才是正确结果，这里把退出码改回 0
        $global:LASTEXITCODE = 0
    }
}

# ── 汇总 ───────────────────────────────────────────────────────────
Write-Host ''
Write-Host '════════ 汇总 ════════' -ForegroundColor Cyan
$script:results | Format-Table -AutoSize Group, Step, OK, Seconds
$failed = $script:results | Where-Object { -not $_.OK }
if ($failed) {
    Write-Host "失败 $($failed.Count) 项" -ForegroundColor Red
    exit 1
}
if ($script:results.Count -eq 0) {
    Write-Host '::error::一项都没跑——检查 -Only 分组名' -ForegroundColor Red
    exit 1
}
Write-Host "全部 $($script:results.Count) 项通过" -ForegroundColor Green
