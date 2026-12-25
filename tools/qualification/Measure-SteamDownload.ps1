# Read-only Steam download samples. No network access, config changes or raw IDs.
[CmdletBinding()]
param(
    [string]$LogPath,
    [ValidateRange(1, 10000)][int]$Last = 20
)
$ErrorActionPreference = 'Stop'
if (-not $LogPath) {
    $steam = (Get-ItemProperty -LiteralPath 'HKCU:\Software\Valve\Steam' -Name SteamPath).SteamPath
    $LogPath = Join-Path $steam 'logs\content_log.txt'
}

# Aliases are stable only within this report. CellID is the source list's cell,
# not a reliable name for the UI region or proof of a manual settings change.
$tasks = @{}
$cells = @{}
$active = @{}
$interfaces = @{}
$peers = @{}
$seen = @{}
$run = 0
$cell = $sources = $null
$cacheAt = $listAt = $previous = [datetime]::MinValue
$culture = [Globalization.CultureInfo]::InvariantCulture
$reader = [IO.StreamReader]::new([IO.File]::Open(
    (Resolve-Path -LiteralPath $LogPath).ProviderPath, [IO.FileMode]::Open,
    [IO.FileAccess]::Read, ([IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete)))
$samples = [Collections.Generic.Queue[object]]::new()
try {
    while ($null -ne ($line = $reader.ReadLine())) {
        if ($line -notmatch '^\[(\d{4}-\d\d-\d\d \d\d:\d\d:\d\d)\]\s+(.+)$') { continue }
        $msg = $Matches[2]
        $at = [datetime]::MinValue
        if (![datetime]::TryParseExact($Matches[1], 'yyyy-MM-dd HH:mm:ss', $culture, [Globalization.DateTimeStyles]::None, [ref]$at)) { continue }
        if ($at -lt $previous -or ($at - $previous).TotalMinutes -gt 10) {
            $active.Clear()
            $interfaces.Clear()
            $seen.Clear()
            $cacheAt = $listAt = [datetime]::MinValue
        }
        $previous = $at
        if ($msg -match '^Got (\d+) download sources .*?\(CellID (\d+) /') {
            $sources = [int]$Matches[1]
            $id = $Matches[2]
            if (!$cells.ContainsKey($id)) { $cells[$id] = 'C' + ($cells.Count + 1) }
            $cell = $cells[$id]
            $listAt = $at
            $interfaces.Clear()
            $seen.Clear()
        } elseif ($msg -match "^Created download interface of type '(CDN|SteamCache)'") {
            $interfaces[$Matches[1]] = $true
        } elseif ($msg -match '^HTTPS? \((?:CDN|SteamCache),\s*\d+\) - \S+ \((\[[a-f0-9.:]+\]|[0-9.]+):\d+ / ' -and $msg -notmatch 'Closing connection') {
            # These are the peers visible to Steam, possibly a local proxy.
            $address = $null
            if (![Net.IPAddress]::TryParse($Matches[1].Trim('[]'), [ref]$address)) { continue }
            if ($address.IsIPv4MappedToIPv6) { $address = $address.MapToIPv4() }
            $ip = $address.ToString()
            $octets = $address.GetAddressBytes()
            if ([Net.IPAddress]::IsLoopback($address)) {
                $seen['Loopback'] = $true
            } elseif ($ip -match '^198\.(18|19)\.' -or ($ip.StartsWith('fc00:') -and $octets[2] -lt 64)) {
                $seen['FakeRange'] = $true
            } else {
                if (!$peers.ContainsKey($ip)) { $peers[$ip] = 'P' + ($peers.Count + 1) }
                $seen[$peers[$ip]] = $true
            }
        } elseif ($msg -match '^Enabling local content cache ') {
            $cacheAt = $at
        } elseif ($msg -match '^AppID (\d+) (\w+) update changed\s*:\s*(.*)') {
            $id = $Matches[1] + '/' + $Matches[2]
            $state = $Matches[3]
            if ($state -match '\bDownloading\b' -and $state -notmatch '\b(Stopping|Verifying|Committing)\b') {
                if (!$tasks.ContainsKey($id)) { $tasks[$id] = 'T' + ($tasks.Count + 1) }
                if (!$active.ContainsKey($id)) {
                    $run++
                    $active[$id] = $run
                }
            } else {
                $active.Remove($id)
            }
        } elseif ($active.Count -eq 1 -and $msg -match '^Current download rate: ([0-9]+(?:\.[0-9]+)?) Mbps\b') {
            # The rate belongs to the whole client. Never attribute it if
            # the log shows several simultaneous tasks or no active download.
            $speed = [double]::Parse($Matches[1], $culture)
            $id = @($active.Keys)[0]
            $recentList = ($at - $listAt).TotalMinutes -le 10
            $types = $reportedPeers = ''
            if ($recentList) {
                $types = ($interfaces.Keys | Sort-Object) -join '+'
                $reportedPeers = ($seen.Keys | Sort-Object) -join ','
            }
            $samples.Enqueue([pscustomobject]@{
                Time = $at.ToString('yyyy-MM-dd HH:mm:ss')
                Task = $tasks[$id]
                Run = $active[$id]
                Cell = if ($recentList) { $cell } else { '?' }
                Sources = if ($recentList) { $sources } else { $null }
                Interfaces = $types
                LogPeers = $reportedPeers
                LanEvent = ($at - $cacheAt).TotalSeconds -le 60
                Mbps = [math]::Round($speed, 2)
                MBperSec = [math]::Round($speed / 8, 2)
            })
            if ($samples.Count -gt $Last) { $null = $samples.Dequeue() }
        }
    }
} finally {
    $reader.Dispose()
}
$samples.ToArray()
