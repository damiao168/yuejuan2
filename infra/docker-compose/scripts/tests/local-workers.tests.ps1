$ErrorActionPreference = 'Stop'
$testRoot = Join-Path ([IO.Path]::GetTempPath()) ('edugrade-worker-provision-tests-' + [guid]::NewGuid().ToString('N'))
$composeRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$scripts = Join-Path $testRoot 'scripts'
$compose = Join-Path (Join-Path $testRoot 'infra') 'docker-compose'
$scriptRoot = Join-Path $compose 'scripts'
$python = Get-Command python -CommandType Application -ErrorAction Stop | Select-Object -First 1
$testCases = @(
    'PortableInitTest.test_local_account_provision_and_role_check_before_optional_start'
    'PortableInitTest.test_unhealthy_sibling_aborts_readiness'
    'PortableInitTest.test_disable_processing_still_stops_all_writers'
    'PortableInitTest.test_disabled_grading_still_retires_legacy_worker'
)
& $python.Source -B (Join-Path $composeRoot 'scripts/test_portable_init.py') -v @testCases
if ($LASTEXITCODE -ne 0) { throw 'Portable Worker initialization tests failed.' }

$global:LocalWorkerProvisionFixture = @{
    Calls = [Collections.Generic.List[string]]::new(); UnsupportedImage = $false
    RunningSubjective = $true; LegacyID = ('a' * 64)
}
function global:docker {
    $arguments = @($args)
    $global:LocalWorkerProvisionFixture.Calls.Add(($arguments -join ' '))
    $global:LASTEXITCODE = 0
    if ($arguments -contains '--check-subjective-worker-cutover') {
        if ($global:LocalWorkerProvisionFixture.UnsupportedImage) { $global:LASTEXITCODE = 2 }
    } elseif ($arguments[0] -eq 'ps' -and $arguments -contains '--quiet') {
        if ($arguments.Count -ne 7 -or $arguments[3] -cne '--filter' -or $arguments[4] -cne 'label=com.docker.compose.project=worker-fixture' -or
            $arguments[5] -cne '--filter' -or $arguments[6] -cne 'label=com.docker.compose.service=subjective-grading-worker') {
            throw 'Obsolete container lookup must be scoped solely by the exact project and service labels.'
        }
        if ($global:LocalWorkerProvisionFixture.RunningSubjective) { $global:LocalWorkerProvisionFixture.LegacyID }
    } elseif ($arguments[0] -eq 'stop') {
        if ($arguments.Count -ne 2 -or $arguments[1] -cne $global:LocalWorkerProvisionFixture.LegacyID) { throw 'Stopped an unexpected retired Worker.' }
    } elseif ($arguments -contains '--format' -and $arguments -contains 'config') {
        @{
            name = 'worker-fixture'
            services = @{
                'edugrade-worker' = @{
                    image = 'fixture-api:local'
                    environment = @{ EDUGRADE_AI_GRADING_ENABLED = 'true' }
                }
            }
        } | ConvertTo-Json -Depth 6 -Compress
    }
}
function Assert([bool]$Condition,[string]$Message) { if (-not $Condition) { throw $Message } }

try {
    # 高级入口直接启动现有项目，因此单独验证它也会先核对镜像并停止旧消费者。
    New-Item -ItemType Directory -Path $scripts, $scriptRoot -Force | Out-Null
    $launcherPath = Join-Path $scripts 'start-local.ps1'
    $cutoverPath = Join-Path $scriptRoot 'subjective-worker-cutover.ps1'
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot '../../../../scripts/start-local.ps1') -Destination $launcherPath
    Copy-Item -LiteralPath (Join-Path $composeRoot 'scripts/subjective-worker-cutover.ps1') -Destination $cutoverPath
    'EDUGRADE_ENV=local' | Set-Content -LiteralPath (Join-Path $compose '.env')
    'services: {}' | Set-Content -LiteralPath (Join-Path $compose 'docker-compose.yml')
    & $launcherPath -AllProfiles -Build -BuildWorkers | Out-Null
    $calls = $global:LocalWorkerProvisionFixture.Calls.ToArray()
    Assert ($calls[-4] -match '--check-subjective-worker-cutover$' -and $calls[-2] -ceq "stop $($global:LocalWorkerProvisionFixture.LegacyID)") 'The advanced launcher must verify the image and stop the old consumer before native startup.'
    Assert (-not ($calls -match ' (?:up|build) .*subjective-grading-worker')) 'The advanced launcher must omit Python builds and starts in native mode.'
    Assert ($calls[-1] -match '--profile \* up -d$') 'The advanced launcher must keep all configured services.'
    $global:LocalWorkerProvisionFixture.UnsupportedImage = $true
    $global:LocalWorkerProvisionFixture.Calls.Clear()
    $failure = ''
    try { & $launcherPath -AllProfiles | Out-Null } catch { $failure = $_.Exception.Message }
    Assert ($failure -match 'must include the standalone subjective grader') 'The advanced launcher must reject cached images without registered queue support.'
    Assert (-not ($global:LocalWorkerProvisionFixture.Calls -match '(^| )stop | up ')) 'An unsupported cached image must leave the old consumer running.'
    $global:LocalWorkerProvisionFixture.UnsupportedImage = $false
    $global:LocalWorkerProvisionFixture.RunningSubjective = $false
    $global:LocalWorkerProvisionFixture.Calls.Clear()
    & $launcherPath -AllProfiles | Out-Null
    Assert (-not ($global:LocalWorkerProvisionFixture.Calls -match '(^| )stop ')) 'A project without an old container must not issue a stop.'
    Write-Host 'Local Worker isolated tests passed: provisioning, replica recovery, and advanced launcher cutover.'
} finally {
    Remove-Item Function:\docker -ErrorAction SilentlyContinue
    Remove-Variable LocalWorkerProvisionFixture -Scope Global -ErrorAction SilentlyContinue
    if (Test-Path -LiteralPath $testRoot -PathType Container) {
        $resolvedTestRoot = (Resolve-Path -LiteralPath $testRoot).Path
        $resolvedTemporaryRoot = (Resolve-Path -LiteralPath ([IO.Path]::GetTempPath())).Path
        if (-not [string]::Equals((Split-Path -Parent $resolvedTestRoot), $resolvedTemporaryRoot.TrimEnd('\', '/'), [StringComparison]::OrdinalIgnoreCase)) {
            throw 'Refusing cleanup outside temporary directory.'
        }
        Remove-Item -LiteralPath $resolvedTestRoot -Recurse -Force
    }
}
