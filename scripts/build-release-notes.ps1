param(
    [Parameter(Mandatory)][string]$Version,
    [Parameter(Mandatory)][string]$InstallerSizeMB,
    [Parameter(Mandatory)][long]$InstallerBytes,
    [Parameter(Mandatory)][string]$Sha256,
    [string]$FullInstallerSizeMB = '',
    [long]$FullInstallerBytes = 0,
    [string]$FullSha256 = '',
    [string]$StandaloneDir = '',
    [Parameter(Mandatory)][string]$OutputPath,
    [string]$Ref = 'HEAD',
    [string]$NotesZh = '',
    [string]$NotesEn = '',
    [string]$NotesFile = '',
    [string]$Repo = 'WangsYi/PureUtils',
    [switch]$Prerelease
)

$ErrorActionPreference = 'Stop'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8
$utf8NoBom = [System.Text.UTF8Encoding]::new($false)

$ver = $Version.Trim() -replace '^[vV]+', ''
if ($ver -notmatch '^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$') {
    throw "Invalid release version '$Version'; expected X.Y.Z or X.Y.Z-beta.N"
}
$tag = "v$ver"
$isPrerelease = [bool]$Prerelease -or (-not [string]::IsNullOrWhiteSpace($Matches[4]))
$root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)

function Parse-SemVer([string]$Raw) {
    $clean = $Raw.Trim() -replace '^[vV]+', ''
    if ($clean -notmatch '^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$') {
        return $null
    }
    $preParts = @()
    if (-not [string]::IsNullOrWhiteSpace($Matches[4])) {
        $preParts = @($Matches[4].Split('.') | Where-Object { $_ -ne '' })
    }
    return [pscustomobject]@{
        Major = [int]$Matches[1]
        Minor = [int]$Matches[2]
        Patch = [int]$Matches[3]
        Pre   = $preParts
    }
}

function Compare-SemVer($a, $b) {
    foreach ($field in @('Major', 'Minor', 'Patch')) {
        if ($a.$field -lt $b.$field) { return -1 }
        if ($a.$field -gt $b.$field) { return 1 }
    }
    if ($a.Pre.Count -eq 0 -and $b.Pre.Count -eq 0) { return 0 }
    if ($a.Pre.Count -eq 0) { return 1 }
    if ($b.Pre.Count -eq 0) { return -1 }
    $minLen = [Math]::Min($a.Pre.Count, $b.Pre.Count)
    for ($i = 0; $i -lt $minLen; $i++) {
        $pa = $a.Pre[$i]
        $pb = $b.Pre[$i]
        $aNum = $pa -match '^\d+$'
        $bNum = $pb -match '^\d+$'
        if ($aNum -and $bNum) {
            $na = [int]$pa
            $nb = [int]$pb
            if ($na -lt $nb) { return -1 }
            if ($na -gt $nb) { return 1 }
        } elseif ($aNum) {
            return -1
        } elseif ($bNum) {
            return 1
        } else {
            $cmp = [string]::Compare($pa.ToLowerInvariant(), $pb.ToLowerInvariant(), [System.StringComparison]::Ordinal)
            if ($cmp -ne 0) {
                if ($cmp -lt 0) { return -1 }
                return 1
            }
        }
    }
    if ($a.Pre.Count -lt $b.Pre.Count) { return -1 }
    if ($a.Pre.Count -gt $b.Pre.Count) { return 1 }
    return 0
}

$targetSemver = Parse-SemVer $ver

# Find the highest semantic version tag strictly below $ver
$allTags = @(& git -C $root tag --list 'v[0-9]*.[0-9]*.[0-9]*' 2>$null)
$prevTag = $null
$bestPrevVer = $null
foreach ($t in $allTags) {
    $isCandidate = if ($isPrerelease) {
        $t -match '^v\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$'
    } else {
        $t -match '^v\d+\.\d+\.\d+$'
    }
    if (-not $isCandidate) { continue }
    $cand = Parse-SemVer $t
    if ($null -eq $cand) { continue }
    if ((Compare-SemVer $cand $targetSemver) -lt 0) {
        if ($null -eq $bestPrevVer -or (Compare-SemVer $cand $bestPrevVer) -gt 0) {
            $bestPrevVer = $cand
            $prevTag = $t
        }
    }
}

$rangeSpec = if ($prevTag) { "$prevTag..$Ref" } else { $Ref }

$logArgs = @('-C', $root, '-c', 'i18n.logOutputEncoding=utf-8', 'log')
if ($prevTag) {
    $logArgs += "$prevTag..$Ref"
} else {
    $logArgs += @('-n', '15', $Ref)
}
$logArgs += @('--pretty=format:%s||%h', '--no-merges')

$rawLog = @(& git @logArgs 2>$null)
$commits = New-Object System.Collections.Generic.List[psobject]
foreach ($entry in $rawLog) {
    if ([string]::IsNullOrWhiteSpace($entry)) { continue }
    $idx = $entry.LastIndexOf('||')
    if ($idx -lt 0) { continue }
    $subj = $entry.Substring(0, $idx).Trim()
    $hash = $entry.Substring($idx + 2).Trim()
    if ([string]::IsNullOrWhiteSpace($subj) -or $subj -match '\[skip ci\]') { continue }

    $cat = 'other'
    if ($subj -match '^(?<type>feat|fix|perf|refactor|style|docs|ci|build|chore|test)(\([^)]*\))?!?:') {
        switch ($Matches['type'].ToLowerInvariant()) {
            'feat' { $cat = 'feat' }
            'fix' { $cat = 'fix' }
            { $_ -in @('perf', 'refactor', 'style') } { $cat = 'perf' }
        }
    }
    $commits.Add([pscustomobject]@{
        Subject  = $subj
        Hash     = $hash
        Category = $cat
    })
}

$resolvedNotesFile = $NotesFile
if ([string]::IsNullOrWhiteSpace($resolvedNotesFile)) {
    $candidate = Join-Path $root "release-notes\$tag.md"
    if (Test-Path -LiteralPath $candidate) {
        $resolvedNotesFile = $candidate
    }
} elseif (-not [System.IO.Path]::IsPathRooted($resolvedNotesFile)) {
    $candidate = Join-Path $root $resolvedNotesFile
    if (Test-Path -LiteralPath $candidate) {
        $resolvedNotesFile = $candidate
    }
}

$zhBody = ''
$enBody = ''
if (-not [string]::IsNullOrWhiteSpace($resolvedNotesFile) -and (Test-Path -LiteralPath $resolvedNotesFile)) {
    $curatedRaw = [System.IO.File]::ReadAllText($resolvedNotesFile, $utf8NoBom)
    if ($curatedRaw -match '(?s)<!--\s*zh:start\s*-->(.*?)<!--\s*zh:end\s*-->') {
        $zhBody = $Matches[1].Trim()
    }
    if ($curatedRaw -match '(?s)<!--\s*en:start\s*-->(.*?)<!--\s*en:end\s*-->') {
        $enBody = $Matches[1].Trim()
    }
}

if (-not [string]::IsNullOrWhiteSpace($NotesZh)) {
    $zhBody = $NotesZh.Trim()
}
if (-not [string]::IsNullOrWhiteSpace($NotesEn)) {
    $enBody = $NotesEn.Trim()
}

function Format-ConciseCommits([string]$Lang) {
    $picked = @($commits | Where-Object { $_.Category -in @('feat', 'fix', 'perf') })
    if ($picked.Count -eq 0) {
        $picked = @($commits)
    }
    if ($picked.Count -eq 0) {
        if ($Lang -eq 'zh') {
            return "- ``$tag`` 维护更新。"
        }
        return "- Maintenance release for ``$tag``."
    }
    $buf = New-Object System.Collections.Generic.List[string]
    foreach ($item in $picked) {
        $buf.Add("- $($item.Subject) (``$($item.Hash)``)")
    }
    return ($buf -join "`n")
}

if ([string]::IsNullOrWhiteSpace($zhBody)) {
    $zhBody = Format-ConciseCommits 'zh'
}
if ([string]::IsNullOrWhiteSpace($enBody)) {
    $enBody = Format-ConciseCommits 'en'
}

$shaLower = $Sha256.Trim().ToLowerInvariant()
$sizeLabel = $InstallerSizeMB.Trim()

$lines = New-Object System.Collections.Generic.List[string]
if ($isPrerelease) {
    $lines.Add('> [!NOTE]')
    $lines.Add('> **Beta 预发布测试版本**：可在「设置 → 高级 → 软件更新」中将 **更新渠道** 切换为 **测试版 (Beta)** 自动获取后续测试更新；如需稳定正式版，请使用 Latest 正式发行版或切回 **稳定版** 渠道。')
    $lines.Add('>')
    $lines.Add('> **Beta Pre-release**: Switch **Update Channel** to **Beta** in *Settings → Advanced → Software Updates* to receive beta updates, or stay on **Stable** for production builds.')
    $lines.Add('')
}
$lines.Add('### 更新内容')
$lines.Add('')
$lines.Add($zhBody)
$lines.Add('')
$lines.Add('---')
$lines.Add('')
$lines.Add('### Highlights')
$lines.Add('')
$lines.Add($enBody)
$lines.Add('')
$lines.Add('---')
$lines.Add('')
$lines.Add("**标准安装包 / Standard Installer**: ``PureUtils-$ver-setup.exe`` ($sizeLabel MB) · SHA-256: ``$shaLower``")
if (-not [string]::IsNullOrWhiteSpace($FullInstallerSizeMB) -and -not [string]::IsNullOrWhiteSpace($FullSha256)) {
    $fullSizeLabel = $FullInstallerSizeMB.Trim()
    $fullShaLower = $FullSha256.Trim().ToLowerInvariant()
    $lines.Add("**离线全组件大包 / All-in-One Offline Installer**: ``PureUtils-$ver-setup-full.exe`` ($fullSizeLabel MB，额外内置 PP-OCRv5 增强引擎与 PawnIO 温度传感器包，零额外下载 / includes PP-OCRv5 OCR engine & PawnIO sensor pack for full offline setup) · SHA-256: ``$fullShaLower``")
}
if (-not [string]::IsNullOrWhiteSpace($StandaloneDir) -and (Test-Path -LiteralPath $StandaloneDir)) {
    $standaloneZips = @(Get-ChildItem -LiteralPath $StandaloneDir -Filter "PureUtils-$ver-*-x64.zip" -File | Sort-Object Name)
    if ($standaloneZips.Count -gt 0) {
        $lines.Add('')
        $lines.Add('<details><summary>单模块独立便携版 / Standalone Single-Module Portable Editions (' + $standaloneZips.Count + ')</summary>')
        $lines.Add('')
        $lines.Add('每个单体版均具备独立进程名、单实例锁与 `%LOCALAPPDATA%\<Module>` 数据目录，可与主套件或其他单体版同时运行。')
        $lines.Add('')
        $lines.Add('| 文件 / Asset | 大小 / Size | SHA-256 |')
        $lines.Add('| --- | ---: | --- |')
        foreach ($zf in $standaloneZips) {
            $zmb = '{0:F1} MB' -f ($zf.Length / 1MB)
            $zsha = (Get-FileHash -LiteralPath $zf.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
            $lines.Add("| ``$($zf.Name)`` | $zmb | ``$zsha`` |")
        }
        $lines.Add('')
        $lines.Add('</details>')
        $lines.Add('')
    }
}
if ($prevTag) {
    $lines.Add("**Changelog**: https://github.com/$Repo/compare/$prevTag...$tag")
}

$outParent = Split-Path -Parent $OutputPath
if (-not [string]::IsNullOrWhiteSpace($outParent)) {
    New-Item -ItemType Directory -Force -Path $outParent | Out-Null
}
[System.IO.File]::WriteAllText($OutputPath, ($lines -join "`n") + "`n", $utf8NoBom)
Write-Host "Generated concise release notes ($rangeSpec, commits=$($commits.Count)) -> $OutputPath"
