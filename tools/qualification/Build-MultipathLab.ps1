#Requires -Version 7.0
# Package a fresh lab from the verified Windows build. Never collect files
# from an existing profile or copy a whole build directory.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$OutputDirectory,
    [string]$DesktopBin = (Join-Path $PSScriptRoot '../../desktop/bin')
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$repo = (Resolve-Path (Join-Path $PSScriptRoot '../..')).Path
$docs = Join-Path $repo 'docs/architecture/multipath'
$dest = (New-Item -ItemType Directory -Path $OutputDirectory).FullName
foreach ($dir in 'bin', 'tools', 'linux-amd64', 'linux-arm64') {
    New-Item -ItemType Directory -Path (Join-Path $dest $dir) | Out-Null
}
foreach ($name in 'hypomux.exe', 'hypomux-ui.exe', 'hypomux-cli.exe', 'hypomux-engine.exe') {
    Copy-Item -LiteralPath (Join-Path $DesktopBin $name) -Destination "$dest/bin"
}
foreach ($name in 'sing-box.exe', 'wintun.dll') {
    Copy-Item -LiteralPath (Join-Path $repo "bin/$name") -Destination "$dest/bin"
}
Copy-Item -LiteralPath "$repo/LICENSE" -Destination $dest
Copy-Item -LiteralPath "$repo/bin/README.md" -Destination "$dest/bundled-runtime.md"
Copy-Item -LiteralPath "$docs/desktop-lab.md" -Destination "$dest/README.md"
foreach ($name in 'deploy.md', 'plan.desktop.example.json', 'plan.tun.example.json', 'plan.multi.example.json', 'adaptive.md', 'tun-acceptance.md') {
    Copy-Item -LiteralPath (Join-Path $docs $name) -Destination $dest
}
Copy-Item -LiteralPath "$PSScriptRoot/start-multipath-lab.ps1" -Destination $dest
@(
    '@echo off'
    'setlocal'
    '"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -File "%~dp0start-multipath-lab.ps1"'
    'if errorlevel 1 pause'
) | Set-Content -LiteralPath "$dest/Start-Lab.cmd" -Encoding ascii

function Build-LabTool([string]$Name, [string]$RelativePath) {
    $linkFlags = '-s -w'
    if ($Name -eq 'hypomux-server') {
        $version = (Get-Content -LiteralPath "$repo/desktop/VERSION" -Raw).Trim()
        $linkFlags += " -X main.releaseVersion=$version"
    }
    & go -C "$repo/engine" build -mod=readonly -trimpath -buildvcs=false "-ldflags=$linkFlags" -o "$dest/$RelativePath" "./cmd/$Name"
    if ($LASTEXITCODE -ne 0) { throw "Failed to build $RelativePath" }
}
$saved = $env:GOOS, $env:GOARCH, $env:CGO_ENABLED
try {
    $env:CGO_ENABLED = '0'
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    foreach ($name in 'hypomux-mpbench', 'hypomux-mpverify', 'hypomux-server') {
        Build-LabTool $name "tools/$name.exe"
    }
    $env:GOOS = 'linux'
    foreach ($arch in 'amd64', 'arm64') {
        $env:GOARCH = $arch
        Build-LabTool 'hypomux-server' "linux-$arch/hypomux-server"
        foreach ($name in 'hypomux-gateway.service', 'install-user-service.sh') {
            # A Windows checkout may use CRLF for systemd units.
            $content = [IO.File]::ReadAllText((Join-Path $repo "tools/gateway/$name"))
            [IO.File]::WriteAllText((Join-Path $dest "linux-$arch/$name"), $content.Replace("`r`n", "`n"))
        }
    }
} finally {
    $env:GOOS, $env:GOARCH, $env:CGO_ENABLED = $saved
}

$checksums = foreach ($file in Get-ChildItem -LiteralPath $dest -Recurse -File | Sort-Object FullName) {
    if ($file.Length -eq 0) { throw "Empty file: $($file.Name)" }
    $relative = [IO.Path]::GetRelativePath($dest, $file.FullName).Replace('\', '/')
    $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $file.FullName).Hash.ToLowerInvariant()
    "$hash  $relative"
}
$checksums | Set-Content -LiteralPath "$dest/SHA256SUMS" -Encoding ascii
