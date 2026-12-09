const { spawn } = require('node:child_process')

const LOGON_TYPE = 2
const LOGON_PROVIDER = 0
const SEP = String.fromCharCode(92)
const NL = String.fromCharCode(10)
const CR = String.fromCharCode(13)

const BAD_CREDENTIAL = 1326

const UNAVAILABLE_CODES = {
  1311: '无法联系登录服务器（域控不可达，可能处于离线状态）',
  1355: '指定的域不存在或无法联系',
  1722: 'RPC 服务器不可用',
  5: '拒绝访问：当前账户没有验证所需的权限',
  1909: '账户已被锁定（本次验证不计入失败次数）',
}

const ACCOUNT_ISSUES = {
  1330: '密码已过期，请先在 Windows 中更新密码',
  1907: '需要先修改密码才能登录',
  1331: '账户已被禁用',
  1327: '账户限制：可能是空密码被策略禁止',
}

const VERIFY_SCRIPT = [
  "$ErrorActionPreference = 'Stop'",
  '$src = @"',
  'using System;',
  'using System.Runtime.InteropServices;',
  'public class ChironLogonApi {',
  '  [DllImport("advapi32.dll", SetLastError=true, CharSet=CharSet.Unicode)]',
  '  public static extern bool LogonUser(string user, string domain, string password,',
  '    int logonType, int logonProvider, out IntPtr token);',
  '  [DllImport("kernel32.dll", SetLastError=true)]',
  '  public static extern bool CloseHandle(IntPtr h);',
  '}',
  '"@',
  'Add-Type -TypeDefinition $src',
  '',
  '$pw = [Console]::In.ReadToEnd()',
  '$pw = $pw.TrimEnd([char]13, [char]10)',
  "if ($pw.Length -eq 0) { Write-Output 'Verify=Empty'; exit 0 }",
  '$user = $env:CHIRON_VERIFY_USER',
  '$domain = $env:CHIRON_VERIFY_DOMAIN',
  "if (-not $user) { Write-Output 'Verify=NoUser'; exit 0 }",
  '',
  '$tok = [IntPtr]::Zero',
  '$ok = [ChironLogonApi]::LogonUser($user, $domain, $pw, ' + LOGON_TYPE + ', ' +
  LOGON_PROVIDER + ', [ref]$tok)',
  '$err = [System.Runtime.InteropServices.Marshal]::GetLastWin32Error()',
  'if ($tok -ne [IntPtr]::Zero) { [ChironLogonApi]::CloseHandle($tok) | Out-Null }',
  '',
  "if ($ok) { Write-Output 'Verify=Verified' }",
  "else { Write-Output 'Verify=Failed'; Write-Output ('Code=' + $err) }",
].join(NL)

function encodeCommand(script) {
  return Buffer.from(String(script), 'utf16le').toString('base64')
}

const defaultSpawn = (cmd, args, opts) => spawn(cmd, args, opts)

let deps = { platform: process.platform, spawn: defaultSpawn }

function _setDeps(next = {}) {
  deps = { ...deps, ...next }
}

function _resetDeps() {
  deps = { platform: process.platform, spawn: defaultSpawn }
}

function parseAccount(account) {
  const raw = String(account || '').trim()
  if (!raw) return null
  const idx = raw.indexOf(SEP)
  if (idx <= 0) return { user: raw, domain: '.' }
  const domain = raw.slice(0, idx)
  const user = raw.slice(idx + 1)
  if (!user) return null
  return { user, domain }
}

async function verifyAccountPassword(options = {}) {
  const account = parseAccount(options.account)
  if (!account) {
    return { ok: false, reason: 'unsupported', message: '拿不到当前 Windows 账户' }
  }
  if (deps.platform !== 'win32') {
    return { ok: false, reason: 'unsupported', message: '仅 Windows 支持账户密码验证' }
  }

  const password = typeof options.password === 'string' ? options.password : ''
  if (password.length === 0) {
    return { ok: false, reason: 'empty-password', message: '请输入当前 Windows 账户密码' }
  }

  const verify = typeof options.verify === 'function' ? options.verify : runVerify
  let raw = null
  try {
    raw = await verify(account, password)
  } catch {
    return { ok: false, reason: 'error', message: '验证执行异常' }
  }

  if (!raw) return { ok: false, reason: 'error', message: '验证进程未返回结果' }
  if (raw.verified) return { ok: true, reason: 'verified', message: '' }
  if (raw.code === BAD_CREDENTIAL) {
    return { ok: false, reason: 'bad-credential', message: '密码不正确' }
  }
  if (raw.code && UNAVAILABLE_CODES[raw.code]) {
    return { ok: false, reason: 'unavailable', message: UNAVAILABLE_CODES[raw.code] }
  }
  if (raw.code && ACCOUNT_ISSUES[raw.code]) {
    return { ok: false, reason: 'account-issue', message: ACCOUNT_ISSUES[raw.code] }
  }
  return {
    ok: false,
    reason: 'error',
    message: raw.code ? `验证失败（代码 ${raw.code}）` : '验证未通过',
  }
}

function runVerify(account, password) {
  return new Promise(resolve => {
    let child
    try {
      child = deps.spawn(
        'powershell.exe',
        ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass',
         '-EncodedCommand', encodeCommand(VERIFY_SCRIPT)],
        {
          windowsHide: true,
          env: {
            SystemRoot: process.env.SystemRoot || 'C:' + SEP + 'Windows',
            PATH: process.env.PATH || '',
            CHIRON_VERIFY_USER: account.user,
            CHIRON_VERIFY_DOMAIN: account.domain,
          },
          stdio: ['pipe', 'pipe', 'pipe'],
        },
      )
    } catch {
      return resolve(null)
    }

    let stdout = ''
    let settled = false
    const finish = value => {
      if (settled) return
      settled = true
      resolve(value)
    }

    const timer = setTimeout(() => {
      try { child.kill() } catch { }
      finish(null)
    }, 30000)

    child.stdout.on('data', chunk => { stdout += chunk })
    child.stderr.on('data', () => {})
    child.on('error', () => { clearTimeout(timer); finish(null) })
    child.on('close', () => {
      clearTimeout(timer)
      const lines = String(stdout || '').split(NL).map(s => s.trim())
      const get = key => {
        const line = lines.find(s => s.startsWith(key + '='))
        return line === undefined ? '' : line.slice(key.length + 1)
      }
      const verdict = get('Verify')
      if (verdict === 'Verified') return finish({ verified: true, code: 0 })
      if (verdict === 'Failed') {
        const code = Number.parseInt(get('Code'), 10)
        return finish({ verified: false, code: Number.isFinite(code) ? code : 0 })
      }
      finish(null)
    })

    try {
      child.stdin.end(password + NL)
    } catch {
      finish(null)
    }
  })
}

module.exports = {
  verifyAccountPassword,
  parseAccount,
  encodeCommand,
  VERIFY_SCRIPT,
  BAD_CREDENTIAL,
  ACCOUNT_ISSUES,
  UNAVAILABLE_CODES,
  _setDeps,
  _resetDeps,
}
