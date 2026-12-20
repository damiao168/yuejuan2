param(
    [switch]$Build,
    [switch]$BuildWorkers,
    [switch]$AllProfiles,
    [string[]]$BuildService = @()
)

$ErrorActionPreference = "Stop"
if (-not $AllProfiles) {
    if ($BuildWorkers -or $BuildService.Count) { throw 'Advanced worker/service builds require -AllProfiles. Use start-edugrade.cmd for the normal daily workflow.' }
    # 普通启动统一复用已保存模式；全部profile只作为显式开发工具保留。
    & (Join-Path $PSScriptRoot 'launch-local.ps1') -Build:$Build
    return
}
$repositoryRoot = Resolve-Path (Join-Path $PSScriptRoot "..")
$composeDirectory = Join-Path $repositoryRoot "infra\docker-compose"
$composeFile = Join-Path $composeDirectory "docker-compose.yml"
$envFile = Join-Path $composeDirectory ".env"
. (Join-Path $composeDirectory 'scripts/subjective-worker-cutover.ps1')

if (-not (Test-Path -LiteralPath $envFile -PathType Leaf)) {
    throw "Missing $envFile. Copy infra/docker-compose/.env.example to .env and configure it first."
}

$composeArguments = @(
    "compose",
    "--env-file", $envFile,
    "-f", $composeFile,
    "--profile", "*"
)

# 使用实际渲染的项目和 Go Worker 配置，完整配置留在进程内。
$renderedCompose = & docker @composeArguments config --format json
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
$composeConfiguration = ConvertFrom-Json -InputObject ($renderedCompose -join "`n")
$workerSettings = $composeConfiguration.services.'edugrade-worker'
$subjectiveGradingEnabled = Test-SubjectiveGradingWorkerEnabled $workerSettings

$dailyBuildServices = @("api-gateway", "grading-agent", "web-admin")
$workerBuildServices = @(
    "image-quality-worker",
    "math-verification-worker",
    "page-processing-worker",
    "ocr-worker"
)
$knownBuildServices = $dailyBuildServices + $workerBuildServices

if ($Build) {
    if ($BuildService.Count -gt 0) {
        $buildTargets = @($BuildService | Select-Object -Unique)
    } elseif ($BuildWorkers) {
        $buildTargets = @($knownBuildServices | Select-Object -Unique)
    } else {
        # 日常开发只重建应用；Worker 镜像由显式参数控制。
        $buildTargets = $dailyBuildServices
    }
    $unknownTargets = @($buildTargets | Where-Object { $_ -notin $knownBuildServices })
    if ($unknownTargets.Count -gt 0) {
        throw "Unknown build service(s): $($unknownTargets -join ', '). Allowed: $($knownBuildServices -join ', ')"
    }
    Write-Host "Rebuilding: $($buildTargets -join ', ')"
    & docker @composeArguments "build" @buildTargets
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} else {
    Write-Host "Starting services with existing images (use -Build after application source changes)..."
}

if ($subjectiveGradingEnabled) { Assert-SubjectiveWorkerCutoverImage $workerSettings.image }
Stop-RetiredSubjectiveWorker $composeConfiguration.name

Write-Host "Starting all configured services without rebuilding unrelated worker images..."
& docker @composeArguments "up" "-d"
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
