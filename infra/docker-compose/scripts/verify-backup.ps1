param(
  [Parameter(Mandatory=$true)][string]$BackupDirectory,
  [string]$ExpectedEnvironment,
  [string]$ExpectedComposeProject
)

$ErrorActionPreference = 'Stop'
$python = Get-Command python, python3 -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
if (-not $python) { throw 'Python is required to verify a backup.' }
$directory = (Resolve-Path -LiteralPath $BackupDirectory).Path
$options = @("--backup-directory=$directory", "--expected-environment=$ExpectedEnvironment", "--expected-compose-project=$ExpectedComposeProject")
# 备份与恢复脚本沿用原有 JSON 输出，并在校验失败时拿到具体原因。
$result = & {
  $ErrorActionPreference = 'Continue'
  $PSNativeCommandUseErrorActionPreference = $false
  & $python.Source -B (Join-Path $PSScriptRoot '../../cli/edugrade_ops.py') verify-backup @options 2>&1
}
if ($LASTEXITCODE -ne 0) { throw ($result -join "`n") }
$result
