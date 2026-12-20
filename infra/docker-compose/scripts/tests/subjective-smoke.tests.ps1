$ErrorActionPreference = 'Stop'

function Assert-Equal($Actual, $Expected, [string]$Message) {
  if ($Actual -ne $Expected) {
    throw $Message
  }
}

function Invoke-RestMethod {
  # 与真实命令一样使用高级参数绑定，Windows PowerShell 5.1 才能正确绑定跨脚本传入的哈希表。
  [CmdletBinding()]
  param([Parameter(Mandatory = $true)][uri]$Uri, [string]$Method, [hashtable]$Headers, [string]$ContentType, [int]$TimeoutSec, [string]$Body)

  # 只接收夹具定义的请求，避免验收测试意外访问运行中的网关。
  Assert-Equal ($Uri.GetLeftPart([UriPartial]::Authority)) 'http://subjective-smoke.test' 'Unexpected origin.'
  Assert-Equal $ContentType 'application/json' 'Content type must remain JSON.'
  Assert-Equal $TimeoutSec 60 'Each API request needs its own timeout.'
  $path = $Uri.AbsolutePath
  $fixture.Calls.Add("$Method $path")
  if ($path -eq '/api/v1/auth/token') {
    $credentials = $Body | ConvertFrom-Json
    Assert-Equal $Method 'POST' 'Login must be a POST.'
    Assert-Equal $Headers.Authorization $null 'Login must not send an obsolete token.'
    Assert-Equal $credentials.username 'smoke-teacher' 'Login must send the configured user.'
    Assert-Equal $credentials.password $fixture.Password 'Login must send the configured password.'
    return @{ access_token = $fixture.Token }
  }
  Assert-Equal $Headers.Authorization "Bearer $($fixture.Token)" 'Batch requests must carry the selected bearer.'
  switch ("$Method $path") {
    'POST /api/v1/subjective-grading-batches' {
      $payload = $Body | ConvertFrom-Json
      Assert-Equal $payload.segment_ids.Count 1 'Batch must contain the selected segment.'
      Assert-Equal $payload.segment_ids[0] $fixture.Segment 'Batch must contain the requested segment ID.'
      if ([string]::IsNullOrWhiteSpace($payload.idempotency_key)) { throw 'Create requires a command key.' }
      return @{ batch = @{ id = 'test-batch'; total_count = 1 } }
    }
    'POST /api/v1/subjective-grading-batches/test-batch/enqueue' {
      return @{ batch = @{ status = 'processing' } }
    }
    'GET /api/v1/subjective-grading-batches/test-batch' {
      if ($fixture.Responses.Count -eq 0) { throw 'Unexpected extra poll.' }
      return @{ batch = $fixture.Responses.Dequeue() }
    }
    default { throw 'Unexpected API operation.' }
  }
}

function Start-Sleep([int]$Seconds) {
  Assert-Equal $Seconds 1 'The configured poll interval was ignored.'
}

function Batch([string]$Status, [int]$Queued, [int]$Processing, [int]$Succeeded, [int]$Failed) {
  return @{ status = $Status; total_count = 1; queued_count = $Queued; processing_count = $Processing;
    succeeded_count = $Succeeded; failed_count = $Failed }
}

$smoke = Join-Path $PSScriptRoot '../story063-subjective-smoke-test.ps1'
$fixture = @{
  Segment = '00000000-0000-4000-8000-000000000001'
  Token = 'synthetic-subjective-test-token'
  Password = 'synthetic-subjective-test-password'
  Calls = [System.Collections.Generic.List[string]]::new()
  Responses = [System.Collections.Generic.Queue[hashtable]]::new()
}
$cases = @(
  @{ Name = 'completed'; Token = ''; Responses = @((Batch 'processing' 0 1 0 0), (Batch 'completed' 0 0 1 0)); Error = '' },
  @{ Name = 'terminal failure'; Token = $fixture.Token; Responses = @((Batch 'failed' 0 0 0 1)); Error = 'reached failed state' },
  @{ Name = 'inconsistent total'; Token = $fixture.Token; Responses = @((Batch 'processing' 0 0 0 0)); Error = 'counters do not add up' },
  @{ Name = 'inconsistent success'; Token = $fixture.Token; Responses = @((Batch 'completed' 0 0 0 1)); Error = 'inconsistent terminal counters' }
)

foreach ($case in $cases) {
  $fixture.Calls.Clear()
  $fixture.Responses.Clear()
  foreach ($response in $case.Responses) { $fixture.Responses.Enqueue($response) }
  $output = [System.Collections.Generic.List[string]]::new()
  $caught = ''
  $exitCode = -1
  try {
    & $smoke -ApiUrl 'http://subjective-smoke.test' -SegmentIds @($fixture.Segment) -TenantCode 'synthetic' `
      -Username 'smoke-teacher' -Password $fixture.Password -AccessToken $case.Token -TimeoutSeconds 10 -PollSeconds 1 *>&1 |
      ForEach-Object { $output.Add([string]$_) }
    $exitCode = $LASTEXITCODE
  } catch {
    $position = $_.ScriptStackTrace
    $caught = $_.Exception.Message
  }
  $text = (($output -join "`n") + "`n" + $caught)
  if ($text.Contains($fixture.Password) -or $text.Contains($fixture.Token)) { throw 'Smoke emitted a credential.' }
  if ($case.Error) {
    if (-not $caught.Contains($case.Error)) { throw "Unexpected error for $($case.Name): $caught" }
  } elseif ($caught -or $exitCode -ne 0 -or -not $text.Contains('smoke test passed')) {
    throw "Completed fixture did not succeed: $caught $position"
  }
  $expected = @()
  if (-not $case.Token) { $expected += 'POST /api/v1/auth/token' }
  $expected += 'POST /api/v1/subjective-grading-batches', 'POST /api/v1/subjective-grading-batches/test-batch/enqueue'
  foreach ($response in $case.Responses) { $expected += 'GET /api/v1/subjective-grading-batches/test-batch' }
  Assert-Equal ($fixture.Calls -join '|') ($expected -join '|') 'Unexpected sequence of smoke requests.'
  Assert-Equal $fixture.Responses.Count 0 'Smoke did not observe its final fixture response.'
  Write-Output "PASS subjective smoke $($case.Name)"
}
