$ErrorActionPreference = 'Stop'

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Error "Administrator rights required: reopen PowerShell as Administrator and run this script again."
    exit 1
}

$feature = 'Client-ProjFS'
Write-Host "== Querying $feature =="
$state = (Get-WindowsOptionalFeature -Online -FeatureName $feature).State
Write-Host "Current state: $state"

if ($state -ne 'Enabled') {
    Write-Host "== Enabling $feature =="
    $result = Enable-WindowsOptionalFeature -Online -FeatureName $feature -All -NoRestart
    Write-Host "Result: RestartNeeded=$($result.RestartNeeded)"
} else {
    Write-Host "Already enabled, nothing to change."
}

$dll = Join-Path $env:SystemRoot 'System32\ProjectedFSLib.dll'
if (Test-Path $dll) {
    Write-Host "OK: $dll is present - engine probe will report projfs=true"
} else {
    Write-Host "Not ready: $dll does not exist yet. Reboot first if RestartNeeded=True, then verify again."
    Write-Host "Verify with: Test-Path $dll"
}
