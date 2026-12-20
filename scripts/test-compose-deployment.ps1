$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 3.0
$repo = Split-Path -Parent $PSScriptRoot
$compose = Join-Path $repo 'infra/docker-compose/docker-compose.yml'
$preflight = Join-Path $repo 'infra/docker-compose/scripts/preflight.ps1'
$sample = Get-Content -LiteralPath (Join-Path $repo 'infra/docker-compose/.env.example') -Raw
$sample = $sample -replace '(?m)^EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY=.*$', 'EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY=synthetic-model-encryption-key-32-chars'
$sample = $sample -replace '(?m)^EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY=.*$', 'EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY=synthetic-independent-evidence-key-32-chars'
# 全局阅卷配置必须成组提供。先保留只填密钥的反例，再用合成地址和模型进入后续检查。
$keyOnly = $sample -replace '(?m)^EDUGRADE_GRADING_MODEL_API_KEY=.*$', 'EDUGRADE_GRADING_MODEL_API_KEY=synthetic-deployment-test-key'
$sample = $keyOnly -replace '(?m)^EDUGRADE_GRADING_MODEL_BASE_URL=.*$', 'EDUGRADE_GRADING_MODEL_BASE_URL=https://models.example.invalid/v1'
$sample = $sample -replace '(?m)^EDUGRADE_GRADING_MODEL_NAME=.*$', 'EDUGRADE_GRADING_MODEL_NAME=synthetic-vision'
$sample = $sample -replace '(?m)^EDUGRADE_AI_MODEL_VERSION=.*$', 'EDUGRADE_AI_MODEL_VERSION=synthetic-managed-vision'
$testEnv = [IO.Path]::GetTempFileName()
$redactionMarker = 'synthetic-credential-that-must-not-appear'
$dockerDirectory = Join-Path ([IO.Path]::GetTempPath()) ('edugrade-deployment-preflight-' + [guid]::NewGuid().ToString('N'))
$dockerLog = Join-Path $dockerDirectory 'calls.log'
$previousPath = $env:PATH
. (Join-Path $repo 'infra/docker-compose/scripts/tests/preflight-docker-fixture.ps1')

function Get-DockerCalls {
    if (Test-Path -LiteralPath $dockerLog) { Get-Content -LiteralPath $dockerLog }
}

function Assert-Preflight([string]$Content, [string]$ExpectedError, [int]$ExpectedDockerCalls) {
    [IO.File]::WriteAllText($testEnv, $Content, [Text.UTF8Encoding]::new($false))
    [IO.File]::WriteAllText($dockerLog, '')
    $failure = ''
    try { & $preflight -ComposeFile $compose -EnvFile $testEnv }
    catch { $failure = $_.Exception.Message }
    $actualCalls = @(Get-DockerCalls).Count
    if (-not $failure.Contains($ExpectedError) -or $actualCalls -ne $ExpectedDockerCalls) {
        throw "Unexpected preflight result: expected='$ExpectedError', error='$failure', dockerCalls=$actualCalls"
    }
}

function Test-AuthenticatedSmoke {
    # 共享夹具打开本机 HTTP 监听，覆盖实际命令、两个 Windows 包装运行时和 Cookie 会话。
    $python = Get-Command python -CommandType Application -ErrorAction Stop | Select-Object -First 1
    & $python.Source -B (Join-Path $repo 'infra/docker-compose/scripts/test_portable_smoke.py')
    if ($LASTEXITCODE -ne 0) { throw 'Authenticated smoke regressions failed.' }
}

try {
    New-PreflightDockerFixture $dockerDirectory
    $env:PATH = $dockerDirectory + [IO.Path]::PathSeparator + $previousPath
    $env:EDUGRADE_TEST_DOCKER_LOG = $dockerLog
    $env:EDUGRADE_TEST_DOCKER_FAILURE = 'version'
    Assert-Preflight $keyOnly 'Global grading API configuration is incomplete' 0
    Assert-Preflight ($sample -replace '(?m)^EDUGRADE_TRUSTED_PROXY_CIDRS=.*$', 'EDUGRADE_TRUSTED_PROXY_CIDRS=172.30.24.0/24') 'must match the fixed nginx IPv4 address' 0
    Assert-Preflight ($sample -replace '(?m)^EDUGRADE_COMPOSE_SUBNET=.*$', 'EDUGRADE_COMPOSE_SUBNET=172.31.24.0/24') 'nginx IPv4 address must be inside' 0
    Assert-Preflight ($sample -replace '(?m)^EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY=.*$', 'EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY=edugrade-local-model-credential-key-change-before-production') 'must be a unique secret' 0
    Assert-Preflight ($sample -replace '(?m)^EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY=.*$', 'EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY=synthetic-model-encryption-key-32-chars') 'must use independent secrets' 0
    $ringOnly = $sample -replace '(?m)^EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY=.*$', 'EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY='
    $ringOnly = $ringOnly -replace '(?m)^EDUGRADE_MODEL_CREDENTIAL_KEYS=.*$', 'EDUGRADE_MODEL_CREDENTIAL_KEYS=v2:synthetic-online-rotation-key-32-chars'
    Assert-Preflight $ringOnly 'Docker daemon is not available.' 1
    $stagedRing = $sample -replace '(?m)^EDUGRADE_MODEL_CREDENTIAL_KEYS=.*$', 'EDUGRADE_MODEL_CREDENTIAL_KEYS=legacy-v1:,v2:synthetic-online-rotation-key-32-chars'
    Assert-Preflight $stagedRing 'Docker daemon is not available.' 1
    Assert-Preflight ($ringOnly -replace '(?m)^EDUGRADE_MODEL_CREDENTIAL_KEYS=.*$', 'EDUGRADE_MODEL_CREDENTIAL_KEYS=v2:synthetic-online-rotation-key-32-chars,v2:synthetic-model-encryption-key-32-chars') 'repeats a key id or secret' 0
    $previousProxyOverride = [Environment]::GetEnvironmentVariable('EDUGRADE_TRUSTED_PROXY_CIDRS', 'Process')
    try {
        $env:EDUGRADE_TRUSTED_PROXY_CIDRS = '0.0.0.0/0'
        Assert-Preflight $sample 'must match the fixed nginx IPv4 address' 0
    } finally {
        if ([string]::IsNullOrEmpty($previousProxyOverride)) { Remove-Item Env:EDUGRADE_TRUSTED_PROXY_CIDRS -ErrorAction SilentlyContinue }
        else { $env:EDUGRADE_TRUSTED_PROXY_CIDRS = $previousProxyOverride }
    }
    Assert-Preflight ($sample -replace '(?m)^EDUGRADE_POSTGRES_TENANT_RLS=.*$', 'EDUGRADE_POSTGRES_TENANT_RLS=false') 'PostgreSQL tenant RLS must be enabled' 0
    Assert-Preflight ($sample -replace '(?m)^EDUGRADE_POSTGRES_TENANT_RLS=.*\r?\n?', '') 'Required deployment setting is missing: EDUGRADE_POSTGRES_TENANT_RLS' 0
    # 示例配置还会触发其他生产校验，匹配网关镜像的诊断才能验证摘要规则。
    $production = $sample -replace '(?m)^EDUGRADE_ENV=.*$', 'EDUGRADE_ENV=production'
    $production = $production -replace '(?m)^EDUGRADE_API_GATEWAY_IMAGE=.*$', 'EDUGRADE_API_GATEWAY_IMAGE=registry.example.invalid/edugrade/api-gateway:release'
    Assert-Preflight $production 'EDUGRADE_API_GATEWAY_IMAGE must be pinned to an immutable image digest' 0
    Assert-Preflight $sample 'Docker daemon is not available.' 1
    & (Join-Path $PSScriptRoot 'launch-local.ps1') -DryRun
    if (@(Get-DockerCalls).Count -ne 1) { throw 'Launcher dry run unexpectedly invoked Docker.' }
    $env:EDUGRADE_TEST_DOCKER_FAILURE = ''
    $env:EDUGRADE_TEST_DOCKER_MISSING_IMAGE = 'fixture.invalid/go:missing'
    $missingImage = $sample -replace '(?m)^EDUGRADE_GO_BUILD_IMAGE=.*$', "EDUGRADE_GO_BUILD_IMAGE=$env:EDUGRADE_TEST_DOCKER_MISSING_IMAGE"
    [IO.File]::WriteAllText($testEnv, $missingImage, [Text.UTF8Encoding]::new($false))
    & $preflight -ComposeFile $compose -EnvFile $testEnv
    if (@(Get-DockerCalls | Where-Object { $_ -match '^compose .* --profile \* config --format json$' }).Count -ne 1) {
        throw 'Preflight must validate the resolved Compose configuration without printing it.'
    }
    $failure = ''
    try { & $preflight -ComposeFile $compose -EnvFile $testEnv -RequireApplicationBaseImages }
    catch { $failure = $_.Exception.Message }
    if (-not $failure.Contains('Application base images are not cached: EDUGRADE_GO_BUILD_IMAGE') -or
        $failure.Contains($env:EDUGRADE_TEST_DOCKER_MISSING_IMAGE)) {
        throw 'Strict preflight did not reject the missing base image.'
    }
    $env:EDUGRADE_TEST_DOCKER_FAILURE = 'config'
    $configOutput = & {
        try { & $preflight -ComposeFile $compose -EnvFile $testEnv }
        catch { Write-Output $_.Exception.Message }
    } *>&1 | Out-String
    if (-not $configOutput.Contains('Docker Compose configuration is invalid') -or $configOutput.Contains($redactionMarker)) {
        throw 'Invalid Compose diagnostics must preserve the failure and redact resolved values.'
    }
    $badPrompt = $sample -replace '(?m)^EDUGRADE_AI_PROMPT_VERSION=.*$', "EDUGRADE_AI_PROMPT_VERSION=$redactionMarker"
    [IO.File]::WriteAllText($testEnv, $badPrompt, [Text.UTF8Encoding]::new($false))
    $failure = ''
    [IO.File]::WriteAllText($dockerLog, '')
    try { & $preflight -ComposeFile $compose -EnvFile $testEnv }
    catch { $failure = $_.Exception.Message }
    if (-not $failure.Contains('does not match the governed prompt manifest version') -or
        $failure.Contains($redactionMarker) -or @(Get-DockerCalls).Count) {
        throw 'Prompt version preflight must reject the configuration before Docker and redact the supplied value.'
    }
    Test-AuthenticatedSmoke
    $python = Get-Command python -CommandType Application -ErrorAction Stop | Select-Object -First 1
    & $python.Source -B (Join-Path $repo 'infra/docker-compose/scripts/test_portable_init.py')
    if ($LASTEXITCODE -ne 0) { throw 'Portable initialization regressions failed.' }
    Write-Host 'Shared deployment initialization regressions passed.'
    Write-Host 'Compose deployment regressions passed for preflight, image availability, and authenticated smoke.'
} finally {
    $env:PATH = $previousPath
    foreach ($name in @('EDUGRADE_TEST_DOCKER_LOG', 'EDUGRADE_TEST_DOCKER_FAILURE', 'EDUGRADE_TEST_DOCKER_MISSING_IMAGE')) {
        Remove-Item -LiteralPath "Env:$name" -ErrorAction SilentlyContinue
    }
    Remove-Item -LiteralPath $testEnv -Force
    if (Test-Path -LiteralPath $dockerDirectory) {
        foreach ($filename in @('docker.exe', 'DockerFixture.cs', 'docker', 'calls.log')) {
            Remove-Item -LiteralPath (Join-Path $dockerDirectory $filename) -ErrorAction SilentlyContinue
        }
        Remove-Item -LiteralPath $dockerDirectory
    }
}
