[CmdletBinding()]
param(
    [Parameter(ValueFromRemainingArguments = $true)]
    [string[]]$VerifyArgs
)

$ErrorActionPreference = 'Stop'

$here = Split-Path -Parent $MyInvocation.MyCommand.Path
$lib = Join-Path $here 'verify_after_build_lib.py'

if (-not (Test-Path -LiteralPath $lib -PathType Leaf)) {
    Write-Error "verify-after-build: missing $lib (was only the wrapper copied?)"
    exit 2
}

try {
    [Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false
} catch {
}
$env:PYTHONUTF8 = '1'
$env:PYTHONIOENCODING = 'utf-8'

$pyExe = $null
$pyPrefix = @()
if ($env:CHIRON_VERIFY_PYTHON) {
    $candidate = $env:CHIRON_VERIFY_PYTHON
    & $candidate -c "import sys" *> $null
    if ($LASTEXITCODE -eq 0) { $pyExe = $candidate }
}
if (-not $pyExe) {
    foreach ($name in @('py', 'python', 'python3')) {
        $cmd = Get-Command $name -ErrorAction SilentlyContinue
        if (-not $cmd) { continue }
        if ($name -eq 'py') {
            & $cmd.Source -3 -c "import sys" *> $null
            if ($LASTEXITCODE -eq 0) {
                $pyExe = $cmd.Source
                $pyPrefix = @('-3')
                break
            }
        } else {
            & $cmd.Source -c "import sys" *> $null
            if ($LASTEXITCODE -eq 0) {
                $pyExe = $cmd.Source
                break
            }
        }
    }
}

if (-not $pyExe) {
    Write-Error "verify-after-build: no usable Python 3 found (set CHIRON_VERIFY_PYTHON to an interpreter path)"
    exit 2
}

$forwarded = @()
if ($VerifyArgs) { $forwarded = @($VerifyArgs) }

& $pyExe @pyPrefix $lib @forwarded
exit $LASTEXITCODE
