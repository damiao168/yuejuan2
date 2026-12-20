param(
  [string]$ComposeFile = "..\docker-compose.yml",
  [string]$EnvFile = "..\.env",
  [string[]]$ComposeOverlay = @(),
  [switch]$SkipBuild, [switch]$BuildWorkers, [switch]$SkipSmoke, [switch]$BootstrapAdmin,
  [ValidatePattern('^000020$')][string]$MigrationBaselineVersion,
  [switch]$EnableOcr, [switch]$EnableQuality, [switch]$EnableProcessing,
  [switch]$EnableSubjectiveGrading, [switch]$EnableMathVerification,
  [switch]$DisableAnswerSheetWorkers, [switch]$EnableVectorSearch, [switch]$EnableObservability,
  [switch]$WithoutGlobalGradingModel
)
$ErrorActionPreference = 'Stop'
$python = Get-Command python -CommandType Application -ErrorAction Stop | Select-Object -First 1
# 保留 PowerShell 入口相对于脚本目录解析的路径习惯。
if (-not [IO.Path]::IsPathRooted($ComposeFile)) { $ComposeFile = Join-Path $PSScriptRoot $ComposeFile }
if (-not [IO.Path]::IsPathRooted($EnvFile)) { $EnvFile = Join-Path $PSScriptRoot $EnvFile }
$options = @('--compose-file', $ComposeFile, '--env-file', $EnvFile)
foreach ($overlay in $ComposeOverlay) {
  if (-not [IO.Path]::IsPathRooted($overlay)) { $overlay = Join-Path $PSScriptRoot $overlay }
  $options += @('--compose-overlay', $overlay)
}
if ($MigrationBaselineVersion) { $options += @('--migration-baseline-version', $MigrationBaselineVersion) }
foreach ($name in $PSBoundParameters.Keys) {
  if ($name -ne 'WithoutGlobalGradingModel' -and $PSBoundParameters[$name] -is [switch] -and $PSBoundParameters[$name]) {
    $options += '--' + ($name -creplace '([a-z])([A-Z])', '$1-$2').ToLowerInvariant()
  }
}
$entrypoint = @((Join-Path $PSScriptRoot '../../cli/edugrade_ops.py'), 'init')
if ($WithoutGlobalGradingModel) { $entrypoint = @((Join-Path $PSScriptRoot '../../cli/without_global_grading_model.py')) + $entrypoint }
& $python.Source -B @entrypoint @options
if ($LASTEXITCODE -ne 0) { throw 'EduGrade deployment initialization failed.' }
