param([string]$PostgresTestURL = $env:EDUGRADE_RECOVERY_TEST_DATABASE_URL)
$ErrorActionPreference = 'Stop'
$scriptDirectory = Split-Path -Parent $PSScriptRoot
. (Join-Path $scriptDirectory 'recovery-common.ps1')
$testRoot = Join-Path ([IO.Path]::GetTempPath()) ('edugrade-recovery-tests-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $testRoot | Out-Null
$composeFile = (Resolve-Path -LiteralPath (Join-Path $scriptDirectory '../docker-compose.yml')).Path
$envFile = Join-Path $testRoot 'test.env'
@('EDUGRADE_ENV=test', 'EDUGRADE_POSTGRES_USER=fixture', 'EDUGRADE_POSTGRES_DB=source', 'EDUGRADE_FILE_BUCKET=source-bucket') | Set-Content -LiteralPath $envFile
$script:passed = 0
function Assert([bool]$Condition, [string]$Message) { if (-not $Condition) { throw $Message } }
function Expect-Failure([scriptblock]$Action, [string]$Pattern) {
  $failure = $null
  try { & $Action | Out-Null } catch { $failure = $_.Exception.Message }
  Assert ($failure -and $failure -match $Pattern) "Expected failure matching '$Pattern', got '$failure'."
}
function Test-Case([string]$Name, [scriptblock]$Action) {
  Reset-Mock
  & $Action
  $script:passed++
  Write-Host "PASS $Name"
}
function Reset-Mock {
  $global:recoveryMock = @{
    Calls = [Collections.Generic.List[object]]::new()
    Running = @('pg-id', 'minio-id', 'api-id', 'worker-id', 'future-id')
    InitialWriters = @('api-id', 'worker-id', 'future-id')
    StudentGateway = $false
    StudentGatewayId = '8' * 64
    Failure = ''; Remapped = $false; TargetBucket = ''
    Bytes = [Text.Encoding]::UTF8.GetBytes('fixture-object-bytes')
    SourceReference = $null
  }
  $hash = [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($global:recoveryMock.Bytes)).ToLowerInvariant()
  $global:recoveryMock.SourceReference = @{ id = 'fixture-asset'; storage_bucket = 'source-bucket'; storage_key = 'tenant/file.dat'; size_bytes = $global:recoveryMock.Bytes.Length; hash_sha256 = $hash }
}
function New-BackupFixture {
  $root = Join-Path $testRoot ([guid]::NewGuid().ToString('N'))
  $objects = Join-Path $root 'objects'
  New-Item -ItemType Directory -Path (Join-Path $objects 'tenant') | Out-Null
  [IO.File]::WriteAllBytes((Join-Path $objects 'tenant/file.dat'), $global:recoveryMock.Bytes)
  Set-Content -LiteralPath (Join-Path $root 'database.dump') -Value 'synthetic dump'
  @{ scope = 'active-and-orphan-recovered'; objects = @($global:recoveryMock.SourceReference) } | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $root 'references.json')
  $files = @(Get-ChildItem -LiteralPath $root -File -Recurse | ForEach-Object { @{ path = $_.FullName.Substring($root.Length + 1); bytes = $_.Length; sha256 = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash.ToLowerInvariant() } })
  @{ format_version = 3; created_at = '2026-09-26T00:00:00Z'; compose_project = 'backup-source'; applied_migration_count = 1; postgres_file = 'database.dump'; minio_directory = 'objects'; references_file = 'references.json'; source_bucket = $global:recoveryMock.SourceReference.storage_bucket; maintenance_boundary = 'compose-writers-stopped'; files = $files } | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath (Join-Path $root 'manifest-fixture.json')
  return $root
}
function Invoke-TestRestore([string]$Root, [hashtable]$Overrides = @{}) {
  $parameters = @{ PostgresDump = (Join-Path $Root 'database.dump'); TargetDatabase = 'isolated_fixture'; TargetBucket = 'target-bucket'; ComposeFile = $composeFile; EnvFile = $envFile; ConfirmRestore = $true; CreateTargetDatabase = $true }
  foreach ($key in $Overrides.Keys) { $parameters[$key] = $Overrides[$key] }
  & (Join-Path $scriptDirectory 'restore.ps1') @parameters
}
function Assert-WritersRestored {
  $starts = @($global:recoveryMock.Calls | Where-Object { $_[0] -eq 'start' })
  Assert ($starts.Count -eq 1) 'Expected one restart of the original writers.'
  Assert (($starts[0][1..($starts[0].Count - 1)] -join ',') -eq ($global:recoveryMock.InitialWriters -join ',')) 'Restart must include exactly the original running writer IDs.'
}
function Assert-WritersUntouched {
  Assert (@($global:recoveryMock.Calls | Where-Object { $_[0] -in @('stop', 'start') }).Count -eq 0) 'An isolated restore must not stop or restart application writers.'
}
# 所有 Docker 调用均被拦截；本测试不会启动或连接 Docker 守护进程。
$originalExitCode = Get-Variable -Name LASTEXITCODE -ValueOnly -Scope Global -ErrorAction Ignore
function global:docker {
  $arguments = @($args)
  $global:recoveryMock.Calls.Add($arguments)
  $global:LASTEXITCODE = 0
  $command = $arguments -join ' '
  $studentGatewayId = $global:recoveryMock.StudentGatewayId
  if ($arguments[0] -eq 'stop') {
    $global:recoveryMock.Running = @('pg-id', 'minio-id')
    if ($global:recoveryMock.Failure -eq 'stop') { $global:LASTEXITCODE = 1 }
    return
  }
  if ($arguments[0] -eq 'start') { $global:recoveryMock.Running = @('pg-id', 'minio-id') + $global:recoveryMock.InitialWriters; return }
  if ($command -match 'config --format json$') {
    $identities = @{ EDUGRADE_FILE_BUCKET = 'source-bucket'; EDUGRADE_MINIO_APP_ACCESS_KEY = 'fixture-app'; EDUGRADE_MINIO_APP_SECRET_KEY = 'synthetic-recovery-only'; EDUGRADE_MINIO_USE_SSL = 'false' }
    $api = $identities.Clone()
    $api.EDUGRADE_ENV = if ($global:recoveryMock.Failure -eq 'production-like') { 'staging' } else { 'test' }
    $api.EDUGRADE_MINIO_ENDPOINT = 'minio:9000'
    $api.EDUGRADE_POSTGRES_DSN = 'postgresql://app:synthetic@postgres:5432/source?sslmode=disable'
    if ($global:recoveryMock.Failure -eq 'identity-config') { $api.EDUGRADE_MINIO_APP_ACCESS_KEY = 'different-fixture-app' }
    if ($global:recoveryMock.Failure -eq 'identity-root') { $identities.EDUGRADE_MINIO_ROOT_USER = $identities.EDUGRADE_MINIO_APP_ACCESS_KEY }
    $services = @{
      'postgres' = @{ environment = @{ POSTGRES_DB = 'source'; POSTGRES_USER = 'fixture' } }
      'api-gateway' = @{ environment = $api }
      'minio-init' = @{ environment = $identities }
    }
    if ($global:recoveryMock.StudentGateway -and $command -match '--profile \* ') {
      $services['student-api-gateway'] = @{ environment = $api }
    }
    return (ConvertTo-Json -InputObject @{ services = $services } -Depth 6 -Compress)
  }
  if ($arguments[0] -eq 'inspect') {
    if ($command -match 'com.docker.compose.service') {
      if ($arguments[-1] -eq $studentGatewayId) { return 'student-api-gateway' }
      return @{ 'pg-id' = 'postgres'; 'minio-id' = 'minio'; 'api-id' = 'api-gateway'; 'worker-id' = 'page-processing-worker'; 'future-id' = 'future-writer' }[$arguments[-1]]
    }
    if ($command -match 'json .Config.Labels') { return '{"com.docker.compose.project":"fixture"}' }
    if ($command -match 'com.docker.compose.project') { return 'fixture' }
    if ($command -match 'json .Config.Env') {
      if ($arguments[-1] -eq 'pg-id') {
        $db = if ($global:recoveryMock.Failure -eq 'database-deployed') { 'old_active_db' } else { 'source' }
        return (ConvertTo-Json -InputObject @("POSTGRES_DB=$db", 'POSTGRES_USER=fixture') -Compress)
      }
      if ($arguments[-1] -eq 'minio-id') {
        $root = if ($global:recoveryMock.Failure -eq 'identity-live-root') { 'fixture-app' } else { 'fixture-root' }
        return (ConvertTo-Json -InputObject @("MINIO_ROOT_USER=$root") -Compress)
      }
      $student = $arguments[-1] -eq $studentGatewayId
      $key = if ($global:recoveryMock.Failure -eq 'identity-deployed' -or ($student -and $global:recoveryMock.Failure -eq 'student-identity')) { 'old-fixture-key' } else { 'fixture-app' }
      $ssl = if ($global:recoveryMock.Failure -eq 'tls-deployed') { 'true' } else { 'false' }
      $endpoint = if ($global:recoveryMock.Failure -eq 'endpoint-deployed') { 'old-minio:9000' } else { 'minio:9000' }
      $database = if ($global:recoveryMock.Failure -eq 'gateway-database-deployed' -or ($student -and $global:recoveryMock.Failure -eq 'student-database')) { 'old_active_db' } else { 'source' }
      $environment = if ($global:recoveryMock.Failure -eq 'production-like') { 'staging' } else { 'test' }
      return (ConvertTo-Json -InputObject @("EDUGRADE_ENV=$environment", 'EDUGRADE_FILE_BUCKET=source-bucket', "EDUGRADE_POSTGRES_DSN=postgresql://app:synthetic@postgres:5432/$database", "EDUGRADE_MINIO_ENDPOINT=$endpoint", "EDUGRADE_MINIO_USE_SSL=$ssl", "EDUGRADE_MINIO_APP_ACCESS_KEY=$key", 'EDUGRADE_MINIO_APP_SECRET_KEY=synthetic-recovery-only') -Compress)
    }
    return '/fixture|fixture-image|sha256:fixture'
  }
  if ($arguments[0] -eq 'ps' -and $arguments -contains 'label=com.docker.compose.service=student-api-gateway') {
    Assert ($arguments -contains 'label=com.docker.compose.project=fixture') 'Student gateways must be scoped to the restore project.'
    if ($global:recoveryMock.StudentGateway -and ($arguments -contains '--all' -or $studentGatewayId -in $global:recoveryMock.Running)) {
      return "$studentGatewayId|False"
    }
    return
  }
  if ($command -match ' ps --status running -q$') { return ($global:recoveryMock.Running | Where-Object { $_ -ne $studentGatewayId }) }
  if ($command -match ' ps --all -q api-gateway$') { return 'api-id' }
  if ($command -match ' ps -q postgres$') { return 'pg-id' }
  if ($command -match ' ps -q minio$') { if ($global:recoveryMock.Failure -ne 'minio-stopped') { return 'minio-id' }; return }
  if ($command -match ' ps -q$') { return $global:recoveryMock.Running }
  if ($arguments[0] -eq 'cp') { if ($arguments[1] -like 'pg-id:*') { Set-Content -LiteralPath $arguments[2] -Value 'synthetic dump' }; return }
  if ($command -match 'pg_restore --list') {
    if ($global:recoveryMock.Failure -eq 'dump-list') { $global:LASTEXITCODE = 1 }
    if ($global:recoveryMock.Failure -eq 'student-resumed') { $global:recoveryMock.Running += $studentGatewayId }
    return
  }
  if ($command -match '\bcreatedb\b') {
    if ($global:recoveryMock.Failure -eq 'database-exists') { $global:LASTEXITCODE = 1 }
    return
  }
  if ($command -match '^exec pg-id dropdb\b') {
    if ($global:recoveryMock.Failure -eq 'cleanup') { $global:LASTEXITCODE = 1 }
    return
  }
  if ($command -match 'pg_restore|dropdb| rm -f ') { return }
  if ($command -match 'psql') {
    $query = if ($command.EndsWith('-f -')) { $input -join "`n" } else { $arguments[-1] }
    if ($query -match '\$restore_grant_cache\$') {
      $database = $arguments[[Array]::IndexOf($arguments, '-d') + 1]
      Assert ($database -in @('source', 'isolated_fixture')) 'Cache reset must use the verified restore target.'
      Assert ($arguments -contains 'ON_ERROR_STOP=1') 'A reset SQL failure must reach the restore caller.'
      if ($database -eq 'source') {
        Assert (@($global:recoveryMock.Running | Where-Object { $_ -in $global:recoveryMock.InitialWriters }).Count -eq 0) 'Reset of the primary cache must run while writers are stopped.'
      }
      if ($global:recoveryMock.Failure -eq 'grant-reset') { $global:LASTEXITCODE = 1; return }
      if ($global:recoveryMock.Failure -eq 'grant-reset-unconfirmed') { return }
      return 'DO'
    }
    if ($query -match 'max\(left\(filename, 6\)\)') { return '1|000001' }
    if ($query -match "UPDATE public.file_asset SET storage_bucket='([^']+)'") {
      if ($global:recoveryMock.Failure -eq 'file-guard') { $global:LASTEXITCODE = 1; return }
      $global:recoveryMock.Remapped = $true
      $global:recoveryMock.TargetBucket = $Matches[1]
      return 'COMMIT'
    }
    if ($query -match 'json_agg') {
      $reference = $global:recoveryMock.SourceReference.Clone()
      if ($global:recoveryMock.Remapped) { $reference.storage_bucket = $global:recoveryMock.TargetBucket }
      if ($global:recoveryMock.Failure -eq 'reference') { $reference.storage_key = 'tenant/other.dat' }
      return ConvertTo-Json -InputObject @($reference) -Compress
    }
    if ($global:recoveryMock.Failure -eq 'schema' -and $query -match 'FROM public\.schema_migration') { return '2' }
    return '1'
  }
  if ($command -match 'mc mb') {
    if ($global:recoveryMock.Failure -eq 'bucket-exists') { $global:LASTEXITCODE = 1 }
    return
  }
  if ($command -match 'mc rb --force') { return }
  if ($command -match 'mc mirror') {
    if ($global:recoveryMock.Failure -eq 'mirror') { $global:LASTEXITCODE = 1; return }
    if ($global:recoveryMock.Failure -eq 'application-read' -and $command -match 'EDUGRADE_MINIO_APP_ACCESS_KEY') { $global:LASTEXITCODE = 1; return }
    $volume = $arguments[[Array]::IndexOf($arguments, '-v') + 1]
    $destination = $null
    if ($volume -match '^(.*):/verification$') { $destination = $Matches[1] }
    if ($destination) {
      New-Item -ItemType Directory -Force -Path (Join-Path $destination 'tenant') | Out-Null
      $bytes = $global:recoveryMock.Bytes
      if ($global:recoveryMock.Failure -eq 'object') { $bytes = [Text.Encoding]::UTF8.GetBytes('fixture-object-bytex') }
      [IO.File]::WriteAllBytes((Join-Path $destination 'tenant/file.dat'), $bytes)
    }
    return
  }
  throw "Unexpected mocked Docker operation: $command"
}

try {
  Test-Case 'path equality follows host filesystem case conventions' {
    $ignoreCase = [Environment]::OSVersion.Platform -eq [PlatformID]::Win32NT
    Assert ((Test-RecoveryPathEqual (Join-Path $testRoot 'Object') (Join-Path $testRoot 'object')) -eq $ignoreCase) 'Path comparison must be case-sensitive outside Windows.'
    Assert (Test-RecoveryPathEqual (Join-Path $testRoot 'objects/') (Join-Path $testRoot 'objects')) 'Trailing directory separators must not change path identity.'
  }
  Test-Case 'valid paired backup verifies references' {
    $fixture = New-BackupFixture
    $result = & (Join-Path $scriptDirectory 'verify-backup.ps1') -BackupDirectory $fixture | ConvertFrom-Json
    Assert ($result.valid -and $result.reference_count -eq 1) 'Expected valid paired evidence.'
  }
  Test-Case 'unlisted dump rejected before any Docker action' {
    $fixture = New-BackupFixture
    $alternate = Join-Path $fixture 'other.dump'
    Set-Content -LiteralPath $alternate -Value 'other'
    Expect-Failure { Invoke-TestRestore $fixture @{ PostgresDump = $alternate } } 'not covered|not the dump'
    Assert ($global:recoveryMock.Calls.Count -eq 0) 'No Docker call is allowed for invalid inputs.'
  }
  Test-Case 'even a listed alternate dump is not selectable' {
    $fixture = New-BackupFixture
    $alternate = Join-Path $fixture 'other.dump'
    Set-Content -LiteralPath $alternate -Value 'other'
    $manifestPath = Join-Path $fixture 'manifest-fixture.json'
    $manifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
    $manifest.files += @{ path = 'other.dump'; bytes = (Get-Item $alternate).Length; sha256 = (Get-FileHash $alternate).Hash }
    $manifest | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath $manifestPath
    Expect-Failure { Invoke-TestRestore $fixture @{ PostgresDump = $alternate } } 'not the dump'
    Assert ($global:recoveryMock.Calls.Count -eq 0) 'No Docker call is allowed for mismatched inputs.'
  }
  if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) {
    Test-Case 'case-distinct listed dump cannot replace manifest dump on Linux' {
      $fixture = New-BackupFixture
      $alternate = Join-Path $fixture 'DATABASE.dump'
      Set-Content -LiteralPath $alternate -Value 'alternate dump'
      $manifestPath = Join-Path $fixture 'manifest-fixture.json'
      $manifest = Get-Content -LiteralPath $manifestPath -Raw | ConvertFrom-Json
      $manifest.files += @{ path = 'DATABASE.dump'; bytes = (Get-Item $alternate).Length; sha256 = (Get-FileHash $alternate).Hash }
      $manifest | ConvertTo-Json -Depth 6 | Set-Content -LiteralPath $manifestPath
      Expect-Failure { Invoke-TestRestore $fixture @{ PostgresDump = $alternate } } 'not the dump'
      Assert ($global:recoveryMock.Calls.Count -eq 0) 'Case-distinct dump must fail before Docker.'
    }
  }
  Test-Case 'missing or unrelated MinIO path rejected before mutation' {
    $fixture = New-BackupFixture
    Expect-Failure { Invoke-TestRestore $fixture @{ MinioBackupDirectory = (Join-Path $fixture 'missing') } } 'does not exist|Cannot find'
    Expect-Failure { Invoke-TestRestore $fixture @{ MinioBackupDirectory = $testRoot } } 'not the directory'
    Assert ($global:recoveryMock.Calls.Count -eq 0) 'Missing/mismatched objects must be detected before stopping writers.'
  }
  Test-Case 'manifest-covered object corruptions fail before Docker' {
    $fixture = New-BackupFixture
    [IO.File]::WriteAllBytes((Join-Path $fixture 'objects/tenant/file.dat'), [Text.Encoding]::UTF8.GetBytes('fixture-object-bytex'))
    Expect-Failure { Invoke-TestRestore $fixture } 'hash mismatch'
    Assert ($global:recoveryMock.Calls.Count -eq 0) 'Corrupt input must not reach Docker.'
  }
  Test-Case 'isolated restore validates downloaded bytes and remaps without stopping application writers' {
    $fixture = New-BackupFixture
    Invoke-TestRestore $fixture
    Assert $global:recoveryMock.Remapped 'Expected the database bucket remap.'
    $calls = @($global:recoveryMock.Calls | ForEach-Object { $_ -join ' ' })
    Assert (@($calls | Where-Object { $_ -match ':/verification' }).Count -eq 1) 'Actual target object bytes must be downloaded.'
    $verify = [Array]::FindIndex($calls, [Predicate[object]]{ param($x) $x -match ':/verification' })
    $remap = [Array]::FindIndex($calls, [Predicate[object]]{ param($x) $x -match 'psql.* -f -$' })
    Assert ($verify -ge 0 -and $verify -lt $remap) 'Bucket references must remain unchanged until the actual bytes verify.'
    Assert (@($calls | Where-Object { $_ -match '\bdropdb\b|pg_restore .*--clean|mc mb --ignore-existing' }).Count -eq 0) 'Isolated restore must use create-only operations.'
    Assert (@($calls | Where-Object { $_ -match ' -d isolated_fixture ' -and $_ -match '\$restore_grant_cache\$' }).Count -eq 1) 'Isolated restore must reset the authorization cache only in its own database.'
    Assert-WritersUntouched
  }
  foreach ($failure in @('reference', 'object')) {
    Test-Case "restore fails on actual target $failure mismatch" {
      $fixture = New-BackupFixture
      $global:recoveryMock.Failure = $failure
      Expect-Failure { Invoke-TestRestore $fixture } 'differ|mismatch'
      Assert (-not $global:recoveryMock.Remapped) 'A mismatched backup must leave database storage references unchanged.'
      Assert-WritersUntouched
    }
  }
  Test-Case 'invalid restored schema history prevents touching the target bucket' {
    $global:recoveryMock.Failure = 'schema'
    Expect-Failure { Invoke-TestRestore (New-BackupFixture) } 'schema history validation failed'
    Assert (@($global:recoveryMock.Calls | Where-Object { ($_ -join ' ') -match 'mc mirror' }).Count -eq 0) 'A broken schema must fail before copying objects.'
    Assert-WritersUntouched
  }
  Test-Case 'restore stop failure resumes original writers before data mutation' {
    $fixture = New-BackupFixture
    $global:recoveryMock.Failure = 'stop'
    Expect-Failure { Invoke-TestRestore $fixture @{ TargetDatabase = 'source'; TargetBucket = 'source-bucket'; AllowPrimaryDatabase = $true; AllowPrimaryBucket = $true } } 'Unable'
    Assert-WritersRestored
    Assert (@($global:recoveryMock.Calls | Where-Object { ($_ -join ' ') -match 'pg_restore|dropdb' }).Count -eq 0) 'No data operation may run after a failed maintenance boundary.'
  }
  Test-Case 'isolated database names cannot be truncated into an existing name' {
    Expect-Failure { Invoke-TestRestore (New-BackupFixture) @{ TargetDatabase = 'a' * 64 } } '1 to 63 ASCII'
    Assert ($global:recoveryMock.Calls.Count -eq 0) 'An overlong PostgreSQL identifier must be rejected before Docker.'
  }
  Test-Case 'portable drill covers target isolation, ownership, remapping and cleanup' {
    $python = Get-Command python, python3 -CommandType Application -ErrorAction Stop | Select-Object -First 1
    & $python.Source -B (Join-Path $scriptDirectory 'test_portable_restore.py')
    if ($LASTEXITCODE -ne 0) { throw 'Portable restore drill regressions failed.' }
  }
  $primaryTargets = @{ TargetDatabase = 'source'; TargetBucket = 'source-bucket'; AllowPrimaryDatabase = $true; AllowPrimaryBucket = $true }
  Test-Case 'primary database and bucket must be restored together' {
    $fixture = New-BackupFixture
    Expect-Failure { Invoke-TestRestore $fixture @{ TargetDatabase = 'source'; AllowPrimaryDatabase = $true } } 'must be restored together'
    Expect-Failure { Invoke-TestRestore $fixture @{ TargetBucket = 'source-bucket'; AllowPrimaryBucket = $true } } 'must be restored together'
    Assert (@($global:recoveryMock.Calls | Where-Object { $_[0] -eq 'stop' }).Count -eq 0) 'Mismatched targets must fail before stopping writers.'
  }
  Test-Case 'primary restore in a production-like environment requires authorization' {
    $global:recoveryMock.Failure = 'production-like'
    Expect-Failure { Invoke-TestRestore (New-BackupFixture) $primaryTargets } 'AllowProductionRestore'
    Assert (@($global:recoveryMock.Calls | Where-Object { $_[0] -eq 'stop' }).Count -eq 0) 'Production-like restore must fail before stopping writers unless allowed explicitly.'
  }
  Test-Case 'primary restore verifies as the application before resuming' {
    Invoke-TestRestore (New-BackupFixture) $primaryTargets
    $probe = @($global:recoveryMock.Calls | Where-Object { ($_ -join ' ') -match ':/verification' })
    Assert ($probe.Count -eq 1 -and ($probe[0] -join ' ') -match 'EDUGRADE_MINIO_APP_ACCESS_KEY' -and ($probe[0] -join ' ') -notmatch 'EDUGRADE_MINIO_ROOT_USER') 'Primary object verification must use the application identity.'
    Assert (-not $global:recoveryMock.Remapped) 'Restoring to the original bucket must not change database storage references.'
    Assert-WritersRestored
  }
  Test-Case 'primary restore stops a running student gateway even when Compose ps omits it' {
    $global:recoveryMock.StudentGateway = $true
    $global:recoveryMock.Running += $global:recoveryMock.StudentGatewayId
    $global:recoveryMock.InitialWriters += $global:recoveryMock.StudentGatewayId
    Invoke-TestRestore (New-BackupFixture) $primaryTargets
    $stop = @($global:recoveryMock.Calls | Where-Object { $_[0] -eq 'stop' })
    Assert ($stop[0] -contains $global:recoveryMock.StudentGatewayId) 'Primary restore must stop the running student replica.'
    Assert-WritersRestored
  }
  foreach ($case in @(@('student-database', 'deployed gateway PostgreSQL target'), @('student-identity', 'matching MinIO application credentials'))) {
    Test-Case "primary restore rejects $($case[0]) drift on a stopped student gateway" {
      $global:recoveryMock.StudentGateway = $true
      $global:recoveryMock.Failure = $case[0]
      Expect-Failure { Invoke-TestRestore (New-BackupFixture) $primaryTargets } $case[1]
      Assert-WritersUntouched
    }
  }
  Test-Case 'primary restore rechecks that the student gateway is stopped after the dump list' {
    $global:recoveryMock.StudentGateway = $true
    $global:recoveryMock.Failure = 'student-resumed'
    Expect-Failure { Invoke-TestRestore (New-BackupFixture) $primaryTargets } 'Application writers are running'
    Assert (@($global:recoveryMock.Calls | Where-Object { $_ -contains '--clean' }).Count -eq 0) 'No database write may start after a student gateway resumes.'
    Assert-WritersRestored
  }
  Test-Case 'primary cache reset failure keeps the original writers stopped' {
    $global:recoveryMock.Failure = 'grant-reset'
    Expect-Failure { Invoke-TestRestore (New-BackupFixture) $primaryTargets } 'authorization cache journal reset failed'
    Assert (@($global:recoveryMock.Calls | Where-Object { $_[0] -eq 'start' }).Count -eq 0) 'A failed authorization cache reset must not resume writers.'
    Assert (@($global:recoveryMock.Calls | Where-Object { ($_ -join ' ') -match 'mc mirror' }).Count -eq 0) 'A reset failure must stop before object writes.'
  }
  Test-Case 'isolated cache reset without confirmation fails without affecting writers' {
    $global:recoveryMock.Failure = 'grant-reset-unconfirmed'
    Expect-Failure { Invoke-TestRestore (New-BackupFixture) } 'authorization cache journal reset failed'
    Assert-WritersUntouched
    Assert (@($global:recoveryMock.Calls | Where-Object { ($_ -join ' ') -match 'mc mirror' }).Count -eq 0) 'An unconfirmed reset must stop before object writes.'
  }
  Test-Case 'primary cross-bucket remap blocked by a file guard keeps writers stopped' {
    $global:recoveryMock.SourceReference.storage_bucket = 'old-bucket'
    $global:recoveryMock.Failure = 'file-guard'
    Expect-Failure { Invoke-TestRestore (New-BackupFixture) $primaryTargets } 'bucket remapping failed'
    Assert (-not $global:recoveryMock.Remapped) 'Failed remap must leave the original references intact.'
    Assert (@($global:recoveryMock.Calls | Where-Object { $_[0] -eq 'start' }).Count -eq 0) 'Blocked remap after primary data mutation must not resume writers.'
    Assert (@($global:recoveryMock.Running | Where-Object { $_ -in $global:recoveryMock.InitialWriters }).Count -eq 0) 'All original writers must remain stopped.'
  }
  foreach ($failure in @('identity-config', 'identity-deployed', 'identity-root')) {
    Test-Case "primary restore rejects $failure mismatch before stopping writers" {
      $global:recoveryMock.Failure = $failure
      Expect-Failure { Invoke-TestRestore (New-BackupFixture) $primaryTargets } 'matching MinIO application credentials'
      Assert (@($global:recoveryMock.Calls | Where-Object { $_[0] -eq 'stop' }).Count -eq 0) 'The application identity mismatch must fail before stopping writers.'
    }
  }
  Test-Case 'primary verification refuses the deployed MinIO root identity' {
    $global:recoveryMock.Failure = 'identity-live-root'
    Expect-Failure { Invoke-TestRestore (New-BackupFixture) $primaryTargets } 'root or unknown'
    Assert (@($global:recoveryMock.Calls | Where-Object { $_[0] -eq 'stop' }).Count -eq 0) 'The deployed root identity must fail before stopping writers.'
  }
  Test-Case 'isolated restore refuses an active primary database hidden by Compose drift' {
    $global:recoveryMock.Failure = 'database-deployed'
    Expect-Failure { Invoke-TestRestore (New-BackupFixture) @{ TargetDatabase = 'old_active_db' } } 'deployed PostgreSQL database'
    Assert (@($global:recoveryMock.Calls | Where-Object { $_[0] -eq 'stop' }).Count -eq 0) 'The deployed database mismatch must fail before stopping writers.'
  }
  Test-Case 'isolated restore refuses an active gateway database hidden by DSN drift' {
    $global:recoveryMock.Failure = 'gateway-database-deployed'
    Expect-Failure { Invoke-TestRestore (New-BackupFixture) @{ TargetDatabase = 'old_active_db' } } 'deployed gateway PostgreSQL target'
    Assert (@($global:recoveryMock.Calls | Where-Object { $_[0] -eq 'stop' }).Count -eq 0) 'The active gateway database mismatch must fail before stopping writers.'
  }
  foreach ($failure in @('endpoint-deployed', 'tls-deployed')) {
    Test-Case "primary restore rejects $failure mismatch before stopping writers" {
      $global:recoveryMock.Failure = $failure
      Expect-Failure { Invoke-TestRestore (New-BackupFixture) $primaryTargets } 'same MinIO endpoint and TLS mode'
      Assert (@($global:recoveryMock.Calls | Where-Object { $_[0] -eq 'stop' }).Count -eq 0) 'The MinIO connection mismatch must fail before stopping writers.'
    }
  }
  Test-Case 'primary failure before data mutation resumes original writers' {
    $global:recoveryMock.Failure = 'dump-list'
    Expect-Failure { Invoke-TestRestore (New-BackupFixture) $primaryTargets } 'dump validation failed'
    Assert-WritersRestored
    Assert (@($global:recoveryMock.Calls | Where-Object { ($_ -join ' ') -match 'dropdb|pg_restore -U|mc mirror|UPDATE (public\.)?file_asset' }).Count -eq 0) 'No target data change may occur after dump validation failure.'
  }
  foreach ($failure in @('object', 'application-read')) {
    Test-Case "failed primary restore during $failure verification keeps writers stopped" {
      $global:recoveryMock.Failure = $failure
      Expect-Failure { Invoke-TestRestore (New-BackupFixture) $primaryTargets } 'mismatch|identity could not verify'
      Assert (@($global:recoveryMock.Calls | Where-Object { $_[0] -eq 'start' }).Count -eq 0) 'A failed restore after primary data mutation must not resume writers.'
      Assert (@($global:recoveryMock.Running | Where-Object { $_ -in $global:recoveryMock.InitialWriters }).Count -eq 0) 'All original writers must remain stopped after primary restoration failure.'
    }
  }
} finally {
  Remove-Item Function:\docker -ErrorAction SilentlyContinue
  # 预期的 Docker 失败只用于断言，不能让同一 PowerShell 进程中的 CI 步骤继承模拟退出码。
  if ($null -eq $originalExitCode) {
    Remove-Variable -Name LASTEXITCODE -Scope Global -ErrorAction Ignore
  } else {
    $global:LASTEXITCODE = $originalExitCode
  }
  $resolved = [IO.Path]::GetFullPath($testRoot)
  if (-not (Test-RecoveryPathEqual (Split-Path -Parent $resolved) ([IO.Path]::GetFullPath([IO.Path]::GetTempPath()))) -or (Split-Path -Leaf $resolved) -notmatch '^edugrade-recovery-tests-[a-f0-9]{32}$') { throw 'Unsafe test cleanup path.' }
  Remove-Item -LiteralPath $resolved -Recurse -Force
}

if ($PostgresTestURL) {
  & (Join-Path $PSScriptRoot 'recovery-postgres.tests.ps1') -PostgresTestURL $PostgresTestURL
}
Write-Host "$script:passed mocked recovery tests passed."
