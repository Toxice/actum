$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

# Ensure TLS 1.2 on Windows PowerShell 5.1
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$Repo = 'Toxice/ostio-cli'
$InstallDir = if ($env:OSTIO_INSTALL_DIR) { $env:OSTIO_INSTALL_DIR } else { Join-Path $HOME 'ostio' }
$Version = if ($env:OSTIO_VERSION) { $env:OSTIO_VERSION } else { 'latest' }
$SkipPath = ($env:OSTIO_NO_PATH -eq '1')

if ($Version -eq 'latest') {
    $Url = "https://github.com/$Repo/releases/latest/download/ostio.exe"
} else {
    $Tag = if ($Version.StartsWith('v')) { $Version } else { "v$Version" }
    $Url = "https://github.com/$Repo/releases/download/$Tag/ostio.exe"
}

function Test-PathContains {
    param(
        [string]$PathValue,
        [string]$Dir
    )
    if ([string]::IsNullOrWhiteSpace($PathValue)) {
        return $false
    }
    $normDir = $Dir.Trim().TrimEnd('\')
    foreach ($entry in ($PathValue -split ';')) {
        if ($entry.Trim().TrimEnd('\') -ieq $normDir) {
            return $true
        }
    }
    return $false
}

function Add-PathEntry {
    param(
        [string]$PathValue,
        [string]$Dir
    )
    $parts = @()
    if (-not [string]::IsNullOrWhiteSpace($PathValue)) {
        $parts = @($PathValue -split ';' | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    }
    $parts += $Dir
    return ($parts -join ';')
}

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$Target = Join-Path $InstallDir 'ostio.exe'
$TmpFile = Join-Path $InstallDir "ostio.exe.$PID.tmp"

Write-Host "Downloading $Url..."
try {
    Invoke-WebRequest -Uri $Url -OutFile $TmpFile -UseBasicParsing
    Move-Item -Force -Path $TmpFile -Destination $Target
} catch {
    if (Test-Path $TmpFile) {
        Remove-Item -Force $TmpFile -ErrorAction SilentlyContinue
    }
    throw "Failed to install ostio.exe (if ostio is currently running, close it and try again): $($_.Exception.Message)"
}

$PathAdded = $false
if (-not $SkipPath) {
    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if (-not (Test-PathContains -PathValue $userPath -Dir $InstallDir)) {
        $newUserPath = Add-PathEntry -PathValue $userPath -Dir $InstallDir
        [Environment]::SetEnvironmentVariable('Path', $newUserPath, 'User')
        $PathAdded = $true
    }

    if (-not (Test-PathContains -PathValue $env:Path -Dir $InstallDir)) {
        $env:Path = Add-PathEntry -PathValue $env:Path -Dir $InstallDir
    }
}

$verOutput = & $Target version
if ($LASTEXITCODE -ne 0) {
    throw "ostio.exe was downloaded to $Target, but 'ostio version' exited with code $LASTEXITCODE."
}

Write-Host "Installed $verOutput to $Target"
if ($PathAdded) {
    Write-Host "Added $InstallDir to your user PATH (and this terminal session)."
}
Write-Host ''
Write-Host 'Run: ostio setup'
