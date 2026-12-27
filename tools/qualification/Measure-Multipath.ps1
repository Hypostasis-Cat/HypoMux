#Requires -Version 7.0
<#
.SYNOPSIS
Checks a Test-Multipath JSONL file and computes per-group and paired results.
.DESCRIPTION
A hash is produced and compared inside the transfer. This offline reader
checks the receipt format, counters, unique IDs and matched trial groups.
It cannot independently reconstruct the original application payload.
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory, Position = 0)]
    [string]$InputPath,
    # Require both endpoint records, full groups and both online summaries.
    [switch]$Strict,
    [ValidateRange(1, 20)]
    [int]$ExpectedRounds,
    [switch]$Json
)
$ErrorActionPreference = 'Stop'

function Get-SampleMedian {
    param([double[]]$Values)
    $v = @($Values | Sort-Object)
    if ($v.Count -eq 0) { throw 'Missing samples.' }
    $i = [int][math]::Floor($v.Count / 2)
    if ($v.Count % 2) { return $v[$i] }
    return ($v[$i - 1] + $v[$i]) / 2
}

function Assert-NaturalCounters {
    param($Record, [string[]]$Fields)
    foreach ($field in $Fields) {
        if ($Record.$field -isnot [long] -or $Record.$field -lt 0) {
            throw "Missing or invalid counter $field"
        }
    }
}

$rows = [System.Collections.Generic.List[object]]::new()
$ids = [System.Collections.Generic.HashSet[string]]::new()
$keys = [System.Collections.Generic.HashSet[string]]::new()
$suite = ''
$expectedReset = $false
$standard = @{ up = $true; down = $true }
$summaries = @{}
$peers = 0
# The largest suite contains 180 small records. Dispose the file handle
# before validating so a rejected line cannot leave the report locked.
foreach ($line in [IO.File]::ReadAllLines((Resolve-Path -LiteralPath $InputPath).Path)) {
    if (-not $line.Trim()) { continue }
    $entry = $line | ConvertFrom-Json
    if (-not $entry.group -and $entry.rounds) {
        if ($entry.direction -cnotin 'up','down' -or $summaries.ContainsKey($entry.direction) -or $entry.result -or $entry.transport) {
            throw 'Unexpected or duplicate matrix summary.'
        }
        $summaries[$entry.direction] = $entry
        continue
    }
    if ($entry.group -eq 'all-long') {
        if ($entry.expected_failure -ne 'grace_expired' -or $entry.exit_code -ne 1 -or
            $entry.elapsed_seconds -lt 10 -or $entry.round -ne 1 -or $expectedReset -or $entry.suite -ne 'Continuity') {
            throw 'Invalid or duplicate grace expiry record.'
        }
        $expectedReset = $true
        continue
    }
    if ($entry.result) {
        $r = $entry.result
        $group = $entry.group
        $profile = $entry.suite
        if ($profile -cnotin 'Duplex','Asymmetric','Continuity','Impairments','NodeCaps') { throw 'Unknown wrapped suite.' }
    } elseif ($entry.group -cin 'A','B','AB' -and $entry.direction -cin 'up','down') {
        $r = $entry
        $group = "$($entry.direction)-$($entry.group)"
        $profile = if ($entry.path_payload_kbps -eq 0) { 'Unpaced' } else { 'Symmetric' }
        if ($entry.path_kbps -ne 20000 -or $entry.path_payload_kbps -ne 18400 -or $entry.rtt_ms -ne 30 -or
            $entry.warmup_s -lt 5 -or $entry.measure_s -lt 30) {
            $standard[$entry.direction] = $false
        }
        $expectedPaths = if ($entry.group -eq 'AB') { 2 } else { 1 }
        if ($r.transport.paths.Count -ne $expectedPaths -or $entry.emulated_drops.Count -ne $expectedPaths -or
            ($entry.direction -eq 'up') -ne [bool]$r.upload -or ($entry.direction -eq 'down') -ne [bool]$r.download -or
            $entry.measure_s -ne ($r.upload.seconds ?? $r.download.seconds)) {
            throw "Wrong path count, direction or timing in $group"
        }
    } else { throw 'Unrecognized test report.' }
    if (-not $suite) { $suite = $profile }
    if ($profile -ne $suite -or -not $group -or $entry.round -isnot [long] -or $entry.round -lt 1 -or $entry.round -gt 20 -or -not $keys.Add("$group/$($entry.round)")) {
        throw 'Mixed suites, duplicate sample or invalid round.'
    }
    $s = $r.transport
    if ($r.accept_sequence -ne 1 -or $r.test -notmatch '^[a-f0-9]{32}$' -or $s.flow -notmatch '^[a-f0-9]{16}$' -or
        -not $ids.Add($r.test) -or -not $ids.Add($s.flow)) { throw "Invalid single-flow receipt in $group" }
    if (-not ($r.upload -or $r.download) -or
        ($suite -eq 'Duplex') -ne [bool]($r.upload -and $r.download)) { throw 'Wrong number of measured directions.' }
    if ($suite -eq 'Duplex') {
        $expectedPaths = if ($entry.group -eq 'AB') { 2 } else { 1 }
        if ($entry.group -notin 'A','B','AB' -or $s.paths.Count -ne $expectedPaths) { throw 'Invalid duplex trial.' }
    }
    if ($group -match '^(up|down)-' -and (($Matches[1] -eq 'up') -ne [bool]$r.upload)) {
        throw "Mislabeled direction in $group"
    }
    if ($suite -eq 'Asymmetric') {
        if ($group -cnotmatch '^(up|down)-(fast|balanced|eta)$' -or $s.paths.Count -ne (1 + [int]($group -notlike '*-fast'))) {
            throw 'Invalid asymmetric trial.'
        }
    }
    if ($suite -eq 'NodeCaps') {
        if ($group -cnotmatch '^(egress5|egress100|shared30)-([12])$' -or $s.paths.Count -ne [int]$Matches[2] -or
            -not $r.download -or $r.download.mbps -gt 1.02 * @{egress5 = 5; egress100 = 100; shared30 = 30}[$Matches[1]]) {
            throw 'Incorrect shared-node trial or budget exceeded.'
        }
    }
    if ($suite -eq 'Continuity') {
        if ($s.paths.Count -ne 2 -or -not $r.upload) { throw 'Invalid continuity trial.' }
        if ($group -eq 'all-short') {
            if ($entry.round -ne 1 -or ($s.paths.generation | Measure-Object -Minimum).Minimum -lt 2) {
                throw 'Both paths must have rejoined.'
            }
        } elseif ($group -cnotmatch '^cut-([12])$' -or $s.paths[[int]$Matches[1]-1].generation -lt 2 -or $r.upload.max_gap_ms -ge 2000) {
            throw 'Single path outage did not recover within the limit.'
        }
    }
    if ($suite -eq 'Impairments') {
        $d = $r.impairments[0]
        if ($s.paths.Count -ne 2 -or $r.impairments.Count -ne 2) { throw 'Missing impairment data.' }
        if ($group -cmatch '^(up|down)-cut-(up|down)$') {
            if ($s.paths[0].generation -lt 2 -or ($Matches[2] -eq 'up') -ne ($d.cut_up -gt 0) -or
                ($Matches[2] -eq 'down') -ne ($d.cut_down -gt 0)) { throw 'One-way impairment or recovery missing.' }
        } elseif ($group -cmatch '^(up|down)-loss-(5000|20000)$') {
            if ($r.impairments[1].random -lt 1) { throw 'Expected injected losses.' }
        } elseif ($group -ne 'capacity-drop' -or $d.throttled -lt 1) { throw 'Expected a capacity drop.' }
    }
    # The single TCP stream includes the fixed HMB1 request and receipt.
    if ($s.committed_out -ne (52 + [long]$r.upload.bytes) -or $s.committed_in -ne (112 + [long]$r.download.bytes) -or
        $s.committed_out -ne ($s.paths.delivered | Measure-Object -Sum).Sum -or
        $s.committed_in -ne ($s.paths.received | Measure-Object -Sum).Sum -or
        $s.paths.Count -lt 1 -or $s.paths.Count -gt 4 -or $s.retained_peak -gt 4MB -or $s.reorder_peak -gt 4MB) {
        throw "Transport accounting failed in $group"
    }
    $peer = $r.relay_transport
    if ($peer) { $peers++ } elseif ($Strict) { throw "Missing relay counters in $group" }
    if ($peer -and ($peer.flow -ne $s.flow -or $peer.committed_out -ne $s.committed_in -or
        $peer.committed_in -ne $s.committed_out -or $peer.paths.Count -ne $s.paths.Count -or
        $peer.retained_peak -gt 4MB -or $peer.reorder_peak -gt 4MB)) { throw "Peer mismatch in $group" }
    if ($Strict) {
        foreach ($end in $s, $peer) {
            Assert-NaturalCounters $end @('committed_in','committed_out','retained_peak','reorder_peak','duplicate_in')
            foreach ($path in $end.paths) {
                Assert-NaturalCounters $path @('generation','assigned','delivered','received','repair_sent','repair_received','drops','quic_lost_packets')
                if ($path.generation -lt 1 -or $path.assigned -lt [math]::Max($path.delivered, $path.repair_sent)) {
                    throw 'Invalid path counters.'
                }
            }
        }
        if ($r.emulated_drops.Count -ne $s.paths.Count -or $r.emulated_drops.Where({ $_ -isnot [long] -or $_ -lt 0 }).Count) {
            throw 'Invalid emulator accounting.'
        }
        if ($entry.result) {
            if ($entry.parameters.Count % 2) { throw 'Incomplete trial parameters.' }
            $opts = @{}
            for ($i = 0; $i -lt $entry.parameters.Count; $i += 2) {
                $key = $entry.parameters[$i]
                if ($key -notmatch '^-[a-z0-9-]+$' -or $opts.ContainsKey($key)) { throw 'Invalid trial parameter.' }
                $opts[$key] = $entry.parameters[$i+1]
            }
            if ([int]$opts['-paths'] -ne $s.paths.Count -or [long]$opts['-up'] -ne [long]$r.upload.bytes -or
                [long]$opts['-down'] -ne [long]$r.download.bytes) { throw 'Parameters and measured payload disagree.' }
        }
    }
    foreach ($side in 'up','down') {
        $m = if ($side -eq 'up') { $r.upload } else { $r.download }
        if (-not $m) { continue }
        if ($Strict) {
            Assert-NaturalCounters $m @('bytes', 'measured_bytes')
            if ($entry.result -and $opts['-measure'] -and $opts['-measure'] -ne "$($m.seconds)s") {
                throw 'Measured interval differs from the request.'
            }
        }
        if (-not [double]::IsFinite($m.mbps) -or -not [double]::IsFinite($m.seconds) -or
            $null -eq $m.max_gap_ms -or $m.max_gap_ms -lt 0 -or -not [double]::IsFinite($m.max_gap_ms) -or
            $m.sha256 -notmatch '^[a-f0-9]{64}$' -or $m.measured_bytes -le 0 -or $m.measured_bytes -gt $m.bytes -or
            $m.seconds -le 0 -or $m.mbps -le 0 -or [math]::Abs($m.measured_bytes * 8.0 / $m.seconds / 1e6 - $m.mbps) -gt 0.000001) {
            throw "Invalid measurement in $group"
        }
        $label = if ($suite -eq 'Duplex') { "$side-$group" } else { $group }
        $minShare = 1.0
        for ($i = 0; $i -lt $s.paths.Count; $i++) {
            $p = $s.paths[$i]
            if ($p.generation -lt 1 -or $p.received -lt 0 -or $p.delivered -lt 0 -or $p.assigned -lt $p.delivered -or $p.assigned -lt $p.repair_sent -or
                ($peer -and ($peer.paths[$i].received -ne $p.delivered -or $peer.paths[$i].delivered -ne $p.received))) {
                throw "Path attribution mismatch in $group"
            }
            $fraction = if ($side -eq 'up') { $p.delivered / $s.committed_out } else { $p.received / $s.committed_in }
            $minShare = [math]::Min($minShare, $fraction)
        }
        $peak = if ($side -eq 'down') { $s.reorder_peak } elseif ($peer) { $peer.reorder_peak } else { $null }
        $rows.Add([pscustomobject]@{
            group = $label
            round = [int]$entry.round
            mbps = [double]$m.mbps
            max_gap_ms = $m.max_gap_ms
            min_share = $minShare
            reorder_peak = $peak
            dropped = ($r.emulated_drops | Measure-Object -Sum).Sum
        })
    }
}
if (-not $rows.Count -or ($expectedReset -and $suite -ne 'Continuity')) { throw 'Invalid or empty report.' }

if ($summaries.Count -and $suite -notin 'Symmetric','Unpaced') { throw 'Unexpected summary.' }
if ($Strict -or $ExpectedRounds) {
    $expected = switch ($suite) {
        { $_ -in 'Symmetric','Unpaced' } {
            if ($summaries.Count -ne 2) { throw 'Missing matrix summary.' }
            'up-A','up-B','up-AB','down-A','down-B','down-AB'
        }
        'Duplex' { 'up-A','up-B','up-AB','down-A','down-B','down-AB' }
        'Asymmetric' { 'up-fast','up-balanced','up-eta','down-fast','down-balanced','down-eta' }
        'Continuity' {
            if (-not $expectedReset -or -not $keys.Contains('all-short/1')) { throw 'Missing all-path test.' }
            'cut-1','cut-2'
        }
        'NodeCaps' { 'egress5-1','egress5-2','egress100-1','egress100-2','shared30-1','shared30-2' }
        'Impairments' {
            'up-cut-up','up-cut-down','up-loss-5000','up-loss-20000','capacity-drop',
            'down-cut-up','down-cut-down','down-loss-5000','down-loss-20000'
        }
    }
    $roundCount = ($rows.round | Measure-Object -Maximum).Maximum
    if (-not $ExpectedRounds) {
        $ExpectedRounds = switch ($suite) {
            'Continuity' { 10 }
            'Impairments' { 1 }
            default { 5 }
        }
    }
    if ($roundCount -ne $ExpectedRounds) { throw "Expected $ExpectedRounds rounds, found $roundCount." }
    foreach ($label in $expected) {
        $samples = @($rows | Where-Object group -CEQ $label)
        if ($samples.Count -ne $roundCount) { throw "Missing rounds in $label" }
    }
}

$groups = foreach ($g in ($rows | Group-Object group)) {
    $v = $g.Group
    [pscustomobject]@{
        group = $g.Name
        rounds = $g.Count
        median_mbps = [math]::Round((Get-SampleMedian $v.mbps), 4)
        min_mbps = [math]::Round(($v.mbps | Measure-Object -Minimum).Minimum, 4)
        max_mbps = [math]::Round(($v.mbps | Measure-Object -Maximum).Maximum, 4)
        max_gap_ms = [math]::Round(($v.max_gap_ms | Measure-Object -Maximum).Maximum, 2)
        min_share_pct = [math]::Round(($v.min_share | Measure-Object -Minimum).Minimum * 100, 3)
        reorder_peak_bytes = ($v.reorder_peak | Measure-Object -Maximum).Maximum
        dropped = ($v.dropped | Measure-Object -Sum).Sum
    }
}

$paired = if ($suite -in 'Symmetric','Unpaced','Duplex','Asymmetric') {
    foreach ($dir in 'up','down') {
        $v = @($rows | Where-Object group -Like "$dir-*")
        if (-not $v.Count -or $v.Count % 3) { throw "Missing paired trials in $dir" }
        $ratios = @()
        $efficiencies = @()
        $wins = 0
        $share = 1.0
        for ($n = 1; $n -le ($v.Count / 3); $n++) {
            $m = @{}
            foreach ($item in ($v | Where-Object round -eq $n)) {
                $m[$item.group.Substring($dir.Length + 1)] = $item.mbps
                $share = [math]::Min($share, $item.min_share)
            }
            if ($suite -eq 'Asymmetric') {
                if (-not ($m.fast -and $m.balanced -and $m.eta)) { throw 'Missing asymmetric trial.' }
                $ratio = $m.eta / $m.fast
            } else {
                if (-not ($m.A -and $m.B -and $m.AB)) { throw 'Missing symmetric trial.' }
                $ratio = $m.AB / [math]::Max($m.A, $m.B)
                $efficiencies += $m.AB / ($m.A + $m.B)
            }
            if ($ratio -gt 1) { $wins++ }
            $ratios += $ratio
        }
        $ratio = Get-SampleMedian $ratios
        $efficiency = if ($efficiencies.Count) { Get-SampleMedian $efficiencies } else { $null }
        $drops = ($v.dropped | Measure-Object -Sum).Sum
        $qualified = if ($suite -eq 'Symmetric' -and $standard[$dir] -and $ratios.Count -ge 5) {
            $drops -eq 0 -and $ratio -ge 1.5 -and $efficiency -ge 0.75 -and $share -ge 0.25 -and $wins * 5 -ge $ratios.Count * 4
        } else { $null }
        if ($summaries.ContainsKey($dir)) {
            $online = $summaries[$dir]
            if ($online.rounds -ne $ratios.Count -or $online.wins -ne $wins -or
                $online.performance_gate -ne [bool]$qualified -or $online.standard_profile -ne $standard[$dir] -or
                $online.emulated_drops_total -ne $drops -or [math]::Abs($online.minimum_path_share - $share) -gt 1e-8 -or
                [math]::Abs($online.median_paired_ratio - $ratio) -gt 1e-8 -or
                [math]::Abs($online.median_efficiency - $efficiency) -gt 1e-8) {
                throw "Inconsistent online summary in $dir"
            }
            foreach ($label in 'A','B','AB') {
                $field = $label.ToLowerInvariant() + '_median_mbps'
                $value = Get-SampleMedian ($v | Where-Object group -EQ "$dir-$label").mbps
                if ([math]::Abs($online.$field - $value) -gt 1e-8) { throw "Inconsistent $field in $dir" }
            }
        }
        [pscustomobject]@{
            direction = $dir
            rounds = $ratios.Count
            wins = $wins
            median_ratio = $ratio
            median_efficiency = $efficiency
            standard_gate = $qualified
        }
    }
}
$result = [pscustomobject]@{
    suite = $suite
    transfers = $keys.Count
    relay_cross_checks = $peers
    grace_expiry_verified = $expectedReset
    groups = @($groups)
    paired = @($paired)
}
if ($Json) { $result | ConvertTo-Json -Depth 5 -Compress } else {
    $result | Format-List suite, transfers, grace_expiry_verified
    $groups | Format-Table -AutoSize
    if ($paired) { $paired | Format-Table -AutoSize }
}
