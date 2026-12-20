param(
  [string]$ApiUrl = "http://127.0.0.1:8080",
  [string]$PublicUrl = "http://127.0.0.1:8088",
  [switch]$SkipPublic,
  [string]$TenantCode = $env:EDUGRADE_SMOKE_TENANT_CODE,
  [string]$Username = $env:EDUGRADE_SMOKE_USERNAME,
  [string]$Password = $env:EDUGRADE_SMOKE_PASSWORD,
  [string]$SessionCookieName = $(if ([string]::IsNullOrWhiteSpace($env:EDUGRADE_SESSION_COOKIE_NAME)) { "edugrade_session" } else { $env:EDUGRADE_SESSION_COOKIE_NAME })
)

$ErrorActionPreference = "Stop"
$python = Get-Command python -CommandType Application -ErrorAction Stop | Select-Object -First 1
$options = @('--api-url', $ApiUrl, '--public-url', $PublicUrl)
if ($SkipPublic) { $options += '--skip-public' }
# 保留原有 PowerShell 参数。密码通过进程环境传给 CLI，退出时恢复调用者的值。
$settings = @{ EDUGRADE_SMOKE_TENANT_CODE = $TenantCode; EDUGRADE_SMOKE_USERNAME = $Username
  EDUGRADE_SMOKE_PASSWORD = $Password; EDUGRADE_SESSION_COOKIE_NAME = $SessionCookieName }
$previous = @{}
foreach ($name in $settings.Keys) { $previous[$name] = [Environment]::GetEnvironmentVariable($name, 'Process') }
try {
  foreach ($name in $settings.Keys) { [Environment]::SetEnvironmentVariable($name, $settings[$name], 'Process') }
  & $python.Source -B (Join-Path $PSScriptRoot '../../cli/edugrade_ops.py') smoke @options
  if ($LASTEXITCODE -ne 0) { throw 'EduGrade smoke test failed.' }
} finally {
  foreach ($name in $settings.Keys) { [Environment]::SetEnvironmentVariable($name, $previous[$name], 'Process') }
}
