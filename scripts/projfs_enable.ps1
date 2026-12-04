# 启用 Windows Projected File System（ProjFS）—— P3 PoC 的前置条件
#
# 用法（**必须**在管理员 PowerShell 里跑）：
#   powershell -ExecutionPolicy Bypass -File scripts\projfs_enable.ps1
#
# 为什么需要它：ProjFS 是 Windows 的**可选功能**，默认不安装；
# `%SystemRoot%\System32\ProjectedFSLib.dll` 不存在时，任何 provider（包括
# 未来的零拷贝影子实现）都无法加载 —— 引擎侧 `app/shadow/clone.py::projfs_available`
# 就是靠这个 DLL 判断"能不能用"。
#
# 启用后可能需要重启；之后跑 `python-engine` 的 `clone.projfs_available()` 应返回 True。
# 是否真的要做零拷贝影子，取决于 docs/plan.md 里的 PF-1 决策 —— 在此之前只保留
# 能力探测，四条门禁不预先验证。

$ErrorActionPreference = 'Stop'

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Error "需要管理员权限：请以管理员身份打开 PowerShell 后重跑本脚本。"
    exit 1
}

$feature = 'Client-ProjFS'
Write-Host "== 查询 $feature =="
$state = (Get-WindowsOptionalFeature -Online -FeatureName $feature).State
Write-Host "当前状态: $state"

if ($state -ne 'Enabled') {
    Write-Host "== 启用 $feature =="
    $result = Enable-WindowsOptionalFeature -Online -FeatureName $feature -All -NoRestart
    Write-Host "返回: $($result.RestartNeeded) 需要重启"
} else {
    Write-Host "已启用，无需变更"
}

$dll = Join-Path $env:SystemRoot 'System32\ProjectedFSLib.dll'
if (Test-Path $dll) {
    Write-Host "OK: $dll 已就绪 —— 引擎探测会返回 projfs=true，可以进入 PoC 门禁"
} else {
    Write-Host "未就绪: $dll 还不存在。若上面提示需要重启，请重启后再验证。"
    Write-Host "验证命令: Test-Path $dll"
}
