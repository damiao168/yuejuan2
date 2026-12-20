param(
  [string]$ComposeFile = "..\docker-compose.yml",
  [string]$EnvFile = "..\.env",
  [string]$OutputDir = "..\backups"
)

$ErrorActionPreference = 'Stop'
$python = Get-Command python, python3 -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
if (-not $python) { throw 'Python is required to create a backup.' }
function Resolve-BackupArgument([string]$Path) {
  if ([IO.Path]::IsPathRooted($Path)) { return $Path }
  return Join-Path $PSScriptRoot $Path
}
$arguments = @("--compose-file=$(Resolve-BackupArgument $ComposeFile)", "--env-file=$(Resolve-BackupArgument $EnvFile)", "--output-dir=$(Resolve-BackupArgument $OutputDir)")
$result = & {
  $ErrorActionPreference = 'Continue'
  $PSNativeCommandUseErrorActionPreference = $false
  & $python.Source -B (Join-Path $PSScriptRoot '../../cli/edugrade_ops.py') backup @arguments 2>&1
}
if ($LASTEXITCODE -ne 0) { throw ($result -join "`n") }
$result | ForEach-Object { Write-Host $_ }