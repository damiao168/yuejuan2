param(
  [Parameter(Mandatory=$true)][string]$BackupDirectory,
  [Parameter(Mandatory=$true)][string]$ComposeFile,
  [Parameter(Mandatory=$true)][string]$EnvFile,
  [Parameter(Mandatory=$true)][ValidatePattern('\A[a-z0-9][a-z0-9_-]*\z')][string]$ExpectedComposeProject,
  [switch]$KeepDrillData
)

$ErrorActionPreference = 'Stop'
$python = Get-Command python, python3 -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
if (-not $python) { throw 'Python is required to run the restore drill.' }
$options = @("--backup-directory=$BackupDirectory", "--compose-file=$ComposeFile",
  "--env-file=$EnvFile", "--expected-compose-project=$ExpectedComposeProject")
if ($KeepDrillData) { $options += '--keep-drill-data' }
# JSON 仍交给 PowerShell 调用者，失败诊断仍可由 catch 读取。
$result = & {
  $ErrorActionPreference = 'Continue'
  $PSNativeCommandUseErrorActionPreference = $false
  & $python.Source -B (Join-Path $PSScriptRoot '../../cli/edugrade_ops.py') restore-drill @options 2>&1
}
if ($LASTEXITCODE -ne 0) { throw ($result -join [Environment]::NewLine) }
$result
