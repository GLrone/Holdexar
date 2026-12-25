# Holdexar Go 原生打包与换装三链自动化验证（新装即用 / 在线换装成功 / 故障注入回滚）
param(
    [string]$RepoRoot = "",
    [string]$SigningKey = "",
    [switch]$BuildWeb,
    [switch]$KeepTemp
)

$ErrorActionPreference = 'Stop'
if (-not $RepoRoot) { $RepoRoot = Split-Path -Parent $PSScriptRoot }
$RepoRoot = [System.IO.Path]::GetFullPath($RepoRoot)

$resolvedKey = if ($SigningKey) { $SigningKey } else { $env:HOLDEXAR_UPDATE_SIGNING_KEY }
if (-not $resolvedKey -or -not (Test-Path $resolvedKey)) {
    throw "未找到更新签名私钥：请通过 -SigningKey 或环境变量 HOLDEXAR_UPDATE_SIGNING_KEY 指定。"
}
$resolvedKey = [System.IO.Path]::GetFullPath($resolvedKey)

function Get-FreeTcpPort {
    $listener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, 0)
    $listener.Start()
    $port = $listener.LocalEndpoint.Port
    $listener.Stop()
    return [int]$port
}

function Stop-InstallProcesses([string]$InstallDir) {
    if (-not $InstallDir) { return }
    $prefix = [System.IO.Path]::GetFullPath($InstallDir).TrimEnd('\') + '\'
    $procs = Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
        $_.ExecutablePath -and $_.ExecutablePath.StartsWith($prefix, [System.StringComparison]::OrdinalIgnoreCase)
    }
    foreach ($p in $procs) {
        try { Stop-Process -Id $p.ProcessId -Force -ErrorAction SilentlyContinue } catch {}
    }
}

function Wait-HealthVersion([int]$Port, [string]$ExpectedVersion, [int]$TimeoutSeconds = 90) {
    $url = "http://127.0.0.1:$Port/api/v1/health"
    $deadline = (Get-Date).AddSeconds($TimeoutSeconds)
    $lastErr = ""
    while ((Get-Date) -lt $deadline) {
        try {
            $resp = Invoke-RestMethod -Uri $url -TimeoutSec 2 -ErrorAction Stop
            if ($resp.status -eq 'ok' -and $resp.version -eq $ExpectedVersion) {
                return $resp
            }
            $lastErr = "status=$($resp.status) version=$($resp.version)"
        } catch {
            $lastErr = $_.Exception.Message
        }
        Start-Sleep -Milliseconds 400
    }
    throw "等待健康检查超时（端口 $Port，期望版本 $ExpectedVersion）：$lastErr"
}

function Invoke-ReleaseTool([string[]]$ToolArgs) {
    Push-Location (Join-Path $RepoRoot 'server-go')
    try {
        $prevGoWork = $env:GOWORK
        $prevCgo = $env:CGO_ENABLED
        $prevGoFlags = $env:GOFLAGS
        $prevGoProxy = $env:GOPROXY
        $env:CGO_ENABLED = '0'
        $env:GOWORK = 'off'
        $env:GOFLAGS = '-mod=readonly'
        $env:GOPROXY = 'off'
        $out = & go run ./cmd/releasetool @ToolArgs 2>&1
        $code = $LASTEXITCODE
        foreach ($line in $out) { Write-Output $line }
        if ($code -ne 0) {
            throw ("releasetool 失败（$($ToolArgs -join ' ')）")
        }
    } finally {
        $env:GOWORK = $prevGoWork
        $env:CGO_ENABLED = $prevCgo
        $env:GOFLAGS = $prevGoFlags
        $env:GOPROXY = $prevGoProxy
        Pop-Location
    }
}

function New-StagedUpdate([string]$InstallDir, [string]$ZipPath, [string]$ManifestPath, [string]$TargetVersion, [string]$SourceVersion) {
    $staging = Join-Path $InstallDir 'update-staging'
    if (Test-Path $staging) { Remove-Item -Recurse -Force $staging }
    New-Item -ItemType Directory -Force -Path $staging | Out-Null
    Expand-Archive -Path $ZipPath -DestinationPath $staging -Force

    $releaseManifest = Get-Content -Path $ManifestPath -Raw -Encoding UTF8 | ConvertFrom-Json
    $appAsset = $releaseManifest.assets | Where-Object { $_.role -eq 'app' } | Select-Object -First 1
    if (-not $appAsset -or -not $appAsset.files) {
        throw "签名清单缺少 app.files 校验表：$ManifestPath"
    }

    $stagingManifest = [ordered]@{
        tag              = "v$TargetVersion"
        ready            = $true
        attempt_id       = "verify-" + [Guid]::NewGuid().ToString('N').Substring(0, 12)
        source_version   = $SourceVersion
        files            = $appAsset.files
        release_manifest = $releaseManifest
    }
    $json = $stagingManifest | ConvertTo-Json -Depth 12
    [IO.File]::WriteAllText((Join-Path $staging 'manifest.json'), $json, [System.Text.UTF8Encoding]::new($false))
    return $staging
}

function Start-Holdexar([string]$InstallDir, [string]$DataDir, [int]$Port) {
    $exe = Join-Path $InstallDir 'Holdexar.exe'
    $psi = [System.Diagnostics.ProcessStartInfo]::new()
    $psi.FileName = $exe
    $psi.WorkingDirectory = $InstallDir
    $psi.UseShellExecute = $false
    $psi.EnvironmentVariables['CI'] = '1'
    $psi.EnvironmentVariables['HOLDEXAR_PORT'] = "$Port"
    $psi.EnvironmentVariables['HOLDEXAR_DATA_DIR'] = $DataDir
    $psi.EnvironmentVariables['NO_PROXY'] = '127.0.0.1,localhost'
    $psi.EnvironmentVariables['no_proxy'] = '127.0.0.1,localhost'
    $psi.EnvironmentVariables['WEBVIEW2_USER_DATA_FOLDER'] = (Join-Path $DataDir 'cache\webview')
    return [System.Diagnostics.Process]::Start($psi)
}

function Invoke-UpdateHost([string]$InstallDir, [string]$StagingDir, [string]$DataDir) {
    $exe = Join-Path $InstallDir 'updater\UpdateHost.exe'
    $psi = [System.Diagnostics.ProcessStartInfo]::new()
    $psi.FileName = $exe
    $psi.Arguments = "--staging `"$StagingDir`" --target `"$InstallDir`" --data-dir `"$DataDir`" --no-launch"
    $psi.WorkingDirectory = Split-Path -Parent $exe
    $psi.UseShellExecute = $false
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.EnvironmentVariables['CI'] = '1'
    $psi.EnvironmentVariables['NO_PROXY'] = '127.0.0.1,localhost'
    $psi.EnvironmentVariables['no_proxy'] = '127.0.0.1,localhost'
    $proc = [System.Diagnostics.Process]::Start($psi)
    $stdout = $proc.StandardOutput.ReadToEnd()
    $stderr = $proc.StandardError.ReadToEnd()
    if (-not $proc.WaitForExit(180000)) {
        try { $proc.Kill() } catch {}
        throw 'UpdateHost 执行超时（180s）'
    }
    return @{
        ExitCode = $proc.ExitCode
        Stdout   = $stdout
        Stderr   = $stderr
    }
}

$work = Join-Path ([IO.Path]::GetTempPath()) ('hx_update_verify_' + [Guid]::NewGuid().ToString('N').Substring(0, 8))
New-Item -ItemType Directory -Force -Path $work | Out-Null

$v1 = '0.99.0-verify.1'
$v2 = '0.99.0-verify.2'
$v3 = '0.99.0-verify.3'

$installOk = $null
$installRb = $null

try {
    $out1 = Join-Path $work 'pkg1'
    $out2 = Join-Path $work 'pkg2'
    $out3 = Join-Path $work 'pkg3'
    $buildScript = Join-Path $RepoRoot 'scripts\build_release_go.ps1'

    $needWeb = $BuildWeb -or -not (Test-Path (Join-Path $RepoRoot 'web\dist\index.html'))
    Write-Output "[verify] 1/4 构建真包 v$v1 与 v$v2..."
    if ($needWeb) {
        & $buildScript -Version $v1 -OutDir $out1 -RepoRoot $RepoRoot -SigningKey $resolvedKey | Out-Null
    } else {
        & $buildScript -Version $v1 -OutDir $out1 -RepoRoot $RepoRoot -SigningKey $resolvedKey -SkipWeb | Out-Null
    }
    & $buildScript -Version $v2 -OutDir $out2 -RepoRoot $RepoRoot -SigningKey $resolvedKey -SkipWeb | Out-Null

    $zip1 = Join-Path $out1 "Holdexar-win64-v$v1.zip"
    $zip2 = Join-Path $out2 "Holdexar-win64-v$v2.zip"
    Invoke-ReleaseTool @('build-manifest', '--zip', $zip2, '--version', $v2, '--key', $resolvedKey, '--out-dir', $out2)

    Write-Output "[verify] 2/4 链一：新用户解压即用验证（v$v1）..."
    $chain1Root = Join-Path $work 'chain1'
    Expand-Archive -Path $zip1 -DestinationPath $chain1Root -Force
    $installOk = Join-Path $chain1Root 'Holdexar'
    $dataOk = Join-Path $installOk 'data'
    $port1 = Get-FreeTcpPort
    $p1 = Start-Holdexar -InstallDir $installOk -DataDir $dataOk -Port $port1
    try {
        $h1 = Wait-HealthVersion -Port $port1 -ExpectedVersion $v1 -TimeoutSeconds 90
        if (-not (Test-Path (Join-Path $dataOk 'holdexar.db'))) {
            throw '链一失败：未生成 holdexar.db'
        }
        Write-Output ("[verify] 链一通过：health={0} version={1}" -f $h1.status, $h1.version)
    } finally {
        if ($p1 -and -not $p1.HasExited) { try { $p1.Kill() } catch {} }
        Stop-InstallProcesses -InstallDir $installOk
        Start-Sleep -Milliseconds 500
    }

    Write-Output "[verify] 3/4 链二：老用户原地在线换装成功验证（v$v1 -> v$v2）..."
    $stagingOk = New-StagedUpdate -InstallDir $installOk -ZipPath $zip2 -ManifestPath (Join-Path $out2 'latest.json') -TargetVersion $v2 -SourceVersion $v1
    $res2 = Invoke-UpdateHost -InstallDir $installOk -StagingDir $stagingOk -DataDir $dataOk
    Stop-InstallProcesses -InstallDir $installOk
    Start-Sleep -Milliseconds 300
    if ($res2.ExitCode -ne 0) {
        throw ("链二 UpdateHost 返回非零退出码 $($res2.ExitCode)：`n$($res2.Stdout)`n$($res2.Stderr)")
    }
    $state2 = Get-Content -Path (Join-Path $installOk 'state\current.json') -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($state2.version -ne $v2) {
        throw "链二失败：current.json 版本为 $($state2.version)，期望 $v2"
    }
    $diag2 = Get-Content -Path (Join-Path $installOk 'logs\update-diagnosis.json') -Raw -Encoding UTF8 | ConvertFrom-Json
    if (-not $diag2.success) {
        throw "链二失败：update-diagnosis.json success=$($diag2.success) error=$($diag2.error)"
    }
    $port2 = Get-FreeTcpPort
    $p2 = Start-Holdexar -InstallDir $installOk -DataDir $dataOk -Port $port2
    try {
        $h2 = Wait-HealthVersion -Port $port2 -ExpectedVersion $v2 -TimeoutSeconds 90
        Write-Output ("[verify] 链二通过：swap success=true version={0}" -f $h2.version)
    } finally {
        if ($p2 -and -not $p2.HasExited) { try { $p2.Kill() } catch {} }
        Stop-InstallProcesses -InstallDir $installOk
        Start-Sleep -Milliseconds 500
    }

    Write-Output "[verify] 4/4 链三：故意破坏新版本载荷验证自动回滚（v$v2 -> 坏包 v$v3 -> 回滚 v$v2）..."
    $chain3Root = Join-Path $work 'chain3'
    Expand-Archive -Path $zip2 -DestinationPath $chain3Root -Force
    $installRb = Join-Path $chain3Root 'Holdexar'
    $dataRb = Join-Path $installRb 'data'
    $port3Init = Get-FreeTcpPort
    $p3Init = Start-Holdexar -InstallDir $installRb -DataDir $dataRb -Port $port3Init
    try {
        $null = Wait-HealthVersion -Port $port3Init -ExpectedVersion $v2 -TimeoutSeconds 90
        if (-not (Test-Path (Join-Path $dataRb 'holdexar.db'))) {
            throw '链三前置失败：未初始化 holdexar.db'
        }
    } finally {
        if ($p3Init -and -not $p3Init.HasExited) { try { $p3Init.Kill() } catch {} }
        Stop-InstallProcesses -InstallDir $installRb
        Start-Sleep -Milliseconds 500
    }

    $brokenStageSrc = Join-Path $work 'broken_src'
    Expand-Archive -Path $zip2 -DestinationPath $brokenStageSrc -Force
    $brokenApp = Join-Path $brokenStageSrc 'Holdexar'
    Rename-Item -Path (Join-Path $brokenApp "versions\$v2") -NewName $v3
    $staleEmbedded = Join-Path $brokenApp 'updater\payload-manifest.json'
    if (Test-Path $staleEmbedded) { Remove-Item -Force $staleEmbedded }
    [IO.File]::WriteAllBytes((Join-Path $brokenApp "versions\$v3\serverd.exe"), [byte[]]@(0x4D, 0x5A, 0x00, 0x00))
    $zip3 = Join-Path $out3 "Holdexar-win64-v$v3.zip"
    Invoke-ReleaseTool @('pack-zip', '--dir', $brokenApp, '--out', $zip3)
    Invoke-ReleaseTool @('build-manifest', '--zip', $zip3, '--version', $v3, '--key', $resolvedKey, '--out-dir', $out3)

    $stagingRb = New-StagedUpdate -InstallDir $installRb -ZipPath $zip3 -ManifestPath (Join-Path $out3 'latest.json') -TargetVersion $v3 -SourceVersion $v2
    $res3 = Invoke-UpdateHost -InstallDir $installRb -StagingDir $stagingRb -DataDir $dataRb
    Stop-InstallProcesses -InstallDir $installRb
    Start-Sleep -Milliseconds 300
    if ($res3.ExitCode -eq 0) {
        throw '链三失败：坏包应当健康检查失败并退出非零'
    }
    $state3 = Get-Content -Path (Join-Path $installRb 'state\current.json') -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($state3.version -ne $v2) {
        throw "链三失败：回滚后版本为 $($state3.version)，期望回滚回 $v2"
    }
    if (-not (Test-Path (Join-Path $dataRb '.swap-failed'))) {
        throw '链三失败：缺少 .swap-failed 失败标记'
    }
    $diag3 = Get-Content -Path (Join-Path $installRb 'logs\update-diagnosis.json') -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($diag3.success) {
        throw '链三失败：update-diagnosis.json success 应为 false'
    }
    $port3 = Get-FreeTcpPort
    $p3 = Start-Holdexar -InstallDir $installRb -DataDir $dataRb -Port $port3
    try {
        $h3 = Wait-HealthVersion -Port $port3 -ExpectedVersion $v2 -TimeoutSeconds 90
        Write-Output ("[verify] 链三通过：坏包自动回滚至 {0} 且可正常启动" -f $h3.version)
    } finally {
        if ($p3 -and -not $p3.HasExited) { try { $p3.Kill() } catch {} }
        Stop-InstallProcesses -InstallDir $installRb
        Start-Sleep -Milliseconds 500
    }

    Write-Output "VERIFY_UPDATE_CHAINS PASS: clean-install=$v1 swap=$v2 rollback=$v2"
} finally {
    Stop-InstallProcesses -InstallDir $installOk
    Stop-InstallProcesses -InstallDir $installRb
    Start-Sleep -Milliseconds 300
    if (-not $KeepTemp -and (Test-Path $work)) {
        Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
    }
}
