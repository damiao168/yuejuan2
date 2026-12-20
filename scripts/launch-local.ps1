[CmdletBinding()]
param(
    [switch]$Build,
    [ValidateSet('Auto', 'Manual', 'External')][string]$ModelMode = 'Auto',
    [ValidateSet('Auto', 'Enabled', 'Disabled')][string]$ProcessingMode = 'Auto',
    [ValidateRange(1,3650)][int]$LocalCertificateDays,
    [switch]$RotateLocalCertificate,
    [switch]$SkipBootstrap,
    [switch]$EnableOcr,
    [switch]$EnableQuality,
    [switch]$EnableProcessing,
    [switch]$EnableSubjectiveGrading,
    [switch]$EnableMathVerification,
    [switch]$EnableObservability,
    [switch]$NoBrowser,
    [switch]$DryRun
)

$ErrorActionPreference = "Stop"
Set-StrictMode -Version 3.0

$repositoryRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$composeDirectory = Join-Path $repositoryRoot "infra\docker-compose"
$composeFile = Join-Path $composeDirectory "docker-compose.yml"
$envExampleFile = Join-Path $composeDirectory ".env.example"
$envFile = Join-Path $composeDirectory ".env"
$installMarker = Join-Path $composeDirectory ".env.local-install-complete"
$modelModeFile = Join-Path $composeDirectory '.env.model-mode'
$processingModeFile = Join-Path $composeDirectory '.env.local-processing-mode'
$buildVersionFile = Join-Path $composeDirectory '.env.local-build-version.json'
. (Join-Path $PSScriptRoot 'application-source-version.ps1')
. (Join-Path $PSScriptRoot 'local-processing-mode.ps1')
if ($ProcessingMode -eq 'Disabled' -and ($EnableOcr -or $EnableQuality -or $EnableProcessing)) {
    throw 'ProcessingMode Disabled conflicts with explicit Enable* processing switches.'
}
$initScript = Join-Path $composeDirectory "scripts\init.ps1"
$prepareTlsScript = Join-Path $composeDirectory "scripts\prepare-internal-tls.ps1"
$smokeScript = Join-Path $composeDirectory "scripts\smoke-test.ps1"

function Write-Step([string]$Message) {
    Write-Host ""
    Write-Host "==> $Message" -ForegroundColor Cyan
}

function Assert-File([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        throw "Required repository file is missing: $Path"
    }
}

function New-HexSecret([int]$Bytes = 32) {
    $buffer = New-Object byte[] $Bytes
    $generator = [Security.Cryptography.RandomNumberGenerator]::Create()
    try {
        $generator.GetBytes($buffer)
    } finally {
        $generator.Dispose()
    }
    return -join ($buffer | ForEach-Object { $_.ToString("x2") })
}

function Set-EnvValue([string]$Path, [string]$Key, [string]$Value) {
    $lines = [System.Collections.Generic.List[string]]::new()
    foreach ($line in Get-Content -LiteralPath $Path -Encoding UTF8) {
        $lines.Add($line)
    }

    $pattern = "^\s*$([regex]::Escape($Key))="
    $updated = $false
    for ($index = 0; $index -lt $lines.Count; $index++) {
        if ($lines[$index] -match $pattern) {
            $lines[$index] = "$Key=$Value"
            $updated = $true
            break
        }
    }
    if (-not $updated) {
        $lines.Add("$Key=$Value")
    }
    [IO.File]::WriteAllLines($Path, $lines, [Text.UTF8Encoding]::new($false))
}

function Initialize-DeploymentEnv([string]$Path) {
    $postgresAdminPassword = New-HexSecret
    $postgresAppPassword = New-HexSecret

    Set-EnvValue $Path "EDUGRADE_POSTGRES_PASSWORD" $postgresAdminPassword
    Set-EnvValue $Path "EDUGRADE_POSTGRES_APP_PASSWORD" $postgresAppPassword
    Set-EnvValue $Path "EDUGRADE_POSTGRES_ADMIN_DSN" "postgres://edugrade:$postgresAdminPassword@postgres:5432/edugrade?sslmode=disable"
    Set-EnvValue $Path "EDUGRADE_POSTGRES_DSN" "postgres://edugrade_app:$postgresAppPassword@postgres:5432/edugrade?sslmode=disable"
    Set-EnvValue $Path "EDUGRADE_POSTGRES_TENANT_RLS" "true"
    Set-EnvValue $Path "EDUGRADE_REDIS_PASSWORD" (New-HexSecret)
    Set-EnvValue $Path "EDUGRADE_MINIO_ROOT_PASSWORD" (New-HexSecret)
    Set-EnvValue $Path "EDUGRADE_MINIO_APP_SECRET_KEY" (New-HexSecret)
    Set-EnvValue $Path "EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY" (New-HexSecret)
    Set-EnvValue $Path "EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY" (New-HexSecret)
    Set-EnvValue $Path "EDUGRADE_BARCODE_HMAC_KEYS" "local-v1:$(New-HexSecret)"
    Set-EnvValue $Path "EDUGRADE_GRADING_AGENT_TOKEN" (New-HexSecret)
    Set-EnvValue $Path "EDUGRADE_MATH_VERIFY_TOKEN" (New-HexSecret)
    Set-EnvValue $Path "EDUGRADE_GRAFANA_ADMIN_PASSWORD" (New-HexSecret)
    Set-EnvValue $Path "EDUGRADE_OCR_WORKER_PASSWORD" (New-HexSecret)
    Set-EnvValue $Path "EDUGRADE_IMAGE_QUALITY_PASSWORD" (New-HexSecret)
    Set-EnvValue $Path "EDUGRADE_PAGE_PROCESSING_PASSWORD" (New-HexSecret)
}

function Read-DeploymentSettings([string]$Path, [switch]$Effective) {
    $values = @{}
    foreach ($line in Get-Content -LiteralPath $Path -Encoding UTF8) {
        $trimmed = $line.Trim()
        if ($trimmed -eq "" -or $trimmed.StartsWith("#") -or -not $trimmed.Contains("=")) {
            continue
        }
        $parts = $trimmed.Split("=", 2)
        $values[$parts[0].Trim()] = $parts[1].Trim().Trim('"').Trim("'")
    }
    if ($Effective) {
        # 与 Compose 和密钥同步一致，宿主机的显式覆盖优先；读取不打印任何配置值。
        foreach ($entry in Get-ChildItem Env:) {
            if ($entry.Name.StartsWith('EDUGRADE_')) { $values[$entry.Name] = $entry.Value }
        }
    }
    return $values
}

function Assert-GeneratedEnv([string]$Path) {
    $values = Read-DeploymentSettings $Path

    $secretKeys = @(
        "EDUGRADE_POSTGRES_PASSWORD",
        "EDUGRADE_POSTGRES_APP_PASSWORD",
        "EDUGRADE_REDIS_PASSWORD",
        "EDUGRADE_MINIO_ROOT_PASSWORD",
        "EDUGRADE_MINIO_APP_SECRET_KEY",
        "EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY",
        "EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY",
        "EDUGRADE_GRADING_AGENT_TOKEN",
        "EDUGRADE_MATH_VERIFY_TOKEN",
        "EDUGRADE_GRAFANA_ADMIN_PASSWORD",
        "EDUGRADE_OCR_WORKER_PASSWORD",
        "EDUGRADE_IMAGE_QUALITY_PASSWORD",
        "EDUGRADE_PAGE_PROCESSING_PASSWORD"
    )
    foreach ($key in $secretKeys) {
        if (-not $values.ContainsKey($key) -or $values[$key].Length -lt 32) {
            throw "Generated deployment secret is missing or too short: $key"
        }
    }
    if ($values["EDUGRADE_GRADING_AGENT_TOKEN"] -eq $values["EDUGRADE_MATH_VERIFY_TOKEN"]) {
        throw "Generated internal service tokens must be different."
    }
    if ($values["EDUGRADE_MODEL_CREDENTIAL_MASTER_KEY"] -eq $values["EDUGRADE_REVIEW_EVIDENCE_HMAC_KEY"]) {
        throw "Generated model encryption and review evidence secrets must be different."
    }
    if ($values["EDUGRADE_BARCODE_HMAC_KEYS"] -notmatch "^local-v1:[0-9a-f]{64}$") {
        throw "Generated barcode HMAC key has an invalid format."
    }
    if ($values["EDUGRADE_POSTGRES_ADMIN_DSN"] -notlike "*:$($values['EDUGRADE_POSTGRES_PASSWORD'])@postgres:*") {
        throw "Generated PostgreSQL admin DSN does not match its password."
    }
    if ($values["EDUGRADE_POSTGRES_DSN"] -notlike "*:$($values['EDUGRADE_POSTGRES_APP_PASSWORD'])@postgres:*") {
        throw "Generated PostgreSQL application DSN does not match its password."
    }
    if ($values["EDUGRADE_POSTGRES_TENANT_RLS"] -ne "true") {
        throw "Generated PostgreSQL application connection must enable tenant RLS."
    }
}

function Test-DockerDaemon {
    $null = & docker info --format "{{.OSType}}" 2>$null
    return $LASTEXITCODE -eq 0
}

function Wait-DockerDaemon([int]$TimeoutSeconds = 180) {
    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    do {
        if (Test-DockerDaemon) {
            return
        }
        Start-Sleep -Seconds 3
    } while ((Get-Date) -lt $deadline)
    throw "Docker Desktop did not become ready within $TimeoutSeconds seconds."
}

function Ensure-Docker {
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) {
        throw "Docker CLI was not found. Install Docker Desktop and reopen PowerShell."
    }

    if (-not (Test-DockerDaemon)) {
        $programFiles = [Environment]::GetFolderPath("ProgramFiles")
        $dockerDesktop = Join-Path $programFiles "Docker\Docker\Docker Desktop.exe"
        if (-not (Test-Path -LiteralPath $dockerDesktop -PathType Leaf)) {
            throw "Docker daemon is not running and Docker Desktop was not found at $dockerDesktop."
        }
        Write-Step "Starting Docker Desktop"
        Start-Process -FilePath $dockerDesktop -WindowStyle Hidden
        Wait-DockerDaemon
    }

    $dockerOs = (& docker info --format "{{.OSType}}").Trim()
    if ($LASTEXITCODE -ne 0 -or $dockerOs -ne "linux") {
        throw "Docker must be running Linux containers. Current OSType: '$dockerOs'."
    }

    & docker compose version | Out-Host
    if ($LASTEXITCODE -ne 0) {
        throw "Docker Compose v2 is not available."
    }
}

function Read-BootstrapPassword {
    if (-not [string]::IsNullOrWhiteSpace($env:EDUGRADE_BOOTSTRAP_PASSWORD)) {
        return $env:EDUGRADE_BOOTSTRAP_PASSWORD
    }

    $secure = Read-Host "Create the platform_admin password (at least 15 characters)" -AsSecureString
    $pointer = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($secure)
    try {
        return [Runtime.InteropServices.Marshal]::PtrToStringBSTR($pointer)
    } finally {
        [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($pointer)
    }
}

function Assert-BootstrapPassword([string]$Password) {
    if ([string]::IsNullOrWhiteSpace($Password) -or $Password.Length -lt 15) {
        throw "The platform_admin password must contain at least 15 characters."
    }
    $normalized = $Password.Trim().ToLowerInvariant()
    if ($normalized -in @("123456789012345", "passwordpassword", "qwertyuiopasdfgh", "adminadminadmin", "changemechangeme")) {
        throw "The platform_admin password is blocked because it is too common."
    }
}

function Write-InstallMarker {
    $stateLines = @(
        "installed_at=$((Get-Date).ToUniversalTime().ToString('o'))",
        "repository=$repositoryRoot"
    )
    [IO.File]::WriteAllLines($installMarker, $stateLines, [Text.UTF8Encoding]::new($false))
}

foreach ($requiredFile in @(
    $composeFile,
    $envExampleFile,
    $initScript,
    $prepareTlsScript,
    $smokeScript
)) {
    Assert-File $requiredFile
}

$firstInstall = -not (Test-Path -LiteralPath $installMarker -PathType Leaf)
$envExists = Test-Path -LiteralPath $envFile -PathType Leaf
$envCreatedThisRun = $false


# DryRun 只在临时文件中检验生成配置，结束后删除；不会调用 Docker 或写部署 .env。
if ($DryRun) {
    $testEnvFile = [IO.Path]::GetTempFileName()
    try {
        Copy-Item -LiteralPath $envExampleFile -Destination $testEnvFile -Force
        Initialize-DeploymentEnv $testEnvFile
        Assert-GeneratedEnv $testEnvFile
    } finally {
        Remove-Item -LiteralPath $testEnvFile -Force -ErrorAction SilentlyContinue
    }
    Write-Host "Repository: $repositoryRoot"
    Write-Host "Mode: $(if ($firstInstall) { 'first install' } else { 'daily start' })"
    Write-Host "Deployment env exists: $envExists"
    Write-Host "Build requested: $Build"
    Write-Host "Model mode requested: $ModelMode"
    Write-Host "Answer-sheet processing requested: $ProcessingMode (explicit worker switches preserved)"
    Write-Host "Controlled local TLS rotation requested: $RotateLocalCertificate"
    Write-Host "Generated configuration self-test: passed"
    Write-Host "No files or services were changed because -DryRun was used."
    return
}

if ($RotateLocalCertificate -and -not $envExists) {
    throw 'Controlled local TLS rotation requires an existing running deployment and its .env file.'
}

$bootstrapPassword = $null
if ($firstInstall -and -not $SkipBootstrap -and -not $RotateLocalCertificate) {
    # 在下载和构建前完成交互与规则校验；密码仅留进程内，不写模式文件或日志。
    $bootstrapPassword = Read-BootstrapPassword
    Assert-BootstrapPassword $bootstrapPassword
}

if (-not $RotateLocalCertificate) { Ensure-Docker }


# 只为首次创建的配置生成随机密钥；已有配置必须保留，避免数据库密码与持久化数据脱节。
if (-not $envExists) {
    Write-Step "Creating a secure local deployment configuration"
    Copy-Item -LiteralPath $envExampleFile -Destination $envFile
    Initialize-DeploymentEnv $envFile
    Assert-GeneratedEnv $envFile
    $envExists = $true
    $envCreatedThisRun = $true
    Write-Host "Created $envFile with randomly generated local secrets."
} elseif ($firstInstall) {
    Write-Warning "An existing .env was found. It will be preserved; preflight will reject missing required values."
}

if (-not $RotateLocalCertificate) {
    $savedProcessingMode = if (Test-Path -LiteralPath $processingModeFile -PathType Leaf) { (Get-Content -Raw -LiteralPath $processingModeFile).Trim() } else { '' }
    $processingChoice = Resolve-LocalProcessingMode -Requested $ProcessingMode -Saved $savedProcessingMode -ExplicitWorkers ([bool]($EnableOcr -or $EnableQuality -or $EnableProcessing))
    if ($processingChoice -eq 'Enabled') { $EnableOcr = $true; $EnableQuality = $true; $EnableProcessing = $true }
    if ($processingChoice -ne 'Explicit') {
        # 只保存能力选择，不保存凭据或“已就绪”结论；中途失败后仍按原选择重试账号核验与健康检查。
        [IO.File]::WriteAllText($processingModeFile, $processingChoice, [Text.UTF8Encoding]::new($false))
    }
    Write-Host "Answer-sheet processing mode: $processingChoice"
}

Write-Step "Preparing and validating internal TLS certificates"
$tlsPrepare = @{ EnvFile = $envFile; ComposeDirectory = $composeDirectory }
$tlsRotation = @('--env-file', $envFile, '--compose-directory', $composeDirectory, '--apply')
# 只有显式覆盖才传给 Python，首次生成和后续轮换共享生成器的默认有效期。
if ($PSBoundParameters.ContainsKey('LocalCertificateDays')) {
    $tlsPrepare['LocalValidDays'] = $LocalCertificateDays
    $tlsRotation += @('--days', $LocalCertificateDays)
}
$savedMode = ''
if ($ModelMode -eq 'Auto' -and (Test-Path -LiteralPath $modelModeFile -PathType Leaf)) {
    $savedMode = (Get-Content -Raw -LiteralPath $modelModeFile).Trim()
}
$modelSettings = Read-DeploymentSettings $envFile -Effective
$modelUrl = [string]$modelSettings['EDUGRADE_GRADING_MODEL_BASE_URL']
$modelName = [string]$modelSettings['EDUGRADE_GRADING_MODEL_NAME']
$modelVersion = [string]$modelSettings['EDUGRADE_AI_MODEL_VERSION']
$modelKey = [string]$modelSettings['EDUGRADE_GRADING_MODEL_API_KEY']
$modelKeyFile = [string]$modelSettings['EDUGRADE_GRADING_MODEL_API_KEY_FILE']
$adapter = ([string]$modelSettings['EDUGRADE_AI_ADAPTER_TYPE']).Trim()
if (-not $adapter) { $adapter = 'openai_compatible' }
$globalFields = @($modelUrl, $modelName, $modelVersion, $modelKey, $modelKeyFile)
$usesGlobalModel = ($globalFields | Where-Object { -not [string]::IsNullOrWhiteSpace($_) }) -or $adapter -ne 'openai_compatible'
$mode = $ModelMode
if ($mode -ne 'Manual' -and $usesGlobalModel) {
    $uri = $null
    $validEndpoint = [uri]::TryCreate($modelUrl, [UriKind]::Absolute, [ref]$uri) -and
        $uri.Scheme -eq 'https' -and -not $uri.UserInfo -and -not $uri.IsLoopback -and -not $uri.Query -and -not $uri.Fragment
    if (-not $validEndpoint -or -not $modelName.Trim() -or -not $modelVersion.Trim() -or
        -not ($modelKey.Trim() -or $modelKeyFile.Trim()) -or $adapter -notin @('openai_compatible', 'dashscope_native')) {
        throw 'External mode requires a complete global HTTPS model configuration or empty global settings for school-managed APIs. Use -ModelMode Manual to explicitly disable AI grading.'
    }
}
# 学校托管 API 在请求中提供，只有显式选择 External 才能在全局配置为空时使用；Auto 仍按 Manual 启动。
if ($mode -eq 'Auto') { $mode = if ($usesGlobalModel -and $savedMode -ne 'Manual') { 'External' } else { 'Manual' } }
Write-Host "Model runtime mode: $mode"
if (-not $RotateLocalCertificate) { & $prepareTlsScript @tlsPrepare }
$priorModelEnvironment = @{}
try {
if ($mode -eq 'Manual') {
    # 空模型字段通过 Python 子进程传递，PowerShell 5.1 直接设置空值会让 Compose 读回旧连接。
    $manualEnvironment = @{
        EDUGRADE_AI_GRADING_ENABLED = 'false'
        EDUGRADE_MATH_GRADING_V2_ENABLED = 'false'
        EDUGRADE_AI_PROVIDER_KEY = 'openai_compatible'
        EDUGRADE_AI_DEPLOYMENT_KEY = 'api-default'
        EDUGRADE_AI_ADAPTER_TYPE = 'openai_compatible'
        EDUGRADE_AI_DEPLOYMENT_REGION = 'external'
    }
    foreach ($name in $manualEnvironment.Keys) {
        $priorModelEnvironment[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
        [Environment]::SetEnvironmentVariable($name, [string]$manualEnvironment[$name], 'Process')
    }
}
if ($RotateLocalCertificate) {
    # 轮换须复用正常启动的模型环境覆盖，才能核对运行容器的配置摘要。
    $entrypoint = @((Join-Path $composeDirectory 'scripts/rotate-local-tls.py'))
    if ($mode -eq 'Manual') { $entrypoint = @((Join-Path $repositoryRoot 'infra/cli/without_global_grading_model.py')) + $entrypoint }
    & python -B @entrypoint @tlsRotation
    if ($LASTEXITCODE -ne 0) { throw 'Controlled local TLS rotation failed. Review the recovery instructions before continuing.' }
    # 轮换已按运行中的副本数重建消费者；继续初始化会重建其他服务并再次执行迁移。
    return
}
[IO.File]::WriteAllText($modelModeFile, $mode, [Text.UTF8Encoding]::new($false))

Write-Step $(if ($firstInstall) { "Installing EduGrade" } else { "Starting EduGrade" })
$initParameters = @{}
if ($mode -eq 'Manual') { $initParameters['WithoutGlobalGradingModel'] = $true }
$sourceVersion = Get-ApplicationSourceVersion $repositoryRoot
Write-Host "Source revision: $($sourceVersion.commit) / $($sourceVersion.fingerprint.Substring(0,12))"
$builtVersion = $null
if (Test-Path -LiteralPath $buildVersionFile -PathType Leaf) {
    try {
        $builtVersion = Get-Content -Raw -LiteralPath $buildVersionFile | ConvertFrom-Json
        if (-not $builtVersion.PSObject.Properties['fingerprint'] -or ([string]$builtVersion.fingerprint) -notmatch '^[a-f0-9]{64}$' -or -not $builtVersion.PSObject.Properties['commit']) { $builtVersion = $null; throw 'Invalid build version record.' }
    }
    catch { Write-Warning 'The local build version record is unreadable. Use -Build to establish a verified source version.' }
}
if ($builtVersion) {
    Write-Host "Last local build: $($builtVersion.commit) / $(([string]$builtVersion.fingerprint).Substring(0,12))"
    if ($builtVersion.fingerprint -ne $sourceVersion.fingerprint -and -not $Build) {
        throw 'Application sources changed since the last local build. Run start-edugrade.cmd -Build to update core applications; existing data and credentials are preserved.'
    }
} elseif (-not $Build) { Write-Warning 'Existing image source version is unknown. Run start-edugrade.cmd -Build once to record the application source version.' }
$coreImagesReady = $true
$coreImageNames = @(
    $(if ($modelSettings['EDUGRADE_API_GATEWAY_IMAGE']) { $modelSettings['EDUGRADE_API_GATEWAY_IMAGE'] } else { 'edugrade/api-gateway:local' }),
    $(if ($modelSettings['EDUGRADE_GRADING_AGENT_IMAGE']) { $modelSettings['EDUGRADE_GRADING_AGENT_IMAGE'] } else { 'edugrade/grading-agent:local' }),
    $(if ($modelSettings['EDUGRADE_WEB_ADMIN_IMAGE']) { $modelSettings['EDUGRADE_WEB_ADMIN_IMAGE'] } else { 'edugrade/web-admin:local' }),
    $(if ($modelSettings['EDUGRADE_DB_MIGRATE_IMAGE']) { $modelSettings['EDUGRADE_DB_MIGRATE_IMAGE'] } else { 'edugrade/db-migrate:local' })
)
$currentImageIDs = @()
foreach ($imageName in $coreImageNames) {
    $imageID = & docker image inspect --format '{{.Id}}' $imageName 2>$null
    if ($LASTEXITCODE -ne 0) {
        $coreImagesReady = $false
        break
    }
    $currentImageIDs += [string]$imageID
}
if ($coreImagesReady -and $builtVersion -and $builtVersion.PSObject.Properties['images'] -and -not $Build -and ($currentImageIDs -join ',') -ne ($builtVersion.images -join ',')) {
    throw 'Core images changed outside this launcher. Run start-edugrade.cmd -Build to verify the local source/image relationship.'
}
$workerProfiles = [Environment]::GetEnvironmentVariable('COMPOSE_PROFILES','Process')
if ($null -eq $workerProfiles) { $workerProfiles = $modelSettings['COMPOSE_PROFILES'] }
$workerProfiles = @($workerProfiles -split ',' | ForEach-Object { $_.Trim() } | Where-Object { $_ -in @('ocr','quality','processing','math','*') })
$workerBuildRequested = $EnableOcr -or $EnableQuality -or $EnableProcessing -or $EnableMathVerification -or $workerProfiles.Count -gt 0
if (-not $Build -and -not $envCreatedThisRun -and $coreImagesReady -and (-not $workerBuildRequested -or $builtVersion)) {
    # 启用 Worker 时只有已核验来源的核心镜像才能复用；旧镜像可能尚无受限账号配置命令。
    $initParameters["SkipBuild"] = $true
    if ($workerBuildRequested) { $initParameters['BuildWorkers'] = $true }
}
if ($EnableOcr) { $initParameters["EnableOcr"] = $true }
if ($EnableQuality) { $initParameters["EnableQuality"] = $true }
if ($EnableProcessing) { $initParameters["EnableProcessing"] = $true }
if ($EnableSubjectiveGrading) { $initParameters["EnableSubjectiveGrading"] = $true }
if ($EnableMathVerification) { $initParameters["EnableMathVerification"] = $true }
if ($processingChoice -eq 'Disabled') { $initParameters["DisableAnswerSheetWorkers"] = $true }
if ($EnableObservability) { $initParameters["EnableObservability"] = $true }

& $initScript @initParameters
if ($LASTEXITCODE -ne 0) {
    throw "EduGrade initialization failed."
}
if (-not $initParameters.ContainsKey('SkipBuild')) {
    $afterBuildVersion = Get-ApplicationSourceVersion $repositoryRoot
    if ($afterBuildVersion.fingerprint -ne $sourceVersion.fingerprint) {
        throw 'Services started, but application sources changed during the build. No verified build record was written. Run start-edugrade.cmd -Build again from a stable checkout.'
    }
    # 只在构建与服务健康检查成功后记录来源；失败不能把旧镜像标成已更新。
    $sourceVersion['images'] = @($coreImageNames | ForEach-Object {
        $builtImageID = & docker image inspect --format '{{.Id}}' $_
        if ($LASTEXITCODE -ne 0) { throw 'Cannot verify a newly built core image.' }
        [string]$builtImageID
    })
    [IO.File]::WriteAllText($buildVersionFile, ($sourceVersion | ConvertTo-Json), [Text.UTF8Encoding]::new($false))
}

# 初始化可能更新 .env；认证冒烟和启动地址使用同一份最终部署设置。
$deploymentSettings = Read-DeploymentSettings $envFile -Effective
$apiPort = if ([string]::IsNullOrWhiteSpace($deploymentSettings["EDUGRADE_API_PORT"])) { "8080" } else { $deploymentSettings["EDUGRADE_API_PORT"] }
$publicPort = if ([string]::IsNullOrWhiteSpace($deploymentSettings["EDUGRADE_NGINX_HTTP_PORT"])) { "8088" } else { $deploymentSettings["EDUGRADE_NGINX_HTTP_PORT"] }
$sessionCookieName = if ([string]::IsNullOrWhiteSpace($deploymentSettings["EDUGRADE_SESSION_COOKIE_NAME"])) { "edugrade_session" } else { $deploymentSettings["EDUGRADE_SESSION_COOKIE_NAME"] }
$apiUrl = "http://127.0.0.1:$apiPort"
$publicUrl = "http://127.0.0.1:$publicPort"

if ($firstInstall -and -not $SkipBootstrap) {
    Write-Step "Creating the first platform administrator"
    try {
        $env:EDUGRADE_BOOTSTRAP_PASSWORD = $bootstrapPassword
        Push-Location $composeDirectory
        try {
            & docker compose --env-file $envFile -f $composeFile run --rm --no-deps -e EDUGRADE_BOOTSTRAP_PASSWORD api-gateway bootstrap-admin
            if ($LASTEXITCODE -ne 0) {
                throw "Creating platform_admin failed."
            }
        } finally {
            Pop-Location
        }

        # 在带认证的冒烟测试前持久化初始化边界，
        # 避免暂时的 HTTP 失败导致第二次初始化。
        Write-InstallMarker
        $env:EDUGRADE_SMOKE_TENANT_CODE = "platform"
        $env:EDUGRADE_SMOKE_USERNAME = "platform_admin"
        $env:EDUGRADE_SMOKE_PASSWORD = $bootstrapPassword
        & $smokeScript -ApiUrl $apiUrl -PublicUrl $publicUrl -SessionCookieName $sessionCookieName
        if ($LASTEXITCODE -ne 0) {
            throw "Authenticated smoke testing failed."
        }
    } finally {
        Remove-Item Env:EDUGRADE_BOOTSTRAP_PASSWORD -ErrorAction SilentlyContinue
        Remove-Item Env:EDUGRADE_SMOKE_TENANT_CODE -ErrorAction SilentlyContinue
        Remove-Item Env:EDUGRADE_SMOKE_USERNAME -ErrorAction SilentlyContinue
        Remove-Item Env:EDUGRADE_SMOKE_PASSWORD -ErrorAction SilentlyContinue
        $bootstrapPassword = $null
    }
}

if (-not (Test-Path -LiteralPath $installMarker -PathType Leaf)) {
    Write-InstallMarker
}

Write-Host ""
Write-Host "EduGrade management is ready." -ForegroundColor Green
Write-Host "Web: $publicUrl"
Write-Host "Tenant: platform"
Write-Host "Username: platform_admin"
Write-Host "OCR: $EnableOcr | image quality: $EnableQuality | page processing: $EnableProcessing | math verification: $EnableMathVerification"
if ($processingChoice -eq 'Disabled') { Write-Host 'Answer-sheet processing is disabled. To enable the full local pipeline, run start-edugrade.cmd -ProcessingMode Enabled.' }
Write-Host 'Local HTTP workers use restricted service accounts and a service-login check. Existing passwords are preserved. See infra/docker-compose/README.md.'
$runningServices = @(& docker compose --env-file $envFile -f $composeFile ps --status running --services)
if ($LASTEXITCODE -eq 0) {
    foreach ($capability in @(@('OCR', 'ocr-worker'), @('Image quality', 'image-quality-worker'), @('Page processing', 'page-processing-worker'))) {
        Write-Host "$($capability[0]): $(if ($capability[1] -in $runningServices) { 'worker running; verify the first business task' } else { 'not enabled' })"
    }
}
if (-not $NoBrowser) {
    Start-Process $publicUrl
}
} finally {
    foreach ($name in $priorModelEnvironment.Keys) {
        if ($null -eq $priorModelEnvironment[$name]) {
            # 新版 PowerShell 的 .NET 调用可能留下空值，下一次启动会用它覆盖 .env。
            Remove-Item -LiteralPath "Env:$name" -ErrorAction SilentlyContinue
        } else {
            [Environment]::SetEnvironmentVariable($name, $priorModelEnvironment[$name], 'Process')
        }
    }
}
