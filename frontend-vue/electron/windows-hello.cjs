const { execFile } = require('node:child_process')

const WINRT_AWAIT_PRELUDE = [
  'Add-Type -AssemblyName System.Runtime.WindowsRuntime',
  '$null = [Windows.Security.Credentials.UI.UserConsentVerifier,Windows.Security.Credentials.UI,ContentType=WindowsRuntime]',
  '$gen = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {',
  "  $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and",
  "  $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation`1'",
  '} | Select-Object -First 1',
  "if (-not $gen) { Write-Output 'Availability=NotSupported'; exit 0 }",
  'function Await-Op($op, [Type]$t) {',
  '  $m = $gen.MakeGenericMethod($t)',
  '  $task = $m.Invoke($null, @($op))',
  '  $task.Wait(60000) | Out-Null',
  '  return $task.Result',
  '}',
].join('\n')

const AVAILABILITY_SCRIPT = `${WINRT_AWAIT_PRELUDE}
$r = Await-Op ([Windows.Security.Credentials.UI.UserConsentVerifier]::CheckAvailabilityAsync()) ([Windows.Security.Credentials.UI.UserConsentVerifierAvailability])
Write-Output ('Availability=' + $r)
`

function verificationScript(message) {
  const escaped = String(message == null ? '' : message).replace(/'/g, "''")
  return `${WINRT_AWAIT_PRELUDE}
$r = Await-Op ([Windows.Security.Credentials.UI.UserConsentVerifier]::RequestVerificationAsync('${escaped}')) ([Windows.Security.Credentials.UI.UserConsentVerificationResult])
Write-Output ('Verification=' + $r)
`
}

const defaultExecFile = (file, args, opts, cb) => execFile(file, args, opts, cb)

let deps = { platform: process.platform, execFile: defaultExecFile }

function _setDeps(next = {}) {
  deps = { ...deps, ...next }
}

function _resetDeps() {
  deps = { platform: process.platform, execFile: defaultExecFile }
}

function runPowerShell(script, key) {
  return new Promise(resolve => {
    if (deps.platform !== 'win32') return resolve(null)
    try {
      deps.execFile(
        'powershell.exe',
        ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-Command', script],
        { windowsHide: true, timeout: 70000 },
        (err, stdout) => {
          if (err && !stdout) return resolve(null)
          const line = String(stdout || '')
            .split('\n')
            .map(s => s.trim())
            .find(s => s.startsWith(key + '='))
          resolve(line ? line.slice(key.length + 1) : null)
        },
      )
    } catch {
      resolve(null)
    }
  })
}

async function checkAvailability() {
  return runPowerShell(AVAILABILITY_SCRIPT, 'Availability')
}

async function requestVerificationResult(message) {
  return runPowerShell(verificationScript(message), 'Verification')
}

async function requestVerification(message) {
  return (await requestVerificationResult(message)) === 'Verified'
}

module.exports = {
  AVAILABILITY_SCRIPT,
  verificationScript,
  checkAvailability,
  requestVerification,
  requestVerificationResult,
  _setDeps,
  _resetDeps,
}
