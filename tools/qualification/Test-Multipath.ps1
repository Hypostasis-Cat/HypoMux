#Requires -Version 7.0
<#
.SYNOPSIS
Runs repeatable, local-only HypoMux single-flow acceptance experiments.
No remote node address, service credentials or adapter access is required.
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [ValidateSet('Symmetric', 'Unpaced', 'Duplex', 'Asymmetric', 'Continuity', 'Impairments', 'NodeCaps')]
    [string]$Suite,
    [ValidateRange(1, 20)]
    [int]$Rounds = 5,
    # Fast Asymmetric or NodeCaps diagnostics, not full acceptance.
    [switch]$ShortWindow,
    [string]$ReportPath,
    [string]$Benchmark
)
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false
if ($ShortWindow -and $Suite -notin 'Asymmetric','NodeCaps') { throw 'ShortWindow only applies to Asymmetric and NodeCaps.' }
$root = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../..')).Path
$destination = Join-Path $root '.cache/multipath'
[void](New-Item -ItemType Directory -Path $destination -Force)
if (-not $Benchmark) {
    $name = if ($IsWindows) { 'hypomux-mpbench.exe' } else { 'hypomux-mpbench' }
    $Benchmark = Join-Path $destination $name
    & go -C (Join-Path $root 'engine') build -trimpath -mod=readonly -o $Benchmark ./cmd/hypomux-mpbench
    if ($LASTEXITCODE -ne 0) { throw 'Could not build mpbench.' }
}
$Benchmark = (Resolve-Path -LiteralPath $Benchmark).Path
if (-not $ReportPath) {
    $ReportPath = Join-Path $destination "$Suite-$(Get-Date -Format yyyyMMdd-HHmmss-fff).jsonl"
}
$ReportPath = [IO.Path]::GetFullPath($ReportPath, $PWD.Path)
$stream = [IO.File]::Open($ReportPath, 'CreateNew', 'Write', 'Read')
$writer = [IO.StreamWriter]::new($stream, [Text.UTF8Encoding]::new($false))
$writer.AutoFlush = $true
Write-Host "Writing $ReportPath"

function Invoke-MultipathTransfer {
    param([string]$Label, [int]$Round, [string[]]$Parameters)
    $line = & $Benchmark self @Parameters
    if ($LASTEXITCODE -ne 0) { throw "Failed $Label round $Round" }
    $r = $line | ConvertFrom-Json
    $record = [ordered]@{
        suite = $Suite
        group = $Label
        round = $Round
        parameters = $Parameters
        result = $r
    }
    $writer.WriteLine(($record | ConvertTo-Json -Compress -Depth 12))
    if ($r.accept_sequence -ne 1 -or -not $r.transport.flow) { throw 'Missing single-flow evidence.' }
    $m = if ($r.upload) { $r.upload } else { $r.download }
    Write-Host ('{0} #{1}  {2:N3} Mbps  max gap {3:N1} ms' -f $Label, $Round, $m.mbps, $m.max_gap_ms)
    if ($r.upload -and $r.download) {
        Write-Host ('           download {0:N3} Mbps  max gap {1:N1} ms' -f $r.download.mbps, $r.download.max_gap_ms)
    }
    return $r
}

try {
    switch ($Suite) {
        { $_ -in 'Symmetric', 'Unpaced' } {
            $pace = if ($Suite -eq 'Symmetric') { 92 } else { 0 }
            $summaries = [System.Collections.Generic.List[object]]::new()
            & $Benchmark matrix -rounds $Rounds -warmup 5s -measure 30s -kbps 20000 -rtt 30ms -payload-percent $pace | ForEach-Object {
                $writer.WriteLine($_)
                $r = $_ | ConvertFrom-Json
                if ($r.group) { Write-Host $r.direction $r.round $r.group } else { $summaries.Add($r); Write-Host $_ }
            }
            if ($LASTEXITCODE -ne 0 -or $summaries.Count -ne 2) { throw 'Symmetric matrix failed.' }
            if ($Rounds -ge 5 -and $pace -eq 92 -and $summaries.Where({ -not $_.performance_gate }).Count) {
                throw 'Standard symmetric performance gate failed. See JSONL for details.'
            }
        }
        'Duplex' {
            foreach ($round in 1..$Rounds) {
                $order = if ($round % 2) { 'A','B','AB' } else { 'AB','B','A' }
                foreach ($label in $order) {
                    $count = if ($label -eq 'AB') { 2 } else { 1 }
                    $bytes = [string](90000000 * $count)
                    $p = @('-paths',"$count",'-kbps','20000','-rtt','30ms','-scheduler','balanced',
                           '-up',$bytes,'-down',$bytes,'-warmup','5s','-measure','30s','-timeout','150s')
                    $r = Invoke-MultipathTransfer $label $round $p
                    if ($r.upload.bytes -ne $bytes -or $r.download.bytes -ne $bytes -or $r.transport.paths.Count -ne $count) {
                        throw 'Missing simultaneous transfer data.'
                    }
                }
            }
        }
        'Asymmetric' {
            $bytes = if ($ShortWindow) { '125000000' } else { '850000000' }
            $timing = if ($ShortWindow) {
                '-warmup','2s','-measure','7s','-timeout','90s'
            } else {
                '-warmup','5s','-measure','60s','-timeout','240s'
            }
            # Reverse the order and the slow path's slot. The baseline is
            # always the faster of the two authorized synthetic paths.
            foreach ($round in 1..$Rounds) {
                $order = if ($round % 2) { 'fast','balanced','eta' } else { 'eta','balanced','fast' }
                foreach ($direction in 'up','down') {
                    $payload = if ($direction -eq 'up') { '-up',$bytes,'-down','0' } else { '-up','0','-down',$bytes }
                    foreach ($mode in $order) {
                        $paths = if ($mode -eq 'fast') {
                            '-paths','1','-kbps','80000','-rtt','40ms','-scheduler','balanced'
                        } elseif ($direction -eq 'up') {
                            '-paths','2','-kbps','80000,20000','-rtt','40ms,180ms','-scheduler',$mode
                        } else {
                            '-paths','2','-kbps','20000,80000','-rtt','180ms,40ms','-scheduler',$mode
                        }
                        $parameters = $payload + $paths + $timing
                        $null = Invoke-MultipathTransfer "$direction-$mode" $round $parameters
                    }
                }
            }
        }
        'Continuity' {
            if (-not $PSBoundParameters.ContainsKey('Rounds')) { $Rounds = 10 }
            $common = @('-paths','2','-kbps','2000','-rtt','30ms','-input-kbps','1000','-after','2s','-chunk','4096','-timeout','40s')
            foreach ($round in 1..$Rounds) {
                foreach ($cut in 1,2) {
                    $parameters = $common + @('-up','2250000','-cut',"$cut",'-outage','10s')
                    $r = Invoke-MultipathTransfer "cut-$cut" $round $parameters
                    if ($r.transport.paths[$cut-1].generation -lt 2) { throw 'Path did not rejoin.' }
                    if ($r.upload.max_gap_ms -ge 2000) { throw 'Single-path outage exceeded the continuity target.' }
                }
            }
            $r = Invoke-MultipathTransfer 'all-short' 1 ($common + @('-up','1450000','-cut','1,2','-outage','3s'))
            if ($r.transport.paths[0].generation -lt 2 -or $r.transport.paths[1].generation -lt 2) {
                throw 'Failed to recover both paths.'
            }

            # This case must terminate with a reset. Keep ephemeral endpoint
            # addresses and OS-specific error strings out of the report.
            $p = $common + @('-up','2250000','-cut','1,2','-outage','10s')
            $clock = [Diagnostics.Stopwatch]::StartNew()
            $message = (& $Benchmark self @p 2>&1 | Out-String)
            $exit = $LASTEXITCODE
            $clock.Stop()
            if ($exit -ne 1 -or $message -notmatch 'all authorized paths unavailable beyond grace period' -or $clock.Elapsed.TotalSeconds -lt 10) {
                throw 'Long simultaneous outage did not fail explicitly after the grace period.'
            }
            $failure = [ordered]@{
                suite = $Suite
                group = 'all-long'
                round = 1
                parameters = $p
                expected_failure = 'grace_expired'
                exit_code = $exit
                elapsed_seconds = $clock.Elapsed.TotalSeconds
            }
            $writer.WriteLine(($failure | ConvertTo-Json -Depth 5 -Compress))
            Write-Host 'Long simultaneous outage reset the stream as expected.'
        }
        'Impairments' {
            if (-not $PSBoundParameters.ContainsKey('Rounds')) { $Rounds = 1 }
            foreach ($round in 1..$Rounds) {
                $common = @('-scheduler','eta','-paths','2','-chunk','4096','-timeout','60s','-seed',"$round")
                foreach ($direction in 'up','down') {
                    $transfer = if ($direction -eq 'up') {
                        '-input-kbps','1000','-up','1500000'
                    } else {
                        '-node-up-kbps','1000','-up','0','-down','1500000'
                    }
                    foreach ($loss in 'up','down') {
                        $p = $common + $transfer + @('-kbps','2500','-rtt','30ms','-cut','1','-cut-direction',$loss,'-after','2s','-outage','4s')
                        $r = Invoke-MultipathTransfer "$direction-cut-$loss" $round $p
                        $d = $r.impairments[0]
                        if (($loss -eq 'up' -and ($d.cut_up -le 0 -or $d.cut_down -ne 0)) -or
                            ($loss -eq 'down' -and ($d.cut_down -le 0 -or $d.cut_up -ne 0))) {
                            throw 'One-way cut did not isolate the requested direction.'
                        }
                        if ($r.transport.paths[0].generation -lt 2) { throw 'One-way cut did not recover.' }
                    }
                    foreach ($ppm in '5000','20000') {
                        $timing = if ($ppm -eq '5000') { '5ms,40ms' } else { '180ms,300ms' }
                        $payload = if ($direction -eq 'up') { '-up','2500000' } else { '-up','0','-down','2500000' }
                        $p = $common + $payload + @('-kbps','5000','-rtt',$timing,'-jitter','3ms','-loss-ppm',"0,$ppm")
                        $r = Invoke-MultipathTransfer "$direction-loss-$ppm" $round $p
                        if ($r.impairments[1].random -lt 1) { throw 'Random loss was not exercised.' }
                    }
                }
                $p = $common + @('-up','5000000','-kbps','3000','-rtt','30ms','-cut','1','-throttle-kbps','256','-after','1s','-outage','3s')
                $r = Invoke-MultipathTransfer 'capacity-drop' $round $p
                if ($r.impairments[0].throttled -lt 1) { throw 'Temporary capacity drop did not apply.' }
            }
        }
        'NodeCaps' {
            $timing = if ($ShortWindow) { '-warmup','1s','-measure','6s' } else { '-warmup','5s','-measure','30s' }
            foreach ($round in 1..$Rounds) {
                $order = if ($round % 2) { 1,2 } else { 2,1 }
                foreach ($profile in 'egress5','egress100','shared30') {
                    $cap = @{ egress5 = 5; egress100 = 100; shared30 = 30 }[$profile]
                    $line = @{ egress5 = 20; egress100 = 80; shared30 = 40 }[$profile]
                    $bytes = if ($ShortWindow) { $cap * 1000000 } else { $cap * 5000000 }
                    $caps = @('-kbps', [string]($line * 1000), '-node-up-kbps', [string]($cap * 1000), '-down', "$bytes")
                    if ($profile -eq 'egress100') { $caps += @('-node-down-kbps','1000000') }
                    foreach ($paths in $order) {
                        $parameters = $caps + @('-paths',"$paths",'-rtt','30ms','-scheduler','eta','-up','0','-timeout','150s') + $timing
                        $r = Invoke-MultipathTransfer "$profile-$paths" $round $parameters
                        if ($r.download.mbps -gt $cap * 1.02) { throw 'Shared node cap exceeded.' }
                    }
                }
            }
        }
    }
} finally {
    $writer.Dispose()
}
