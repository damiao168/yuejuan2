function Stop-RetiredSubjectiveWorker {
  param([Parameter(Mandatory)][string]$ProjectName)

  if ($ProjectName -cnotmatch '^[a-z0-9][a-z0-9_-]*$') {
    throw 'Cannot identify the Compose project for the retired subjective grader.'
  }
  # Compose 的新配置已无此服务，用项目和服务标签精确选择旧容器。
  # 仅停止容器，保留镜像和数据以便按旧版本回退。
  $listArguments = @(
    'ps', '--quiet', '--no-trunc',
    '--filter', "label=com.docker.compose.project=$ProjectName",
    '--filter', 'label=com.docker.compose.service=subjective-grading-worker'
  )
  $containerIDs = @(& docker @listArguments)
  if ($LASTEXITCODE -ne 0 -or @($containerIDs | Where-Object { $_ -cnotmatch '^[a-f0-9]{64}$' }).Count) {
    throw 'Could not list the retired subjective grader containers.'
  }
  if ($containerIDs.Count) {
    & docker stop @containerIDs | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'Could not stop all retired subjective grader containers.' }
  }
}

function Test-SubjectiveGradingWorkerEnabled([object]$WorkerSettings) {
  if (-not $WorkerSettings -or [string]::IsNullOrWhiteSpace([string]$WorkerSettings.image)) {
    throw 'The Compose configuration must include an image for edugrade-worker.'
  }
  $gradingSetting = ([string]$WorkerSettings.environment.EDUGRADE_AI_GRADING_ENABLED).Trim()
  if ($gradingSetting -cnotmatch '^(?:1|t|T|true|True|TRUE|0|f|F|false|False|FALSE)$') {
    throw 'EDUGRADE_AI_GRADING_ENABLED must be a valid boolean.'
  }
  return $gradingSetting -cmatch '^(?:1|t|T|true|True|TRUE)$'
}

function Assert-SubjectiveWorkerCutoverImage([string]$Image) {
  # 只检查本地镜像。旧镜像也可能有 Go 入口，但没有独立消费主观题队列的默认行为。
  & docker run --rm --pull=never --network none --entrypoint edugrade-worker $Image --check-subjective-worker-cutover *> $null
  if ($LASTEXITCODE -ne 0) {
    throw 'The matching API image must include the standalone subjective grader. Build or load it before stopping services.'
  }
}
