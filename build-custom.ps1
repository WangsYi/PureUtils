# PureUtils 交互式裁剪编译向导（支持交互勾选、-Include 白名单与 -Profile JSON 配置）
param(
    [ValidateSet('pureshot', 'purerecord', 'pureclip', 'pureimage', 'purevideo', 'purezip', 'puremonitor', 'purefind', 'puretune')]
    [string[]]$Include = @(),
    [string]$Profile = '',
    [string]$AppName = '',
    [string]$OutDir = '',
    [string]$Version = '1.12.0',
    [switch]$Zip,
    [switch]$NoZip
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8
$root = Split-Path -Parent $MyInvocation.MyCommand.Path
$buildScript = Join-Path $root 'build.ps1'

# 非交互模式：直接转发参数到 build.ps1 custom
if ($Include.Count -gt 0 -or -not [string]::IsNullOrWhiteSpace($Profile)) {
    $forward = @{
        Command = 'custom'
        Version = $Version
    }
    if ($Include.Count -gt 0) { $forward['Include'] = $Include }
    if (-not [string]::IsNullOrWhiteSpace($Profile)) { $forward['Profile'] = $Profile }
    if (-not [string]::IsNullOrWhiteSpace($AppName)) { $forward['AppName'] = $AppName }
    if (-not [string]::IsNullOrWhiteSpace($OutDir)) { $forward['OutDir'] = $OutDir }
    if ($Zip -and -not $NoZip) { $forward['Zip'] = $true }
    & $buildScript @forward
    exit $LASTEXITCODE
}

$catalog = @(
    @{ Name = 'pureshot';    Key = 'capture'; Display = 'PureShot';    Desc = '截图、标注、贴图与离线 OCR' }
    @{ Name = 'purerecord';  Key = 'record';  Display = 'PureRecord';  Desc = '轻量录屏（含 purerecord_engine.dll）' }
    @{ Name = 'pureclip';    Key = 'history'; Display = 'PureClip';    Desc = '剪贴板历史检索' }
    @{ Name = 'pureimage';   Key = 'viewer';  Display = 'PureImage';   Desc = '看图与空格预览（含 pureimage_codecs.dll）' }
    @{ Name = 'purevideo';   Key = 'video';   Display = 'PureVideo';   Desc = '视频播放（含 libmpv-2.dll）' }
    @{ Name = 'purezip';     Key = 'zip';     Display = 'PureZip';     Desc = '多格式压缩包管理' }
    @{ Name = 'puremonitor'; Key = 'monitor'; Display = 'PureMonitor'; Desc = '硬件监控与游戏帧率 HUD' }
    @{ Name = 'purefind';    Key = 'find';    Display = 'PureFind';    Desc = '全盘秒搜（含 PureUtilsUSN.exe）' }
    @{ Name = 'puretune';    Key = 'tune';    Display = 'PureTune';    Desc = 'Edge 与系统优化' }
)

$selected = @{}
foreach ($item in $catalog) { $selected[$item.Name] = $false }
$selected['pureshot'] = $true
$selected['pureclip'] = $true

function Show-Menu([string]$Message = '') {
    try { Clear-Host } catch {}
    Write-Host '============================================================' -ForegroundColor Cyan
    Write-Host '  PureUtils 交互式裁剪编译向导' -ForegroundColor Cyan
    Write-Host '============================================================' -ForegroundColor Cyan
    Write-Host ''
    for ($i = 0; $i -lt $catalog.Count; $i++) {
        $item = $catalog[$i]
        $mark = if ($selected[$item.Name]) { '[x]' } else { '[ ]' }
        $color = if ($selected[$item.Name]) { 'Green' } else { 'Gray' }
        Write-Host ("  {0}. {1} {2,-12} {3}" -f ($i + 1), $mark, $item.Display, $item.Desc) -ForegroundColor $color
    }
    Write-Host ''
    Write-Host '操作: 输入数字 1-9 切换（可空格/逗号分隔，如 "1 3 6"）' -ForegroundColor Yellow
    Write-Host '      A 全选 | N 清空 | P 预设 | L 读取配置 | S 保存配置 | Enter 开始编译 | Q 退出' -ForegroundColor Yellow
    if (-not [string]::IsNullOrWhiteSpace($Message)) {
        Write-Host ''
        Write-Host "  > $Message" -ForegroundColor Magenta
    }
    Write-Host ''
}

function Apply-Preset {
    Write-Host ''
    Write-Host '预设方案:' -ForegroundColor Cyan
    Write-Host '  1. PureShot + PureClip（截图剪贴板）'
    Write-Host '  2. 仅 PureImage（看图）'
    Write-Host '  3. 仅 PureVideo（视频）'
    Write-Host '  4. 仅 PureZip（压缩）'
    Write-Host '  5. 仅 PureFind（搜索）'
    Write-Host '  6. 日常轻装（截图 + 剪贴板 + 看图 + 压缩）'
    $pick = Read-Host '选择预设编号（回车取消）'
    if ([string]::IsNullOrWhiteSpace($pick)) { return '已取消预设选择' }
    $map = @{
        '1' = @('pureshot', 'pureclip')
        '2' = @('pureimage')
        '3' = @('purevideo')
        '4' = @('purezip')
        '5' = @('purefind')
        '6' = @('pureshot', 'pureclip', 'pureimage', 'purezip')
    }
    if (-not $map.ContainsKey($pick.Trim())) { return '无效预设编号' }
    foreach ($item in $catalog) { $selected[$item.Name] = $false }
    foreach ($name in $map[$pick.Trim()]) { $selected[$name] = $true }
    return '已应用预设方案'
}

function Save-Profile([string[]]$Chosen, [string]$EditionName, [bool]$MakeZip) {
    $path = Read-Host '输入保存路径（例如 my-build.json，回车取消）'
    if ([string]::IsNullOrWhiteSpace($path)) { return '已取消保存' }
    $mods = [ordered]@{}
    foreach ($item in $catalog) {
        $mods[$item.Key] = [bool]($Chosen -contains $item.Name)
    }
    $obj = [ordered]@{
        appName = $EditionName
        zip     = $MakeZip
        modules = $mods
    }
    $json = $obj | ConvertTo-Json -Depth 4
    $utf8NoBom = [System.Text.UTF8Encoding]::new($false)
    [System.IO.File]::WriteAllText($path, $json + "`n", $utf8NoBom)
    return "已保存配置到 $path"
}

function Load-Profile {
    $path = Read-Host '输入配置文件路径（例如 build-profile.example.json）'
    if ([string]::IsNullOrWhiteSpace($path)) { return '已取消读取' }
    if (-not (Test-Path -LiteralPath $path)) { return "找不到文件: $path" }
    try {
        $raw = Get-Content -LiteralPath $path -Raw -Encoding UTF8 | ConvertFrom-Json
        if ($null -eq $raw.modules) { return '配置文件缺少 modules 字段' }
        foreach ($item in $catalog) {
            $prop = $raw.modules.PSObject.Properties[$item.Key]
            $selected[$item.Name] = [bool]($null -ne $prop -and $prop.Value)
        }
        return "已读取配置 $path"
    } catch {
        return "读取配置失败: $_"
    }
}

$msg = ''
while ($true) {
    Show-Menu $msg
    $msg = ''
    $line = Read-Host '请输入指令'
    if ($null -eq $line) { exit 0 }
    $trim = $line.Trim()

    if ($trim -eq '') {
        $chosen = @($catalog | Where-Object { $selected[$_.Name] } | ForEach-Object { $_.Name })
        if ($chosen.Count -eq 0) {
            $msg = '请至少勾选 1 个模块'
            continue
        }
        break
    }
    switch -Regex ($trim.ToUpperInvariant()) {
        '^Q$' {
            Write-Host '已退出。'
            exit 0
        }
        '^A$' {
            foreach ($item in $catalog) { $selected[$item.Name] = $true }
            $msg = '已全选 9 个模块'
            continue
        }
        '^N$' {
            foreach ($item in $catalog) { $selected[$item.Name] = $false }
            $msg = '已清空全部选择'
            continue
        }
        '^P$' {
            $msg = Apply-Preset
            continue
        }
        '^L$' {
            $msg = Load-Profile
            continue
        }
        '^S$' {
            $chosen = @($catalog | Where-Object { $selected[$_.Name] } | ForEach-Object { $_.Name })
            $defaultName = if ($chosen.Count -eq 1) {
                ($catalog | Where-Object { $_.Name -eq $chosen[0] } | Select-Object -First 1).Display
            } else { 'PureUtils-Custom' }
            $msg = Save-Profile $chosen $defaultName $true
            continue
        }
        default {
            $tokens = $trim -split '[,\s]+'
            $toggled = 0
            foreach ($tok in $tokens) {
                $n = 0
                if ([int]::TryParse($tok, [ref]$n) -and $n -ge 1 -and $n -le $catalog.Count) {
                    $name = $catalog[$n - 1].Name
                    $selected[$name] = -not $selected[$name]
                    $toggled++
                }
            }
            if ($toggled -eq 0) {
                $msg = "未识别输入: $trim"
            }
        }
    }
}

$defaultAppName = if ($chosen.Count -eq 1) {
    ($catalog | Where-Object { $_.Name -eq $chosen[0] } | Select-Object -First 1).Display
} else {
    'PureUtils'
}
if (-not [string]::IsNullOrWhiteSpace($AppName)) {
    $defaultAppName = $AppName
}
$inputName = Read-Host "应用名 / 独立进程与数据目录标识 [默认: $defaultAppName]"
$finalAppName = if ([string]::IsNullOrWhiteSpace($inputName)) { $defaultAppName } else { $inputName.Trim() }

$makeZip = $true
if ($NoZip) {
    $makeZip = $false
} elseif (-not $Zip) {
    $zipAns = Read-Host '是否同时打包便携 .zip？[Y/n]'
    if ($zipAns.Trim().ToUpperInvariant() -eq 'N') { $makeZip = $false }
}

$buildArgs = @{
    Command = 'custom'
    Version = $Version
    Include = $chosen
    AppName = $finalAppName
}
if (-not [string]::IsNullOrWhiteSpace($OutDir)) { $buildArgs['OutDir'] = $OutDir }
if ($makeZip) { $buildArgs['Zip'] = $true }

Write-Host ''
Write-Host ("开始裁剪编译: {0} ({1})" -f $finalAppName, ($chosen -join ', ')) -ForegroundColor Cyan
& $buildScript @buildArgs
exit $LASTEXITCODE
