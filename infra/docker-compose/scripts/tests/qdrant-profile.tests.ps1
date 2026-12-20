$ErrorActionPreference = 'Stop'
$scriptsRoot = Split-Path -Parent $PSScriptRoot
$composeRoot = Split-Path -Parent $scriptsRoot
$testRoot = Join-Path ([IO.Path]::GetTempPath()) ('edugrade-vector-profile-tests-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $testRoot | Out-Null
$envPath = Join-Path $testRoot '.env'
$composePath = Join-Path $testRoot 'docker-compose.yml'
$dockerDirectory = Join-Path $testRoot 'bin'
$dockerLog = Join-Path $testRoot 'docker.log'
$previousPath = $env:PATH
. (Join-Path $PSScriptRoot 'preflight-docker-fixture.ps1')
'services: {}' | Set-Content -LiteralPath $composePath
$fixtureSettings = @{}
foreach ($line in Get-Content -LiteralPath (Join-Path $composeRoot '.env.example')) {
    if ($line -match '^([A-Z][A-Z0-9_]*)=(.*)$') { $fixtureSettings[$matches[1]] = $matches[2] }
}
$fixtureSettings['EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY'] = 'fixture-model-key-0000000000000000000000000000'
$fixtureSettings['EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY'] = 'fixture-evidence-key-1111111111111111111111111'
$fixtureSettings['EDUGRADE_GRADING_MODEL_API_KEY'] = 'fixture-model-api-key-555555555555555555555555'
$fixtureSettings['EDUGRADE_GRADING_MODEL_BASE_URL'] = 'https://models.example.invalid/v1'
$fixtureSettings['EDUGRADE_GRADING_MODEL_NAME'] = 'synthetic-vision'
$fixtureSettings['EDUGRADE_AI_MODEL_VERSION'] = 'synthetic-managed-vision'
$fixtureSettings.Remove('EDUGRADE_QDRANT_API_KEY')
$fixtureSettings.Remove('EDUGRADE_QDRANT_URL')
$fixtureSettings.Remove('EDUGRADE_QDRANT_IMAGE')
function Assert([bool]$Condition, [string]$Message) { if (-not $Condition) { throw $Message } }
function Get-DockerCalls { Get-Content -LiteralPath $dockerLog }
function Write-FixtureEnv([hashtable]$Settings) {
    @($Settings.GetEnumerator() | Sort-Object Key | ForEach-Object { "$($_.Key)=$($_.Value)" }) | Set-Content -LiteralPath $envPath -Encoding utf8
    [IO.File]::WriteAllText($dockerLog, '')
}
function Assert-KeyRejected([hashtable]$Settings, [switch]$EnableVectorSearch) {
    Write-FixtureEnv $Settings
    $failure = ''
    try { & (Join-Path $scriptsRoot 'preflight.ps1') -ComposeFile $composePath -EnvFile $envPath -EnableVectorSearch:$EnableVectorSearch | Out-Null }
    catch { $failure = $_.Exception.Message }
    Assert ($failure -match 'EDUGRADE_QDRANT_API_KEY') 'Enabled Qdrant must reject a missing/short key.'
    Assert (@(Get-DockerCalls).Count -eq 0) 'Qdrant validation must finish before Docker actions.'
}
$priorEnvironment = @{}
foreach ($entry in Get-ChildItem Env:) {
    if ($entry.Name.StartsWith('EDUGRADE_') -or $entry.Name -eq 'COMPOSE_PROFILES') {
        $priorEnvironment[$entry.Name] = $entry.Value
        # PowerShell 7.6 通过 .NET 设为 null 会留下空值。移除变量后 .env 才能提供默认值。
        Remove-Item -LiteralPath "Env:$($entry.Name)"
    }
}
try {
    # 使用真实预检和合成配置，只替换 Docker 边界；没有向量凭据的核心部署必须能通过。
    New-PreflightDockerFixture $dockerDirectory
    $env:PATH = $dockerDirectory + [IO.Path]::PathSeparator + $previousPath
    $env:EDUGRADE_TEST_DOCKER_LOG = $dockerLog
    Write-FixtureEnv $fixtureSettings
    & (Join-Path $scriptsRoot 'preflight.ps1') -ComposeFile $composePath -EnvFile $envPath | Out-Null
    Assert (@(Get-DockerCalls | Where-Object { $_ -match '--profile vector-search' }).Count -eq 0) 'Default preflight enabled vector-search.'
    Assert-KeyRejected $fixtureSettings -EnableVectorSearch
    $external = $fixtureSettings.Clone(); $external['EDUGRADE_QDRANT_URL'] = 'https://vector.example.invalid:6333'
    Assert-KeyRejected $external
    $selected = $fixtureSettings.Clone(); $selected['COMPOSE_PROFILES'] = 'observability, vector-search'
    Assert-KeyRejected $selected
    $selected['EDUGRADE_QDRANT_API_KEY'] = 'short'
    Assert-KeyRejected $selected
    $selected['EDUGRADE_QDRANT_API_KEY'] = 'fixture-vector-key-222222222222222222222222'
    Write-FixtureEnv $selected
    & (Join-Path $scriptsRoot 'preflight.ps1') -ComposeFile $composePath -EnvFile $envPath | Out-Null
    Assert (@(Get-DockerCalls | Where-Object { $_ -match '--profile vector-search config' }).Count -eq 1) 'Selected vector profile was not rendered by preflight.'
    $env:COMPOSE_PROFILES = 'observability'
    $selected.Remove('EDUGRADE_QDRANT_API_KEY')
    Write-FixtureEnv $selected
    & (Join-Path $scriptsRoot 'preflight.ps1') -ComposeFile $composePath -EnvFile $envPath | Out-Null
    Assert (@(Get-DockerCalls | Where-Object { $_ -match '--profile vector-search' }).Count -eq 0) 'Process profile did not disable file selection.'
    $env:COMPOSE_PROFILES = ''
    if (Test-Path -LiteralPath Env:COMPOSE_PROFILES) {
        Write-FixtureEnv $selected
        & (Join-Path $scriptsRoot 'preflight.ps1') -ComposeFile $composePath -EnvFile $envPath | Out-Null
        Assert (@(Get-DockerCalls | Where-Object { $_ -match '--profile vector-search' }).Count -eq 0) 'Empty process profile did not override file selection in preflight.'
    }
    Remove-Item -LiteralPath Env:COMPOSE_PROFILES -ErrorAction SilentlyContinue

    # 未启用的 Qdrant 不应引入生产镜像要求；启用后仍执行原有不可变镜像门禁。
    $production = $fixtureSettings.Clone()
    foreach ($key in @($production.Keys)) {
        if ($key -like '*_IMAGE') { $production[$key] = 'registry.example.invalid/image@sha256:' + ('a' * 64) }
        elseif ($key -match 'PASSWORD$|SECRET_KEY$|_TOKEN$|_API_KEY$') { $production[$key] = 'fixture-production-secret-' + $key }
    }
    $production['EDUGRADE_ENV'] = 'production'
    foreach ($key in @('EDUGRADE_SESSION_COOKIE_SECURE', 'EDUGRADE_REDIS_TLS_ENABLED', 'EDUGRADE_AUTH_LIMITER_FAIL_CLOSED', 'EDUGRADE_MINIO_USE_SSL')) { $production[$key] = 'true' }
    $production['EDUGRADE_POSTGRES_ADMIN_DSN'] = 'postgres://migration:synthetic@postgres/edugrade?sslmode=require'
    $production['EDUGRADE_POSTGRES_DSN'] = 'postgres://application:synthetic@postgres/edugrade?sslmode=require'
    $production['EDUGRADE_MINIO_ROOT_USER'] = 'synthetic-root'
    $production['EDUGRADE_MINIO_APP_ACCESS_KEY'] = 'synthetic-app'
    $production['EDUGRADE_CORS_ALLOWED_ORIGINS'] = 'https://admin.example.invalid'
    $production['EDUGRADE_GRADING_MODEL_BASE_URL'] = 'https://model.example.invalid/v1'
    $production['EDUGRADE_INTERNAL_API_BASE_URL'] = 'https://api-gateway:8443'
    $production['EDUGRADE_INTERNAL_TLS_PORT'] = '8443'
    $production['EDUGRADE_INTERNAL_TLS_CERT_FILE'] = '/run/secrets/api-tls/server.crt'
    $production['EDUGRADE_INTERNAL_TLS_KEY_FILE'] = '/run/secrets/api-tls/server.key'
    $production['EDUGRADE_BARCODE_HMAC_KEYS'] = 'fixture:synthetic-barcode-hmac-33333333333333333333333333'
    Write-FixtureEnv $production
    & (Join-Path $scriptsRoot 'preflight.ps1') -ComposeFile $composePath -EnvFile $envPath | Out-Null
    $production['EDUGRADE_QDRANT_API_KEY'] = 'fixture-vector-key-222222222222222222222222'
    Write-FixtureEnv $production
    $failure = ''
    try { & (Join-Path $scriptsRoot 'preflight.ps1') -ComposeFile $composePath -EnvFile $envPath -EnableVectorSearch | Out-Null }
    catch { $failure = $_.Exception.Message }
    Assert ($failure -match 'EDUGRADE_QDRANT_IMAGE') 'Enabled production Qdrant must require an immutable image.'

    $python = Get-Command python -CommandType Application -ErrorAction Stop | Select-Object -First 1
    & $python.Source -B (Join-Path $scriptsRoot 'test_portable_init.py') -v PortableInitTest.test_profile_precedence_and_optional_workers
    if ($LASTEXITCODE -ne 0) { throw 'Portable Qdrant initialization tests failed.' }
    Write-Host 'Qdrant optional profile tests passed: default startup, explicit selection, profile precedence, key validation and production image gating.'
} finally {
    $env:PATH = $previousPath
    Remove-Item -LiteralPath Env:COMPOSE_PROFILES -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath Env:EDUGRADE_TEST_DOCKER_LOG -ErrorAction SilentlyContinue
    foreach ($key in $priorEnvironment.Keys) { [Environment]::SetEnvironmentVariable($key, $priorEnvironment[$key], 'Process') }
    $resolvedTestRoot = (Resolve-Path -LiteralPath $testRoot).Path
    $resolvedTemporaryRoot = [IO.Path]::GetFullPath([IO.Path]::GetTempPath())
    if (-not $resolvedTestRoot.StartsWith($resolvedTemporaryRoot, [StringComparison]::OrdinalIgnoreCase)) { throw 'Refusing cleanup outside temporary directory.' }
    Remove-Item -LiteralPath $resolvedTestRoot -Recurse -Force
}
