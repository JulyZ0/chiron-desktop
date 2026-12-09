[CmdletBinding()]
param(
    [string]$Path,
    [ValidateSet('Auto', 'Sign', 'Verify')]
    [string]$Mode = 'Auto',
    [string]$CertificateFile,
    [string]$CertificatePassword,
    [string]$TimeStampServer = 'http://timestamp.digicert.com',
    [string]$SignTool
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest

$RepoRoot = if ($PSScriptRoot) { Split-Path -Parent $PSScriptRoot } else {
    Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
}

function Write-Step([string]$Message) { Write-Host "==> $Message" -ForegroundColor Cyan }
function Write-Ok([string]$Message) { Write-Host "  ok   $Message" -ForegroundColor Green }
function Write-Skip([string]$Message) { Write-Host "  skip $Message" -ForegroundColor Yellow }
function Write-Bad([string]$Message) { Write-Host "  FAIL $Message" -ForegroundColor Red }

function Get-EnvOrNull([string]$Name) {
    $value = [Environment]::GetEnvironmentVariable($Name)
    if ([string]::IsNullOrWhiteSpace($value)) { return $null }
    return $value
}

if (-not $Path) { $Path = Join-Path $RepoRoot 'frontend-vue\release' }

if (Test-Path -LiteralPath $Path -PathType Container) {
    $targets = @(Get-ChildItem -LiteralPath $Path -Filter '*.exe' -File -ErrorAction SilentlyContinue)
    if ($targets.Count -eq 0) {
        Write-Bad "$Path contains no *.exe - the build may have produced nothing, or the output dir is not the default release/"
        exit 2
    }
} elseif (Test-Path -LiteralPath $Path -PathType Leaf) {
    $targets = @(Get-Item -LiteralPath $Path)
} else {
    Write-Bad "path does not exist: $Path"
    exit 2
}

function Resolve-SignTool {
    if ($SignTool) {
        if (-not (Test-Path -LiteralPath $SignTool -PathType Leaf)) { return $null }
        return $SignTool
    }
    $onPath = Get-Command 'signtool.exe' -ErrorAction SilentlyContinue
    if ($onPath) { return $onPath.Source }

    $kits = @('ProgramFiles(x86)', 'ProgramFiles') |
        ForEach-Object { Get-EnvOrNull $_ } |
        ForEach-Object { Join-Path $_ 'Windows Kits\10\bin' } |
        Where-Object { Test-Path -LiteralPath $_ }

    foreach ($root in $kits) {
        $found = Get-ChildItem -LiteralPath $root -Directory -ErrorAction SilentlyContinue |
            Sort-Object Name -Descending |
            ForEach-Object {
                $candidate = Join-Path $_.FullName 'x64\signtool.exe'
                if (Test-Path -LiteralPath $candidate -PathType Leaf) { $candidate }
            } |
            Select-Object -First 1
        if ($found) { return $found }
    }
    return $null
}

$tempCert = $null

function Test-CertificateConfigured {
    $link = $CertificateFile
    if (-not $link) { $link = Get-EnvOrNull 'WIN_CSC_LINK' }
    return [bool]$link
}

function Resolve-Certificate {
    $link = $CertificateFile
    if (-not $link) { $link = Get-EnvOrNull 'WIN_CSC_LINK' }
    if (-not $link) { return $null }

    if (Test-Path -LiteralPath $link -PathType Leaf) { return $link }

    try {
        $bytes = [Convert]::FromBase64String($link.Trim())
    } catch {
        Write-Bad "WIN_CSC_LINK is neither an existing file nor valid base64"
        return $null
    }
    $script:tempCert = Join-Path ([System.IO.Path]::GetTempPath()) ("chiron-codesign-" + [guid]::NewGuid().ToString('N') + ".pfx")
    [System.IO.File]::WriteAllBytes($script:tempCert, $bytes)
    Write-Step "certificate came from base64 - written to a temp file (deleted when the script exits)"
    return $script:tempCert
}

function Resolve-CertificatePassword {
    if ($CertificatePassword) { return $CertificatePassword }
    $fromEnv = Get-EnvOrNull 'WIN_CSC_KEY_PASSWORD'
    if ($fromEnv) { return $fromEnv }
    return $null
}

function Test-SignedFile([string]$FilePath, [string]$Tool) {
    $result = @{ IsSigned = $false; HasTimestamp = $false; Detail = '' }

    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $verify = & $Tool verify /pa /v $FilePath 2>&1 | Out-String
        $exitCode = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $previous
    }

    if ($exitCode -ne 0) {
        $result.Detail = ($verify -split "`r?`n" | Where-Object { $_.Trim() } | Select-Object -First 3) -join ' | '
        if (-not $result.Detail) { $result.Detail = 'signtool verify exited non-zero' }
        return $result
    }
    $result.IsSigned = $true

    if ($verify -match '(?i)timestamp|\u65F6\u95F4\u6233') {
        $result.HasTimestamp = $true
    }
    return $result
}

$tool = Resolve-SignTool
if (-not $tool) {
    $hint = 'signtool.exe not found: install the Windows SDK (with Signing Tools), or pass an absolute path via -SignTool'
    if ($Mode -eq 'Verify') { Write-Bad $hint; exit 2 }
    if ($Mode -eq 'Sign') { Write-Bad $hint; exit 2 }
    if (-not (Test-CertificateConfigured)) {
        Write-Skip "no certificate and no signtool - skipping signing (Auto mode does not block the build)"
        exit 0
    }
    Write-Bad $hint
    exit 2
}

$cert = $null
if ($Mode -ne 'Verify') {
    $cert = Resolve-Certificate
    if (-not $cert) {
        if (Test-CertificateConfigured) {
            Write-Bad "WIN_CSC_LINK is set but yields no usable certificate (neither an existing file nor valid base64)"
            exit 2
        }
        switch ($Mode) {
            'Sign' {
                Write-Bad "Sign mode but no certificate: set WIN_CSC_LINK (.pfx path or base64) + WIN_CSC_KEY_PASSWORD, or pass -CertificateFile"
                exit 2
            }
            default {
                Write-Skip "no certificate configured (WIN_CSC_LINK unset) - skipping signing, build continues"
                Write-Host "        see docs/release-signing.md for how to enable signing" -ForegroundColor DarkGray
                exit 0
            }
        }
    }
}

$failures = 0

foreach ($file in $targets) {
    $name = $file.Name
    Write-Step "$name"

    if ($Mode -eq 'Verify') {
        $state = Test-SignedFile $file.FullName $tool
        if (-not $state.IsSigned) {
            Write-Bad "not signed, or signature invalid: $($state.Detail)"
            $failures++
            continue
        }
        if (-not $state.HasTimestamp) {
            Write-Bad "signature valid but **NO timestamp** - it stops working once the certificate expires and auto-update will fail"
            $failures++
            continue
        }
        Write-Ok "signed, timestamp valid"
        continue
    }

    $before = Test-SignedFile $file.FullName $tool
    if ($before.IsSigned -and $before.HasTimestamp) {
        Write-Skip "already carries a valid signature and timestamp - no re-sign needed"
        continue
    }

    $signArgs = @(
        'sign', '/fd', 'sha256'
        '/tr', $TimeStampServer, '/td', 'sha256'
        '/f', $cert
    )
    $certPassword = Resolve-CertificatePassword
    if ($certPassword) { $signArgs += @('/p', $certPassword) }
    $signArgs += $file.FullName

    $signExit = 0
    $previous = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        & $tool @signArgs 2>&1 | Out-Host
        $signExit = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $previous
    }

    if ($signExit -ne 0) {
        Write-Bad "signtool sign exited with code $signExit"
        $failures++
        continue
    }

    $after = Test-SignedFile $file.FullName $tool
    if (-not $after.IsSigned) {
        Write-Bad "verification failed after signing: $($after.Detail)"
        $failures++
        continue
    }
    if (-not $after.HasTimestamp) {
        Write-Bad "signed, but the timestamp is missing (TSA $TimeStampServer may be unreachable)"
        $failures++
        continue
    }
    Write-Ok "signed and verified OK (timestamp included)"
}

if ($Mode -ne 'Verify' -and $failures -eq 0) {
    $yaml = Join-Path $RepoRoot 'frontend-vue\release\latest.yml'
    if (Test-Path -LiteralPath $yaml -PathType Leaf) {
        Write-Host ""
        Write-Host "NOTE: latest.yml exists. If this run signed a package AFTER it was built, its sha512 no" -ForegroundColor Yellow
        Write-Host "      longer matches the installer bytes, and auto-update will fail checksum validation on" -ForegroundColor Yellow
        Write-Host "      user machines. Regenerate latest.yml (simplest: re-run electron-builder with the" -ForegroundColor Yellow
        Write-Host "      certificate so it hashes the files after signing)." -ForegroundColor Yellow
    }
}

if ($script:tempCert -and (Test-Path -LiteralPath $script:tempCert)) {
    Remove-Item -LiteralPath $script:tempCert -Force -ErrorAction SilentlyContinue
}

$summary = "processed $($targets.Count) file(s), $failures failure(s)"
if ($failures -gt 0) { Write-Bad $summary; exit 1 }
Write-Ok $summary
exit 0
