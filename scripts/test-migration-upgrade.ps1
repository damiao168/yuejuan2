$ErrorActionPreference = 'Stop'
$repo = Split-Path -Parent $PSScriptRoot
$python = Get-Command python -CommandType Application -ErrorAction Stop | Select-Object -First 1
& $python.Source -B (Join-Path $repo 'infra/docker-compose/scripts/test_portable_init.py') -v
exit $LASTEXITCODE
