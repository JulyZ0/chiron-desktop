# fetch-capability-assets.ps1
#
# Collect the optional capability payloads (chromium / cua-driver / pageindex-service)
# and stage them as release attachments, so the app can install them from the
# "latest stable GitHub release" at runtime (see internal/shell/capabilities/releaseasset.go).
#
# Design notes:
#   - ASCII only on purpose: the repo requires a UTF-8 BOM for any .ps1 that
#     contains non-ASCII, and a missing BOM breaks PowerShell 5.1 parsing.
#     Keeping this file ASCII avoids that class of failure entirely.
#   - The script never downloads the Chiron app itself; it only stages payloads.
#   - A payload that cannot be produced is reported and skipped: the release must
#     still go out (fail_on_unmatched_files=false), and the app falls back to
#     offline import for that capability.
#
# Output: dist/capability-assets/<name>-<os>-<arch>.zip + dist/capability-assets/index.json

[CmdletBinding()]
param(
  [string]$OutDir = 'dist/capability-assets',
  [string]$OsName = 'windows',
  [string]$Arch = 'amd64',
  [string]$RepoRoot = (Get-Location).Path,
  # Upstream sources for the payloads. Override for mirrors / internal builds.
  [string]$CuaDriverRepo = 'trycua/cua',
  [string]$PlaywrightRevision = 'chromium-1140',
  # Skip work when a previous run already staged everything (actions/cache hit).
  [switch]$Force
)

$ErrorActionPreference = 'Stop'

# Cache-aware: the CI job caches dist/capability-assets keyed on this script's
# content. When the index is already there we do nothing, so a cache hit costs
# a second instead of re-downloading hundreds of megabytes.
$existingIndex = Join-Path $OutDir 'index.json'
if ((Test-Path $existingIndex) -and (-not $Force)) {
  Write-Host "capability assets already staged at $OutDir (cache hit); use -Force to refresh"
  exit 0
}

New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
$Staging = Join-Path ([System.IO.Path]::GetTempPath()) ("chiron-cap-assets-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $Staging | Out-Null

$produced = @()
$skipped = @()

function Write-Section([string]$text) {
  Write-Host ""
  Write-Host "== $text =="
}

function New-Zip([string]$sourceDir, [string]$name) {
  $zip = Join-Path $OutDir ($name + '.zip')
  if (Test-Path $zip) { Remove-Item $zip -Force }
  Compress-Archive -Path (Join-Path $sourceDir '*') -DestinationPath $zip -CompressionLevel Optimal
  return $zip
}

function Get-LatestStableAssetUrl([string]$repo, [string]$assetPattern) {
  # GitHub /releases/latest already excludes drafts and prereleases.
  $headers = @{
    'Accept'     = 'application/vnd.github+json'
    'User-Agent' = 'chiron-release-pipeline'
  }
  $token = $env:GITHUB_TOKEN
  if ($token) { $headers['Authorization'] = "Bearer $token" }

  $release = Invoke-RestMethod -Uri "https://api.github.com/repos/$repo/releases/latest" `
    -Headers $headers -TimeoutSec 60
  if ($release.draft -or $release.prerelease) {
    throw "$repo latest release is not stable ($($release.tag_name))"
  }
  $asset = $release.assets | Where-Object { $_.name -like $assetPattern } | Select-Object -First 1
  if (-not $asset) {
    throw "$repo $($release.tag_name) has no asset matching '$assetPattern'"
  }
  return @{ Url = $asset.browser_download_url; Tag = $release.tag_name; Name = $asset.name }
}

# ---------- cua-driver ----------
Write-Section 'cua-driver'
try {
  # Windows payload only for now; other platforms are added when they ship assets.
  $match = Get-LatestStableAssetUrl -repo $CuaDriverRepo -assetPattern '*windows*'
  $target = Join-Path $Staging 'cua-driver'
  New-Item -ItemType Directory -Force -Path $target | Out-Null
  $download = Join-Path $Staging $match.Name
  Write-Host "downloading $($match.Url)"
  Invoke-WebRequest -Uri $match.Url -OutFile $download -TimeoutSec 900
  $extract = Join-Path $target 'extracted'
  if ($download -like '*.zip') {
    Expand-Archive -Path $download -DestinationPath $extract -Force
    # Flatten: the app expects resources/bin/cua-driver.exe
    $bin = Join-Path $target 'bin'
    New-Item -ItemType Directory -Force -Path $bin | Out-Null
    $exe = Get-ChildItem -Path $extract -Recurse -Filter 'cua-driver*.exe' | Select-Object -First 1
    if (-not $exe) { throw "no cua-driver*.exe inside $($match.Name)" }
    Copy-Item $exe.FullName (Join-Path $bin 'cua-driver.exe') -Force
    $produced += New-Zip -sourceDir $target -name "cua-driver-$OsName-$Arch"
    Write-Host "staged from $($match.Tag)"
  } else {
    throw "unsupported asset type: $($match.Name)"
  }
} catch {
  $skipped += "cua-driver: $($_.Exception.Message)"
}

# ---------- chromium ----------
Write-Section 'chromium'
try {
  # Playwright publishes a versioned index; pick the win64 build for the pinned revision.
  $indexUrl = "https://raw.githubusercontent.com/microsoft/playwright/v1.49.0/browser.json"
  Write-Host "probing $indexUrl"
  $index = Invoke-RestMethod -Uri $indexUrl -TimeoutSec 60
  $entry = $index.browsers | Where-Object { $_.name -eq 'chromium' } | Select-Object -First 1
  if (-not $entry) { throw 'playwright browser.json has no chromium entry' }
  $revision = $entry.revision
  $zipUrl = "https://playwright.azureedge.net/builds/chromium/$revision/chromium-win64.zip"
  $download = Join-Path $Staging 'chromium.zip'
  Write-Host "downloading $zipUrl"
  Invoke-WebRequest -Uri $zipUrl -OutFile $download -TimeoutSec 1800
  $target = Join-Path $Staging 'chromium'
  New-Item -ItemType Directory -Force -Path $target | Out-Null
  Expand-Archive -Path $download -DestinationPath $target -Force
  $produced += New-Zip -sourceDir $target -name "chromium-$OsName-$Arch"
  Write-Host "staged revision $revision (requested $PlaywrightRevision)"
} catch {
  $skipped += "chromium: $($_.Exception.Message)"
}

# ---------- pageindex-service ----------
Write-Section 'pageindex-service'
try {
  $source = Join-Path $RepoRoot 'pageindex-service'
  if (-not (Test-Path $source)) {
    throw "pageindex-service/ not present in the workspace (it is excluded from the installer by contract, but may still be staged as a release attachment)"
  }
  $target = Join-Path $Staging 'pageindex'
  New-Item -ItemType Directory -Force -Path $target | Out-Null
  Copy-Item $source (Join-Path $target 'pageindex-service') -Recurse -Force
  $produced += New-Zip -sourceDir $target -name "pageindex-service-$OsName-$Arch"
  Write-Host 'staged from workspace'
} catch {
  $skipped += "pageindex-service: $($_.Exception.Message)"
}

# ---------- index ----------
$index = @{
  os      = $OsName
  arch    = $Arch
  assets  = @($produced | ForEach-Object { Split-Path $_ -Leaf })
  skipped = @($skipped)
  builtAt = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
}
$index | ConvertTo-Json -Depth 5 | Out-File -FilePath (Join-Path $OutDir 'index.json') -Encoding utf8

Write-Section 'summary'
foreach ($item in $produced) { Write-Host "produced: $item" }
foreach ($item in $skipped) { Write-Host "skipped : $item" }

if ($produced.Count -eq 0) {
  Write-Warning 'no capability payloads were produced; the release will ship without them'
}
