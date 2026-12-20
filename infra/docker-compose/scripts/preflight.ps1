param(
  [string]$ComposeFile = "..\docker-compose.yml",
  [string]$EnvFile = "..\.env",
  [string[]]$ComposeOverlay = @(),
  [switch]$EnableVectorSearch,
  [switch]$RequireApplicationBaseImages
)

$ErrorActionPreference = 'Stop'
$python = Get-Command python -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
if (-not $python) { throw 'Deployment preflight requires Python. Install Python before running preflight.' }
# 保留 PowerShell 的相对路径规则和 catch 可取得的诊断。
if (-not [IO.Path]::IsPathRooted($ComposeFile)) { $ComposeFile = Join-Path $PSScriptRoot $ComposeFile }
if (-not [IO.Path]::IsPathRooted($EnvFile)) { $EnvFile = Join-Path $PSScriptRoot $EnvFile }
$options = @('--compose-file', $ComposeFile, '--env-file', $EnvFile)
foreach ($overlay in $ComposeOverlay) {
  if (-not [IO.Path]::IsPathRooted($overlay)) { $overlay = Join-Path $PSScriptRoot $overlay }
  $options += @('--compose-overlay', $overlay)
}
if ($EnableVectorSearch) { $options += '--enable-vector-search' }
if ($RequireApplicationBaseImages) { $options += '--require-application-base-images' }
$diagnostics = @(& {
  # Windows PowerShell 5.1 把原生命令 stderr 包装为非终止错误，这里先保留 Python 的脱敏诊断。
  $ErrorActionPreference = 'Continue'
  $PSNativeCommandUseErrorActionPreference = $false
  & $python.Source -B (Join-Path $PSScriptRoot '../../cli/edugrade_ops.py') preflight @options 2>&1
})
$exitCode = $LASTEXITCODE
$failure = 'EduGrade deployment preflight failed.'
foreach ($line in $diagnostics) {
  $message = $line.ToString()
  if ($message.StartsWith('WARNING: ')) { Write-Warning $message.Substring(9) }
  elseif ($exitCode -ne 0 -and $line -is [Management.Automation.ErrorRecord]) { $failure = $message }
  else { Write-Host $message }
}
if ($exitCode -ne 0) { throw $failure }
