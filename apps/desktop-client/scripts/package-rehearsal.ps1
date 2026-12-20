#requires -Version 7.0
param(
    [Parameter(Mandatory)]
    [string]$OutputDirectory
)

$ErrorActionPreference = 'Stop'

if (-not $IsWindows) {
    throw 'Windows is required to build both MSI and NSIS installers.'
}

# 每次使用新目录，避免把上次或失败运行的安装包纳入本次清单。
$output = (New-Item -ItemType Directory -Path $OutputDirectory).FullName
$target = 'x86_64-pc-windows-msvc'
$targetDirectory = Join-Path $output 'target'
$scratchDirectory = (New-Item -ItemType Directory -Path (Join-Path $output 'tmp')).FullName
$configPath = Join-Path $output 'rehearsal.json'

# 演练沿用应用的打包配置，只关闭更新产物并把打包工具缓存留在本次构建目录。
@{
    bundle = @{
        createUpdaterArtifacts = $false
        useLocalToolsDir = $true
    }
} | ConvertTo-Json | Set-Content -LiteralPath $configPath -Encoding utf8NoBOM

$previousTargetDirectory = $env:CARGO_TARGET_DIR
$previousBuildJobs = $env:CARGO_BUILD_JOBS
$previousTemp = $env:TEMP
$previousTmp = $env:TMP
Push-Location (Join-Path $PSScriptRoot '..')
try {
    $env:CARGO_TARGET_DIR = $targetDirectory
    # 默认限制并行编译，减少内存压力和 Windows 分页文件扩张；调用方可显式覆盖。
    if ([string]::IsNullOrEmpty($env:CARGO_BUILD_JOBS)) {
        $env:CARGO_BUILD_JOBS = '2'
    }
    $env:TEMP = $scratchDirectory
    $env:TMP = $scratchDirectory
    # 即使应用以后配置了 Authenticode，演练也不调用签名工具。
    & npm.cmd run tauri:build -- --ci --no-sign --target $target --bundles 'msi,nsis' --config $configPath -- --locked
    if ($LASTEXITCODE -ne 0) {
        throw "Tauri build failed with exit code $LASTEXITCODE."
    }
} finally {
    $env:CARGO_TARGET_DIR = $previousTargetDirectory
    $env:CARGO_BUILD_JOBS = $previousBuildJobs
    $env:TEMP = $previousTemp
    $env:TMP = $previousTmp
    Pop-Location
}

$bundleDirectory = Join-Path $targetDirectory "$target/release/bundle"
$bundlePatterns = [ordered]@{ msi = '*.msi'; nsis = '*-setup.exe' }
$checksums = foreach ($kind in $bundlePatterns.Keys) {
    $installers = @(Get-ChildItem -LiteralPath (Join-Path $bundleDirectory $kind) -Filter $bundlePatterns[$kind] -File)
    if ($installers.Count -ne 1 -or $installers[0].Length -eq 0) {
        throw "Expected exactly one nonempty $kind installer, found $($installers.Count)."
    }

    $installer = $installers[0]
    $signature = Get-AuthenticodeSignature -LiteralPath $installer.FullName
    if ($signature.Status -ne 'NotSigned') {
        throw "Expected an unsigned installer, got Authenticode status $($signature.Status) for $($installer.Name)."
    }

    $hash = (Get-FileHash -LiteralPath $installer.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
    "$hash  $kind/$($installer.Name)"
}

# 两种产物都通过检查后才写清单，失败的目录仅留作排查。
# 清单使用 LF，Git Bash 的 sha256sum 才不会把 CR 当成文件名的一部分。
$manifestPath = Join-Path $bundleDirectory 'SHA256SUMS.txt'
Set-Content -LiteralPath $manifestPath -Value (($checksums -join "`n") + "`n") -Encoding utf8NoBOM -NoNewline
Write-Output "Unsigned rehearsal installers in $bundleDirectory"
Get-Content -LiteralPath $manifestPath
