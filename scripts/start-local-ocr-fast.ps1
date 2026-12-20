param(
    [switch]$Build,
    [string]$EnvFile,
    [string]$ComposeFile,
    [string[]]$ComposeOverlay = @()
)

$ErrorActionPreference = "Stop"
$options = @()
if ($Build) { $options += '--build' }
if ($EnvFile) { $options += @('--env-file', $EnvFile) }
if ($ComposeFile) { $options += @('--compose-file', $ComposeFile) }
foreach ($overlay in $ComposeOverlay) { $options += @('--compose-overlay', $overlay) }
& python -B (Join-Path $PSScriptRoot '../infra/cli/start_local_ocr_fast.py') @options
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
