param(
    [Parameter(Mandatory)]
    [string]$Version,
    [string]$InstallerSizeMB = '',
    [string]$FullInstallerSizeMB = '',
    [switch]$BinaryMetaOnly
)

$ErrorActionPreference = 'Stop'
$clean = $Version.Trim() -replace '^[vV]+', ''
if ($BinaryMetaOnly) {
    if ($clean -notmatch '^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$') {
        throw "Invalid semantic version '$Version'; expected X.Y.Z or X.Y.Z-beta.N"
    }
} else {
    if ($clean -notmatch '^(\d+)\.(\d+)\.(\d+)$') {
        throw "Invalid semantic version '$Version'; expected X.Y.Z (e.g. 1.2.0)"
    }
}
$major = [int]$Matches[1]
$minor = [int]$Matches[2]
$patch = [int]$Matches[3]
$coreVer = "$major.$minor.$patch"

$root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$utf8NoBom = [System.Text.UTF8Encoding]::new($false)
$utf8WithBom = [System.Text.UTF8Encoding]::new($true)

function Update-TextFile([string]$RelPath, [scriptblock]$Transform) {
    $fullPath = Join-Path $root $RelPath
    if (-not (Test-Path -LiteralPath $fullPath)) {
        throw "Missing target file: $fullPath"
    }
    $rawBytes = [System.IO.File]::ReadAllBytes($fullPath)
    $hadBom = ($rawBytes.Length -ge 3 -and $rawBytes[0] -eq 0xEF -and $rawBytes[1] -eq 0xBB -and $rawBytes[2] -eq 0xBF)
    $wantBom = ($RelPath -like '*.ps1') -or $hadBom
    $orig = if ($hadBom) { $utf8NoBom.GetString($rawBytes, 3, $rawBytes.Length - 3) } else { $utf8NoBom.GetString($rawBytes) }
    $next = & $Transform $orig
    if (($next -ne $orig) -or ($wantBom -ne $hadBom)) {
        $enc = if ($wantBom) { $utf8WithBom } else { $utf8NoBom }
        [System.IO.File]::WriteAllText($fullPath, $next, $enc)
        Write-Host "Updated $RelPath -> v$clean"
    } else {
        Write-Host "Unchanged $RelPath (already v$clean)"
    }
}

Update-TextFile 'pkg\purekit\core\version.go' {
    param($s)
    [regex]::Replace($s, '(?m)^var AppVersion = "[^"]+"', "var AppVersion = `"$clean`"")
}

if (-not $BinaryMetaOnly) {
    Update-TextFile 'installer\pureutils.iss' {
        param($s)
        [regex]::Replace($s, '(?m)^(\s*#define AppVersion\s+)"\d+\.\d+\.\d+"', "`${1}`"$clean`"")
    }

    Update-TextFile 'build.ps1' {
        param($s)
        $s = [regex]::Replace($s, '(?m)^(\s*\[string\]\$Version\s*=\s*)''\d+\.\d+\.\d+''', "`${1}'$clean'")
        $s = [regex]::Replace($s, '-Version \d+\.\d+\.\d+', "-Version $clean")
        return $s
    }

    if (Test-Path -LiteralPath (Join-Path $root 'build-custom.ps1')) {
        Update-TextFile 'build-custom.ps1' {
            param($s)
            [regex]::Replace($s, '(?m)^(\s*\[string\]\$Version\s*=\s*)''\d+\.\d+\.\d+''', "`${1}'$clean'")
        }
    }

    Update-TextFile '.github\workflows\ci.yml' {
        param($s)
        [regex]::Replace($s, '-Version "\d+\.\d+\.\d+-ci"', "-Version `"$clean-ci`"")
    }
}

Update-TextFile 'tools\genicon\main.go' {
    param($s)
    $s = [regex]::Replace($s, '(name="com\.pureutils\.app"\s+version=")\d+\.\d+\.\d+\.0(")', "`${1}$coreVer.0`${2}")
    $s = [regex]::Replace($s, 'le\.PutUint32\(fixed\[8:\],\s*uint32\(\d+\)<<16\|uint32\(\d+\)\)', "le.PutUint32(fixed[8:], uint32($major)<<16|uint32($minor))")
    $s = [regex]::Replace($s, 'le\.PutUint32\(fixed\[12:\],\s*uint32\(\d+\)<<16\|uint32\(0\)\)', "le.PutUint32(fixed[12:], uint32($patch)<<16|uint32(0))")
    $s = [regex]::Replace($s, '\{"FileVersion",\s*"[^"]+"\}', "{`"FileVersion`", `"$clean`"}")
    $s = [regex]::Replace($s, '\{"ProductVersion",\s*"[^"]+"\}', "{`"ProductVersion`", `"$clean`"}")
    return $s
}

if ($BinaryMetaOnly) {
    return
}

foreach ($readme in @('README.md', 'README.en.md')) {
    Update-TextFile $readme {
        param($s)
        $s = [regex]::Replace($s, 'PureUtils-\d+\.\d+\.\d+-setup\.exe', "PureUtils-$clean-setup.exe")
        $s = [regex]::Replace($s, 'PureUtils-\d+\.\d+\.\d+-setup-full\.exe', "PureUtils-$clean-setup-full.exe")
        return $s
    }
}

Update-TextFile 'docs\index.html' {
    param($s)
    $s = [regex]::Replace($s, '<span class="brand-ver">v\d+\.\d+\.\d+</span>', "<span class=`"brand-ver`">v$clean</span>")
    $s = [regex]::Replace($s, '下载安装程序 · v\d+\.\d+\.\d+', "下载安装程序 · v$clean")
    $s = [regex]::Replace($s, 'Download Installer · v\d+\.\d+\.\d+', "Download Installer · v$clean")
    $s = [regex]::Replace($s, 'PureUtils-\d+\.\d+\.\d+-setup\.exe', "PureUtils-$clean-setup.exe")
    $s = [regex]::Replace($s, 'PureUtils-\d+\.\d+\.\d+-setup-full\.exe', "PureUtils-$clean-setup-full.exe")
    $escapedVer = [regex]::Escape($clean)
    if (-not [string]::IsNullOrWhiteSpace($InstallerSizeMB)) {
        $sizeLabel = "$($InstallerSizeMB.Trim()) MB"
        $s = [regex]::Replace($s, "(PureUtils-$escapedVer-setup\.exe\s+\()[^)]+(\))", "`${1}$sizeLabel`${2}")
    }
    if (-not [string]::IsNullOrWhiteSpace($FullInstallerSizeMB)) {
        $fullSizeLabel = "$($FullInstallerSizeMB.Trim()) MB"
        $s = [regex]::Replace($s, "(PureUtils-$escapedVer-setup-full\.exe\s+\()[^)]+(\))", "`${1}$fullSizeLabel`${2}")
    }
    return $s
}
