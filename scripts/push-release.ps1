#!/usr/bin/env pwsh
# 推送发布提交与标签（V0.261211.01）。
#
# 为什么需要脚本而不是直接 `git push`：当前凭据对目标仓库没有写权限，
# push 返回 403。这里用**临时 token** 推送一次，不写进 git config、
# 不落盘，避免把凭据留在仓库配置里。
#
# 用法：
#   $env:GITHUB_TOKEN = '<有 repo 写权限的 PAT>'
#   powershell -NoProfile -File scripts/push-release.ps1
#
# 重跑 release（远端已有同名标签、需要改指向）：
#   powershell -NoProfile -File scripts/push-release.ps1 -MoveTag
#   -MoveTag 会覆盖线上 Release 的 tag 指向，所以只在"旧标签是坏的"时用。
#
# 参数：-Tag 标签名 / -Branch 分支（默认当前分支）/ -Remote（默认 origin）/ -MoveTag

param(
    [string]$Tag = 'V0.261211.01',
    [string]$Branch = '',
    [string]$Remote = 'origin',
    [switch]$MoveTag
)

$ErrorActionPreference = 'Stop'

$token = $env:GITHUB_TOKEN
if (-not $token) { $token = $env:GH_TOKEN }
if (-not $token) {
    Write-Host '::error::未找到 GITHUB_TOKEN / GH_TOKEN'
    Write-Host '请先设置一个对目标仓库有写权限的 PAT：'
    Write-Host "  `$env:GITHUB_TOKEN = 'ghp_...'"
    exit 1
}

if (-not $Branch) {
    $Branch = (git rev-parse --abbrev-ref HEAD).Trim()
    if ($Branch -eq 'HEAD') {
        Write-Host '::error::当前处于 detached HEAD，请用 -Branch 指定分支'
        exit 1
    }
}

$remoteUrl = (git remote get-url $Remote).Trim()
# 不用正则解析 remote：`[^/]` 这类字符类在 PowerShell 的 if 条件里
# 会被解析器当成类型名（`"[" 后面缺少类型名称`），改字符串切分最稳。
$prefix = 'https://github.com/'
if (-not $remoteUrl.StartsWith($prefix)) {
    Write-Host "::error::只支持 github https remote，当前：$remoteUrl"
    exit 1
}
$rest = $remoteUrl.Substring($prefix.Length)
if ($rest.EndsWith('.git')) {
    $rest = $rest.Substring(0, $rest.Length - 4)
}
$parts = $rest.Split('/')
if ($parts.Length -lt 2) {
    Write-Host "::error::remote 路径不完整：$remoteUrl"
    exit 1
}
$owner = $parts[0]
$repo = $parts[1]
$authUrl = "https://x-access-token:$token@github.com/$owner/$repo.git"

Write-Host "推送分支 $Branch 到 $owner/$repo"
git push $authUrl "refs/heads/${Branch}:refs/heads/${Branch}"
if ($LASTEXITCODE -ne 0) {
    Write-Host '::error::分支推送失败'
    exit $LASTEXITCODE
}

Write-Host "推送标签 $Tag"
$tagRef = "refs/tags/${Tag}:refs/tags/${Tag}"
if ($MoveTag) {
    Write-Host '（-MoveTag：允许覆盖远端同名标签）'
    git push --force $authUrl $tagRef
} else {
    git push $authUrl $tagRef
}
if ($LASTEXITCODE -ne 0) {
    Write-Host '::error::标签推送失败'
    Write-Host '若远端已有同名标签且需要改指向（重跑 release 的常见情形），加 -MoveTag 重试。'
    exit $LASTEXITCODE
}

Write-Host '完成。检查 Actions：'
Write-Host "  https://github.com/$owner/$repo/actions"
Write-Host '要在 Release 上附加运行时二进制，先在仓库变量里设 PUBLISH_RUNTIMES=true 再重跑 workflow。'
