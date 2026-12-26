#Requires -Version 5.0
<#
.SYNOPSIS
Start the extracted HypoMux multipath lab as a standard Windows user.
.DESCRIPTION
Run from a private, trusted local folder. -CheckOnly validates the layout
without writing files or starting a process. Use Toolbox or Routing Rules.
Do not install updates, enable login startup or take over a busy machine.
This launcher isolates the initial profile. It does not sandbox the desktop.
#>
[CmdletBinding()]
param([switch]$CheckOnly)

if ($MyInvocation.InvocationName -eq '.') { throw 'Run this script directly. Do not dot-source it.' }
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Assert-LabIdle {
    # The Agent and UI have user-wide instance identities. Leave any running
    # installation alone. An idle installed Core service lives in session 0.
    foreach ($name in 'hypomux', 'hypomux-ui', 'hypomux-engine') {
        foreach ($item in [Diagnostics.Process]::GetProcessesByName($name)) {
            try {
                if ($name -ne 'hypomux-engine' -or $item.SessionId -ne 0) {
                    throw 'HypoMux is already running. Leave it running and try the lab later.'
                }
            } finally { $item.Dispose() }
        }
    }
}

function Assert-LabItem([IO.FileSystemInfo]$Item) {
    if (-not $Item.Exists -or ($Item.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw "Missing path or unsupported link: $($Item.FullName)"
    }
}

function Assert-LabTree([IO.DirectoryInfo]$Directory) {
    Assert-LabItem $Directory
    foreach ($child in $Directory.EnumerateFileSystemInfos()) {
        Assert-LabItem $child
        if ($child -is [IO.DirectoryInfo]) { Assert-LabTree $child }
    }
}

function New-LabFile([string]$Path, [string]$Content) {
    $bytes = [Text.Encoding]::ASCII.GetBytes($Content)
    $file = [IO.File]::Open($Path, 'CreateNew', 'Write', 'None')
    try { $file.Write($bytes, 0, $bytes.Length) } finally { $file.Dispose() }
}

function Assert-LabSettings([IO.FileInfo]$File) {
    # Permit saved routing rules and adapter selections. The desktop also checks
    # for ambiguous profile keys before applying the profile.
    if ($File.Length -gt 4194304) { throw 'Unexpected profile size.' }
    $profileData = [IO.File]::ReadAllText($File.FullName) | ConvertFrom-Json
    if ($profileData -isnot [PSCustomObject] -or $profileData.profile_format -cne 'hypomux-profile' -or
        $profileData.profile_version -ne 1 -or $profileData.mode -cnotin 'proxy', 'tun' -or
        $profileData.disable_external_control -isnot [bool] -or -not $profileData.disable_external_control) {
        throw 'Unrecognized lab profile. Leave it intact and extract a fresh copy.'
    }
    foreach ($key in 'autostart', 'auto_start_engine', 'system_proxy_takeover', 'close_to_tray',
                      'auto_connect_wifi', 'force_tun_connectivity_bypass') {
        if ($key -in 'auto_connect_wifi', 'force_tun_connectivity_bypass' -and
            $null -eq $profileData.PSObject.Properties[$key]) { continue }
        if ($profileData.$key -isnot [bool] -or $profileData.$key) {
            throw "Unsafe lab option: $key. Leave it intact and extract a fresh copy."
        }
    }
}

function Assert-LabPlan([string]$Folder) {
    $path = Join-Path $Folder 'plan.json'
    if (-not (Test-Path -LiteralPath $path)) { return }
    try {
        $file = [IO.FileInfo]::new($path)
        Assert-LabItem $file
        if ($file.Length -gt 65536) { throw 'Plan too large.' }
        $plan = [IO.File]::ReadAllText($path) | ConvertFrom-Json
        if ($plan.version -ne 1 -or -not $plan.nodes) { throw 'Invalid plan.' }
        # Do not open identities. Core checks pairing when the user selects an exit.
        foreach ($node in $plan.nodes) {
            foreach ($relative in $node.identity, $node.peer) {
                if ($relative -isnot [string] -or -not $relative -or
                    [IO.Path]::IsPathRooted($relative) -or $relative.Contains(':') -or
                    ($relative -split '[/\\]') -contains '..') { throw 'Non-local path.' }
                $resolved = [IO.Path]::GetFullPath((Join-Path $Folder $relative))
                if (-not $resolved.StartsWith($Folder + '\', [StringComparison]::OrdinalIgnoreCase)) {
                    throw 'Outside plan directory.'
                }
            }
        }
    } catch { throw 'Check multipath\plan.json. Use relative identity and peer paths inside multipath.' }
}

if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) { throw 'Windows is required.' }
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = [Security.Principal.WindowsPrincipal]::new($identity)
if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator) -or $identity.IsSystem) {
    throw 'Run in a standard, non-elevated PowerShell window.'
}
Assert-LabIdle

# Go expands dollar-prefixed environment variables in HYPOMUX_DATA_DIR.
$root = [IO.DirectoryInfo]::new($PSScriptRoot)
if ($root.FullName -notmatch '^[a-z]:\\' -or $root.FullName.Contains('$') -or
    [IO.DriveInfo]::new($root.Root.FullName).DriveType -ne [IO.DriveType]::Fixed) {
    throw 'Extract to a local fixed drive. Avoid dollar signs in the folder path.'
}
for ($dir = $root; $null -ne $dir; $dir = $dir.Parent) { Assert-LabItem $dir }
$bin = Join-Path $root.FullName 'bin'
Assert-LabItem ([IO.DirectoryInfo]::new($bin))
foreach ($name in 'hypomux.exe', 'hypomux-ui.exe', 'hypomux-engine.exe') {
    Assert-LabItem ([IO.FileInfo]::new((Join-Path $bin $name)))
}
# The Agent searches a nested bin before its own directory.
if (Test-Path -LiteralPath (Join-Path $bin 'bin')) { throw 'Unexpected nested bin folder.' }

$data = Join-Path $root.FullName 'lab-data'
$profileDir = Join-Path $data 'home'
$pairing = Join-Path $data 'multipath'
$marker = '.hypomux-multipath-lab-v1'
$files = [ordered]@{
    'settings.json' = '{"profile_format":"hypomux-profile","profile_version":1,"mode":"proxy","system_proxy_takeover":false,"disable_external_control":true,"close_to_tray":false,"autostart":false,"auto_start_engine":false,"auto_connect_wifi":false}'
    'blocked_domains.json' = '{}'
    $marker = $identity.User.Value
}
$existing = $false
if (Test-Path -LiteralPath $data) {
    Assert-LabTree ([IO.DirectoryInfo]::new($data))
    foreach ($unsafe in 'proxy-owned', 'config.json', 'home\.hypomux') {
        if (Test-Path -LiteralPath (Join-Path $data $unsafe)) {
            throw 'A previous profile or recovery journal exists. Leave it intact and extract a fresh copy.'
        }
    }
    if (Test-Path -LiteralPath (Join-Path $data $marker)) {
        $existing = $true
        # Never overwrite an old profile. Pin ownership and startup policy.
        foreach ($entry in $files.GetEnumerator()) {
            $file = [IO.FileInfo]::new((Join-Path $data $entry.Key))
            Assert-LabItem $file
            if ($entry.Key -eq 'settings.json') { Assert-LabSettings $file; continue }
            if ($file.Length -ne $entry.Value.Length -or
                [Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes($file.FullName)) -cne $entry.Value) {
                throw 'The lab profile changed or belongs to another user. Extract a fresh copy.'
            }
        }
    } elseif (Get-ChildItem -LiteralPath $data -Force | Where-Object { $_.Name -ne 'multipath' }) {
        throw 'Unrecognized lab-data directory. Leave it intact and extract a fresh copy.'
    }
    if (Test-Path -LiteralPath $pairing) {
        Assert-LabItem ([IO.DirectoryInfo]::new($pairing))
        Assert-LabPlan $pairing
    }
}
if ($CheckOnly) { Write-Output 'Lab preflight passed. No files written or programs started.'; return }

if (-not $existing) {
    [void][IO.Directory]::CreateDirectory($data)
    foreach ($entry in $files.GetEnumerator()) { New-LabFile (Join-Path $data $entry.Key) $entry.Value }
}
[void][IO.Directory]::CreateDirectory($profileDir)
[void][IO.Directory]::CreateDirectory($pairing)

$start = [Diagnostics.ProcessStartInfo]::new()
$start.FileName = Join-Path $bin 'hypomux.exe'
$start.WorkingDirectory = $bin
$start.UseShellExecute = $false
$start.CreateNoWindow = $true
# Child only. The legacy config and blocked domains use USERPROFILE.
$start.EnvironmentVariables['USERPROFILE'] = $profileDir
$start.EnvironmentVariables['HYPOMUX_DATA_DIR'] = $data
foreach ($key in 'HYPOMUX_ENGINE_PATH', 'WEBVIEW2_USER_DATA_FOLDER', 'WEBVIEW2_BROWSER_EXECUTABLE_FOLDER',
                 'WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS', 'WEBVIEW2_PIPE_FOR_SCRIPT_DEBUGGER', '__COMPAT_LAYER') {
    $start.EnvironmentVariables.Remove($key)
}
Assert-LabIdle
Write-Output 'Use Routing Rules > Process, Domain or IP, or Toolbox > Multipath lab. Starting TUN affects system routing.'
$agent = [Diagnostics.Process]::Start($start)
try {
    if ($agent.WaitForExit(750) -and $agent.ExitCode -ne 0) { throw 'Lab Agent exited during startup.' }
} finally { $agent.Dispose() }
