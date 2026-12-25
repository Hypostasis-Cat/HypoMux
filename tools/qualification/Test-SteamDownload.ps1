# Synthetic log. Exercise filtering, privacy and source changes without Steam.
$ErrorActionPreference = 'Stop'
$scriptPath = Join-Path $PSScriptRoot 'Measure-SteamDownload.ps1'
$fixture = [IO.Path]::GetTempFileName()
try {
    @'
[2026-02-12 03:00:00] Got 31 download sources and 0 caching proxies via test (CellID 99881 / Launcher 1)
[2026-02-12 03:00:00] Created download interface of type 'SteamCache' (1) to host example.test
[2026-02-12 03:00:00] HTTP (SteamCache,1) - example.test ([fc00:3333::1]:80 / [fc00:3333::1]:80, host: example.test) request
[2026-02-12 03:00:00] Enabling local content cache at test
[2026-02-12 03:00:02] AppID 123456 App update changed : Running Update,Downloading,Staging,
[2026-02-12 03:00:59] Current download rate: 80.000 Mbps
[2026-02-12 03:01:50] AppID 123456 App update changed : Running Update,Stopping,Downloading,
[2026-02-12 03:01:57] Current download rate: 4.0 Mbps
[2026-02-12 03:02:03] Got 3 download sources and 0 caching proxies via test (CellID 99882 / Launcher 1)
[2026-02-12 03:02:04] HTTP (CDN,2) - example.test (192.0.2.2:80 / 192.0.2.2:80, host: example.test) request
[2026-02-12 03:02:06] AppID 123456 App update changed : Running Update,Downloading,
[2026-02-12 03:03:04] Current download rate: 100.00 Mbps
[2026-02-12 03:03:05] AppID 654321 Workshop update changed : Running Update,Downloading,
[2026-02-12 03:03:07] Current download rate: 20.00 Mbps
[2026-02-12 03:03:09] AppID 654321 Workshop update changed : Running Update,Verifying Staged,
[2026-02-12 03:03:10] HTTP (CDN,3) - example.test (127.0.0.1:80 / 127.0.0.1:80, host: example.test) request
[2026-02-12 03:03:50] Current download rate: 0.00 Mbps
[2026-02-12 03:03:52] AppID 123456 App update changed : Running Update,Committing,
[2026-02-12 03:03:55] Current download rate: 1.000 Mbps
[2026-02-12 03:99:01] Current download rate: 3.00 Mbps
'@ | Set-Content -LiteralPath $fixture -Encoding UTF8
    $rows = @(& $scriptPath -LogPath $fixture)
    if ($rows.Count -ne 3 -or $rows[0].MBperSec -ne 10 -or $rows[1].Mbps -ne 100 -or $rows[2].Mbps -ne 0) { throw 'Sample filtering or conversion failed' }
    if ($rows[0].Task -ne $rows[1].Task -or $rows[0].Run -eq $rows[1].Run -or $rows[0].Cell -eq $rows[1].Cell) { throw 'Run or cell attribution failed' }
    if (!$rows[0].LanEvent -or $rows[1].LanEvent -or $rows[0].LogPeers -ne 'FakeRange' -or $rows[1].LogPeers -ne 'P1' -or $rows[2].LogPeers -ne 'Loopback,P1') { throw 'DNS and peer classification failed' }
    if (($rows | ConvertTo-Json) -match 'example\.test|99881|123456|192\.0\.2\.2') { throw 'Raw identifiers in report' }
    if (@(& $scriptPath -LogPath $fixture -Last 1).Count -ne 1) { throw 'Sample limit failed' }
    'Steam download log checks passed.'
} finally {
    [IO.File]::Delete($fixture)
}
