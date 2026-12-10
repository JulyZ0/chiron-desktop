#!/usr/bin/env pwsh
# 推送发布提交与标签（V0.261211.01）。
#
# 为什么需要脚本而不是直接 `git push`：当前凭据（Windows 凭据管理器里的账号）
# 对目标仓库没有写权限，push 返回 403。这里用**临时 token** 推送一次，
# 不写进 git config、不落盘，避免把凭据留在仓库配置里。
#
# 用法：
#   $env:GITHUB_TOKEN = '<有 repo 写权限的 PAT>'
#   powershell -NoProfile -File scripts/push-release.ps1
#
# 可选参数：
#   -Tag V0.261211.01   -Branch faster   -Remote origin

param(
    [string]$Tag = 'V0.261211.01',
    [string]$Branch = '',
    [string]$Remote = 'origin'
)

$ErrorActionPreference = 'Stop'

$token = $env:GITHUB_TOKEN
if (-not $token) { $token = $env:GH_TOKEN }
if (-not $token) {
    Write-Host '::error::未找到 GITHUB_TOKEN / GH_TOKEN'
    Write-Host '请先设置一个对目标仓库有写权限的 PAT：'
    Write-Host '  $env:GITHUB_TOKEN = ''ghp_...'''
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
if ($remoteUrl -notmatch '^https://github\.com/([^/]+)/([^/]+?)(\.git)?$') {
    Write-Host "::error::只支持 github https remote，当前：$remoteUrl"
    exit 1
}
$owner = $Matches[1]
$repo = $Matches[2] -replace '\.git$', ''
$authUrl = "https://x-access-token:$token@github.com/$owner/$repo.git"

Write-Host "推送分支 $Branch → $owner/$repo"
# 用临时 URL 推送：命令退出后 token 不会留在任何配置里
git push $authUrl "refs/heads/${Branch}:refs/heads/${Branch}"
if ($LASTEXITCODE -ne 0) {
    Write-Host '::error::分支推送失败'
    exit $LASTEXITCODE
}

Write-Host "推送标签 $Tag"
git push $authUrl "refs/tags/${Tag}:refs/tags/${Tag}"
if ($LASTEXITCODE -ne 0) {
    # 标签已存在时用 --force 覆盖是危险动作，这里只提示，不自动重试
    Write-Host "::error::标签推送失败（若远端已存在同名标签，请确认后手工处理）"
    exit $LASTEXITCODE
}

Write-Host '完成。检查 Actions：'
Write-Host "  https://github.com/$owner/$repo/actions"
Write-Host '若要在 Release 上附加运行时二进制，先在仓库变量里设 PUBLISH_RUNTIMES=true 再重跑 workflow。'
