# 重建 <OutDir>/build，更新包使用 ZIP，检测到 7-Zip 时额外生成新装包。
param(
    [string]$Version = "",
    [string]$OutDir = "release",
    [string]$RepoRoot = "",
    [string]$SigningKey = "",
    [switch]$SkipWeb,
    [string]$WebDist = "",
    [switch]$Require7Zip,
    [switch]$SkipLicenses
)
$ErrorActionPreference = 'Stop'
if (-not $RepoRoot) { $RepoRoot = Split-Path -Parent $PSScriptRoot }
if (-not [System.IO.Path]::IsPathRooted($OutDir)) {
    $OutDir = Join-Path (Get-Location).Path $OutDir
}
$OutDir = [System.IO.Path]::GetFullPath($OutDir)
if ($WebDist) { $WebDist = (Resolve-Path -LiteralPath $WebDist).Path }

if (-not $Version) {
    $versionLine = Select-String -Path (Join-Path $RepoRoot 'server-go\internal\config\config.go') -Pattern 'AppVersion\s*=\s*"([^"]+)"' | Select-Object -First 1
    if (-not $versionLine) { throw '无法从 config.go 读取版本号，请用 -Version 显式指定' }
    $Version = $versionLine.Matches[0].Groups[1].Value
}
if ($Version -notmatch '^[0-9A-Za-z][0-9A-Za-z.+-]*$') { throw "版本号无效：$Version" }
Write-Output "[pack] 版本 $Version"

$Build = Join-Path $OutDir 'build'
if ($WebDist -and ($WebDist -eq $Build -or $WebDist.StartsWith("$Build\", [StringComparison]::OrdinalIgnoreCase))) {
    throw "前端目录不能位于待重建的目录：$Build"
}
$App = Join-Path $Build 'Holdexar'
$VerDir = Join-Path $App ("versions\" + $Version)
if (Test-Path -LiteralPath $Build) { Remove-Item -LiteralPath $Build -Recurse -Force }
New-Item -ItemType Directory -Force -Path $VerDir, (Join-Path $App 'updater'), (Join-Path $App 'state') | Out-Null

function Run-ReleaseTool([string[]]$ToolArgs) {
    Push-Location (Join-Path $RepoRoot 'server-go')
    $env:CGO_ENABLED = '0'
    $env:GOWORK = 'off'
    $env:GOFLAGS = '-mod=readonly'
    $env:GOPROXY = 'off'
    $output = & go run ./cmd/releasetool @ToolArgs 2>&1
    $code = $LASTEXITCODE
    Pop-Location
    foreach ($line in $output) { Write-Output $line }
    if ($code -ne 0) { throw ("releasetool 失败（$($ToolArgs -join ' ')）") }
}

function Build-Go([string]$Dir, [string]$Out, [string]$LdFlags, [string]$Pkg = ".") {
    $outParent = Split-Path -Parent $Out
    if ($outParent -and -not (Test-Path $outParent)) { New-Item -ItemType Directory -Force -Path $outParent | Out-Null }
    Push-Location $Dir
    $env:CGO_ENABLED = '0'
    $env:GOWORK = 'off'
    # 禁止携带 native_webview2loader 构建标签，确保不嵌入闭源 WebView2Loader.dll。
    $env:GOFLAGS = '-mod=readonly'
    $env:GOPROXY = 'off'
    if ($LdFlags) {
        $output = go build -trimpath -buildvcs=false -ldflags $LdFlags -o $Out $Pkg 2>&1
    } else {
        $output = go build -trimpath -buildvcs=false -o $Out $Pkg 2>&1
    }
    $code = $LASTEXITCODE
    Pop-Location
    if ($code -ne 0) { throw ("go build 失败（$Dir）： " + ($output -join ' | ')) }
}

$iconSrc = Join-Path $RepoRoot 'web\public\logo.ico'
if (-not (Test-Path $iconSrc)) { throw "应用图标缺失：$iconSrc" }

$sysoFiles = @(
    @{ Role = 'windowhost'; Out = (Join-Path $RepoRoot 'desktop\windowhost\rsrc_windows_amd64.syso') },
    @{ Role = 'serverd';    Out = (Join-Path $RepoRoot 'server-go\cmd\serverd\rsrc_windows_amd64.syso') },
    @{ Role = 'updatehost'; Out = (Join-Path $RepoRoot 'desktop\updatehost\rsrc_windows_amd64.syso') }
)

$createdSyso = @()
try {
    Write-Output '[pack] 生成 Windows PE 图标与版本资源（.syso）'
    foreach ($item in $sysoFiles) {
        $tempSyso = Join-Path $Build "$($item.Role).syso"
        Run-ReleaseTool @('gen-syso', '--role', $item.Role, '--version', $Version, '--ico', $iconSrc, '--out', $tempSyso)
        [IO.File]::Move($tempSyso, $item.Out)
        $createdSyso += $item.Out
    }

    Write-Output '[pack] 构建统一窗口宿主与根入口'
    Build-Go (Join-Path $RepoRoot 'desktop\windowhost') (Join-Path $VerDir 'Holdexar.exe') ("-s -w -H=windowsgui -X main.buildVersion=" + $Version)
    Copy-Item -Force (Join-Path $VerDir 'Holdexar.exe') (Join-Path $App 'Holdexar.exe')

    Write-Output '[pack] 构建本地服务'
    Build-Go (Join-Path $RepoRoot 'server-go') (Join-Path $VerDir 'serverd.exe') ("-s -w -X holdexar/server-go/internal/config.AppVersion=" + $Version) "./cmd/serverd"

    Write-Output '[pack] 构建更新宿主'
    Build-Go (Join-Path $RepoRoot 'desktop\updatehost') (Join-Path $App 'updater\UpdateHost.exe') '-s -w'
} finally {
    foreach ($path in $createdSyso) { [IO.File]::Delete($path) }
    if ($tempSyso) { [IO.File]::Delete($tempSyso) }
}

if (-not $SkipWeb -and -not $WebDist) {
    Write-Output '[pack] 前端构建'
    Push-Location (Join-Path $RepoRoot 'web')
    npm run build
    if ($LASTEXITCODE -ne 0) { Pop-Location; throw 'web build 失败' }
    Pop-Location
}
$dist = if ($WebDist) { $WebDist } else { Join-Path $RepoRoot 'web\dist' }
if (-not (Test-Path -LiteralPath (Join-Path $dist 'index.html'))) { throw "$dist\index.html 缺失" }
Write-Output '[pack] 拷贝版本目录 web/dist'
New-Item -ItemType Directory -Force -Path (Join-Path $VerDir 'web') | Out-Null
Copy-Item -Recurse -Force -LiteralPath $dist -Destination (Join-Path $VerDir 'web\dist')

if (-not $SkipLicenses) {
    Write-Output '[pack] 随包主许可与第三方许可声明（GPL-3.0 / NOTICE / OFL-1.1）'
    $rootLicSrc = Join-Path $RepoRoot 'LICENSE'
    $noticeSrc = Join-Path $RepoRoot 'packaging\licenses\NOTICE.txt'
    $thirdPartySrc = Join-Path $RepoRoot 'packaging\licenses\THIRD_PARTY_LICENSES.txt'
    foreach ($licFile in @($rootLicSrc, $noticeSrc, $thirdPartySrc)) {
        if (-not (Test-Path $licFile)) { throw "随包许可声明缺失：$licFile" }
    }
    Copy-Item -Force $rootLicSrc (Join-Path $App 'LICENSE')
    Copy-Item -Force $noticeSrc (Join-Path $App 'NOTICE.txt')
    Copy-Item -Force $thirdPartySrc (Join-Path $App 'THIRD_PARTY_LICENSES.txt')
}
$quickstartSrc = Join-Path $RepoRoot 'packaging\QUICKSTART.txt'
if (-not (Test-Path $quickstartSrc)) { throw "快速上手指南缺失：$quickstartSrc" }
Copy-Item -Force $quickstartSrc (Join-Path $App '快速上手.txt')

if (-not $SkipLicenses) {
    Write-Output '[pack] 随包 mihomo 许可与来源说明'
    $licSrc = Join-Path $RepoRoot 'packaging\licenses\LICENSE-mihomo.txt'
    if (-not (Test-Path $licSrc)) { throw "随包许可缺失：$licSrc（GPL-3.0 要求许可原文随包，缺失不得出包）" }
    $clashDir = Join-Path $App 'assets\clash'
    New-Item -ItemType Directory -Force -Path $clashDir | Out-Null
    Copy-Item $licSrc (Join-Path $clashDir 'LICENSE-mihomo.txt') -Force
    $mihomoLine = Select-String -Path (Join-Path $RepoRoot 'server-go\internal\clashkernel\kernel.go') -Pattern 'MIHOMOVersion\s*=\s*"([^"]+)"' | Select-Object -First 1
    if (-not $mihomoLine) { throw '无法从 server-go\internal\clashkernel\kernel.go 读取内核版本号' }
    $mihomoRepoLine = Select-String -Path (Join-Path $RepoRoot 'server-go\internal\clashkernel\download.go') -Pattern 'mihomoRepo\s*=\s*"([^"]+)"' | Select-Object -First 1
    if (-not $mihomoRepoLine) { throw '无法从 server-go\internal\clashkernel\download.go 读取内核来源地址' }
    $clashReadme = @"
Holdexar 代理内核资产与许可说明（按需组件）
==================================================
mihomo         $($mihomoLine.Matches[0].Groups[1].Value)
               来源 $($mihomoRepoLine.Matches[0].Groups[1].Value)
               许可 GPL-3.0（原文见同目录 LICENSE-mihomo.txt）
mihomo 以独立进程运行（非链接、非派生），本项目自身以 GPL-3.0 分发；
内核二进制不随安装包内置，由用户按需下载或自备维护；
对应源码即上游仓库上述地址，所用二进制未做任何修改。
"@
    [IO.File]::WriteAllText((Join-Path $clashDir 'README.txt'), $clashReadme, (New-Object System.Text.UTF8Encoding($false)))
    foreach ($clashAsset in @('LICENSE-mihomo.txt', 'README.txt')) {
        if (-not (Test-Path (Join-Path $clashDir $clashAsset))) { throw "随包内核许可资产缺失：$clashAsset" }
    }
}

Write-Output '[pack] 初始指针'
$stateJson = @{ version = $Version; installedAt = 0; lastKnownGood = $null } | ConvertTo-Json -Compress
[IO.File]::WriteAllText((Join-Path $App 'state\current.json'), $stateJson)

Write-Output '[pack] 校验关键件与扁平目录约束'
$requiredFiles = @(
    (Join-Path $App 'Holdexar.exe'),
    (Join-Path $App '快速上手.txt'),
    (Join-Path $App 'updater\UpdateHost.exe'),
    (Join-Path $VerDir 'Holdexar.exe'),
    (Join-Path $VerDir 'serverd.exe'),
    (Join-Path $VerDir 'web\dist\userscript\steamhl-helper.user.js'),
    (Join-Path $VerDir 'web\dist\index.html')
)
if (-not $SkipLicenses) {
    $requiredFiles += @(
        (Join-Path $App 'LICENSE'),
        (Join-Path $App 'NOTICE.txt'),
        (Join-Path $App 'THIRD_PARTY_LICENSES.txt')
    )
}
foreach ($f in $requiredFiles) {
    if (-not (Test-Path $f)) { throw "关键件缺失：$f" }
}
foreach ($forbidden in @(
    (Join-Path $App 'web\dist'))) {
    if (Test-Path $forbidden) { throw "扁平布局禁止残留目录：$forbidden" }
}

Write-Output '[pack] PE 资源与版本属性校验'
Run-ReleaseTool @('check-pe', '--dir', $App, '--version', $Version)

Write-Output '[pack] 产物消毒：内核二进制不得随包（内核独立下载维护，许可文本随包）'
$kernelResidue = @(Get-ChildItem -Path $App -Recurse -File |
    Where-Object { $_.Name -ieq 'mihomo.exe' -or $_.Name -ieq 'mihomo' -or $_.Name -ieq 'holdexar-mihomo.exe' -or $_.Name -ieq 'holdexar-mihomo' })
if ($kernelResidue.Count -gt 0) {
    throw ("产物内发现内核二进制残留，中止出包： " + (($kernelResidue | ForEach-Object { $_.FullName }) -join '；'))
}

$resolvedSigningKey = if ($SigningKey) { $SigningKey } else { $env:HOLDEXAR_UPDATE_SIGNING_KEY }
if ($resolvedSigningKey -and (Test-Path $resolvedSigningKey)) {
    Write-Output '[pack] 写入随包 Ed25519 载荷签名清单'
    Run-ReleaseTool @('sign-payload', '--dir', $App, '--version', $Version, '--key', $resolvedSigningKey)
}

function New-InstallArchive([string]$App, [string]$Archive, [switch]$Required) {
    $tool = Get-Command 7z.exe, 7zz.exe -CommandType Application -ErrorAction SilentlyContinue |
        Select-Object -First 1 -ExpandProperty Source
    if (-not $tool) { $tool = Join-Path $env:ProgramFiles '7-Zip\7z.exe' }
    if (-not (Test-Path -LiteralPath $tool -PathType Leaf)) {
        if ($Required) { throw '找不到 7-Zip，无法生成指定的新装包' }
        Write-Output '[pack] 未检测到 7-Zip，仅生成 ZIP'
        return
    }

    $parent = Split-Path -Parent $App
    $temp = Join-Path $parent 'Holdexar.7z'
    Push-Location -LiteralPath $parent
    try {
        [IO.File]::Delete($temp)
        & $tool a -t7z -m0=lzma2 -ms=on -mx=9 -bso0 -bsp0 $temp (Split-Path -Leaf $App)
        if ($LASTEXITCODE -ne 0) { throw "7-Zip 压缩失败，退出码 $LASTEXITCODE" }
        [IO.File]::Move($temp, $Archive)
    } catch {
        if ($Required) { throw }
        Write-Warning "未生成 7z 新装包，ZIP 仍可用。$_"
        return
    } finally {
        Pop-Location
        [IO.File]::Delete($temp)
    }
    $hash = (Get-FileHash -LiteralPath $Archive -Algorithm SHA256).Hash.ToLower()
    [IO.File]::AppendAllText((Join-Path (Split-Path -Parent $Archive) 'sha256.txt'), "$hash  $(Split-Path -Leaf $Archive)`n")
    Write-Output ("[pack] 新装包：{0}（{1:N0} 字节，sha256 {2}）" -f $Archive, (Get-Item -LiteralPath $Archive).Length, $hash)
}

Write-Output '[pack] 打包 zip'
$zip = Join-Path $OutDir ("Holdexar-win64-v" + $Version + ".zip")
$archive = [IO.Path]::ChangeExtension($zip, '7z')
$tempZip = Join-Path $Build 'Holdexar.zip'
try {
    Run-ReleaseTool @('pack-zip', '--dir', $App, '--out', $tempZip)
    [IO.File]::Delete($archive)
    Move-Item -LiteralPath $tempZip -Destination $zip -Force
} finally {
    [IO.File]::Delete($tempZip)
}
$zipHash = (Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash.ToLower()
$zipSize = (Get-Item -LiteralPath $zip).Length
[IO.File]::WriteAllText((Join-Path $OutDir 'sha256.txt'), "$zipHash  $(Split-Path -Leaf $zip)`n")
Write-Output ("[pack] 完成：{0}（{1:N0} 字节，sha256 {2}）" -f $zip, $zipSize, $zipHash)
New-InstallArchive -App $App -Archive $archive -Required:$Require7Zip
