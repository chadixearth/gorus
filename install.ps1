# Install gorus from GitHub Releases (Windows amd64 and arm64).
# Usage: irm https://raw.githubusercontent.com/chadixearth/gorus/main/install.ps1 | iex
# Optional env vars:
#   $env:GORUS_VERSION      specific tag or version (e.g. v0.1.2 or 0.1.2); defaults to latest
#   $env:GORUS_INSTALL_DIR  destination directory; defaults to "$env:LOCALAPPDATA\Programs\gorus"

$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$Repo = 'chadixearth/gorus'
$InstallDir = if ($env:GORUS_INSTALL_DIR) { $env:GORUS_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\gorus' }

$Arch = $null
try {
    $osArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString().ToLowerInvariant()
    switch ($osArch) {
        'x64'   { $Arch = 'amd64' }
        'arm64' { $Arch = 'arm64' }
    }
} catch {}

if (-not $Arch) {
    switch ($env:PROCESSOR_ARCHITECTURE.ToLowerInvariant()) {
        'amd64' { $Arch = 'amd64' }
        'arm64' { $Arch = 'arm64' }
        default { throw "Unsupported Windows architecture: $env:PROCESSOR_ARCHITECTURE" }
    }
}

if ($env:GORUS_VERSION) {
    $Tag = if ($env:GORUS_VERSION.StartsWith('v')) { $env:GORUS_VERSION } else { "v$($env:GORUS_VERSION)" }
} else {
    $req = [System.Net.HttpWebRequest]::Create("https://github.com/$Repo/releases/latest")
    $req.AllowAutoRedirect = $true
    $req.UserAgent = 'gorus-installer'
    $resp = $req.GetResponse()
    try {
        $finalUri = $resp.ResponseUri.AbsoluteUri
    } finally {
        $resp.Close()
    }
    $Tag = ($finalUri.TrimEnd('/') -split '/')[-1]
    if (-not $Tag -or $Tag -eq 'latest') {
        throw "Could not determine latest release tag from $finalUri"
    }
}

$Ver = $Tag.TrimStart('v')
$Name = "gorus_${Ver}_windows_${Arch}"
$Archive = "${Name}.zip"
$BaseUrl = "https://github.com/$Repo/releases/download/$Tag"

$Tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("gorus-install-" + [System.Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $Tmp -Force | Out-Null

try {
    Write-Host "Downloading $Tag (windows/$Arch)..."
    $ArchivePath = Join-Path $Tmp $Archive
    $ChecksumsPath = Join-Path $Tmp 'checksums.txt'
    Invoke-WebRequest -Uri "$BaseUrl/$Archive" -OutFile $ArchivePath -UseBasicParsing
    Invoke-WebRequest -Uri "$BaseUrl/checksums.txt" -OutFile $ChecksumsPath -UseBasicParsing

    $Expected = $null
    foreach ($line in Get-Content $ChecksumsPath) {
        if ($line -match '^\s*([a-fA-F0-9]{64})\s+(.+?)\s*$') {
            if ($Matches[2] -eq $Archive) {
                $Expected = $Matches[1].ToLowerInvariant()
                break
            }
        }
    }
    if (-not $Expected) {
        throw "Checksum for $Archive not found in checksums.txt"
    }

    $Actual = (Get-FileHash -Path $ArchivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($Actual -ne $Expected) {
        throw "Checksum mismatch for $Archive (expected $Expected, got $Actual)"
    }

    Expand-Archive -Path $ArchivePath -DestinationPath $Tmp -Force
    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null

    $SrcBin = Join-Path (Join-Path $Tmp $Name) 'gorus.exe'
    $DstBin = Join-Path $InstallDir 'gorus.exe'
    # Windows cannot overwrite a running gorus.exe (an open agent's 'gorus mcp'),
    # but it can rename one: move the old binary aside, then copy the new one in.
    # A running process keeps its old copy until it restarts. Old copies are
    # deleted as soon as nothing runs them, at the latest by the next install.
    Get-ChildItem -Path $InstallDir -Filter 'gorus.exe.old-*' -ErrorAction SilentlyContinue |
        ForEach-Object { Remove-Item -LiteralPath $_.FullName -Force -ErrorAction SilentlyContinue }
    $OldBin = $null
    if (Test-Path -LiteralPath $DstBin) {
        $OldBin = "$DstBin.old-" + [System.Guid]::NewGuid().ToString('N').Substring(0, 8)
        try { Move-Item -LiteralPath $DstBin -Destination $OldBin } catch { $OldBin = $null }
    }
    try {
        Copy-Item -LiteralPath $SrcBin -Destination $DstBin -Force
    } catch {
        if ($OldBin -and -not (Test-Path -LiteralPath $DstBin)) {
            Move-Item -LiteralPath $OldBin -Destination $DstBin -ErrorAction SilentlyContinue
        }
        throw "Could not replace $DstBin. Close Claude Code or any running 'gorus mcp' process and try again.`n$_"
    }
    if ($OldBin) {
        Remove-Item -LiteralPath $OldBin -Force -ErrorAction SilentlyContinue
        if (Test-Path -LiteralPath $OldBin) {
            Write-Host "A running gorus (such as an agent's 'gorus mcp') keeps the old version until you restart it."
        }
    }

    if ($env:GORUS_NO_MODIFY_PATH -ne '1') {
        $UserPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        $Entries = if ($UserPath) { $UserPath -split ';' | Where-Object { $_ -ne '' } } else { @() }
        $AlreadyInPath = $Entries | Where-Object { $_.TrimEnd('\') -ieq $InstallDir.TrimEnd('\') }
        if (-not $AlreadyInPath) {
            $NewUserPath = if ($UserPath) { "$UserPath;$InstallDir" } else { $InstallDir }
            [Environment]::SetEnvironmentVariable('Path', $NewUserPath, 'User')
            Write-Host "Added $InstallDir to your user PATH (open a new terminal if another window doesn't see it)."
        }
        if (($env:Path -split ';' | Where-Object { $_.TrimEnd('\') -ieq $InstallDir.TrimEnd('\') }).Count -eq 0) {
            $env:Path = "$InstallDir;$env:Path"
        }
    }

    $InstalledVer = & $DstBin version
    Write-Host "Installed $InstalledVer to $DstBin"
    Write-Host ""
    Write-Host "Next steps:"
    Write-Host "  gorus model pull minishlab/potion-base-8M    # optional 7.6 MiB semantic model (recommended)"
    Write-Host "  Claude Code: /plugin marketplace add chadixearth/gorus, then /plugin install gorus@gorus"
    Write-Host "  Other MCP clients run 'gorus mcp': https://chadixearth.github.io/gorus/mcp-memory-server/"
} finally {
    Remove-Item -Path $Tmp -Recurse -Force -ErrorAction SilentlyContinue
}
