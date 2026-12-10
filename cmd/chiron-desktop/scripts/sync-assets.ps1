# 把 frontend-vue/dist 同步到 cmd/chiron-desktop/dist（//go:embed all:dist 的源）。
#
# 只做镜像复制，不动 frontend-vue；同步产物不入库（见 cmd/chiron-desktop/.gitignore）。
$ErrorActionPreference = 'Stop'

$desktopDir = Split-Path -Parent $PSScriptRoot          # cmd/chiron-desktop
$repoRoot = Split-Path -Parent (Split-Path -Parent $desktopDir)
$source = Join-Path $repoRoot 'frontend-vue\dist'
$target = Join-Path $desktopDir 'dist'

$sourceIndex = Join-Path $source 'index.html'
if (-not (Test-Path $sourceIndex)) {
    throw "缺少 $sourceIndex。先构建前端产物：cd frontend-vue; npm run build:desktop（桌面模式，vite base 为 './'）。"
}

New-Item -ItemType Directory -Force -Path $target | Out-Null

# /MIR 镜像（含删除陈旧文件），/NFL /NDL /NJH /NJS /NC /NS /NP 保持输出干净。
# 之后删掉 .br/.gz：桌面壳不读预压缩副本（内嵌资源由 WebView2 直接读原文件），
# 只有 HTTP 网关会用到，而网关读的是 frontend-vue/dist。这一步给内嵌产物省下
# 约 16 MB（robocopy 的 /XF 对镜像模式不生效，所以在同步后显式删）。
robocopy $source $target /MIR /NFL /NDL /NJH /NJS /NC /NS /NP | Out-Null
Get-ChildItem $target -Recurse -File -Include '*.br','*.gz','*.map' | Remove-Item -Force -ErrorAction SilentlyContinue
$code = $LASTEXITCODE
# robocopy 退出码：0-7 是成功（有/无复制），>=8 才是失败。
if ($code -ge 8) {
    throw "robocopy 同步失败，退出码 $code（源：$source，目标：$target）"
}

$count = (Get-ChildItem $target -Recurse -File | Measure-Object).Count
Write-Host "sync-assets: $source -> $target ($count files)"
exit 0
