# Keep opt-in acceptance source selection aligned with preferredIPv6Source.
# An adapter may briefly report DAD=Preferred for a prefix whose lifetimes
# went to zero on a Wi-Fi reconnect. Do not bind an expired address.
function Select-HypoMuxIPv6Source {
    param([Parameter(Mandatory = $true)]$Properties, [Net.IPAddress[]]$SkipAsSource = @())

    $hasGateway = @($Properties.GatewayAddresses | Where-Object {
        $_.Address.AddressFamily -eq 'InterNetworkV6' -and
        -not $_.Address.Equals([Net.IPAddress]::IPv6Any)
    }).Count -gt 0
    $expired = 0
    $pending = 0
    $noGateway = 0
    $excluded = 0
    $usable = foreach ($entry in $Properties.UnicastAddresses) {
        $ip = $entry.Address
        if ($ip.AddressFamily -ne 'InterNetworkV6' -or $ip.IsIPv6LinkLocal -or $ip.IsIPv6Multicast -or
            [Net.IPAddress]::IsLoopback($ip) -or $ip.Equals([Net.IPAddress]::IPv6Any) -or $ip.IsIPv4MappedToIPv6) {
            continue
        }
        if ($SkipAsSource -contains $ip) {
            $excluded++
            continue
        }
        if ($entry.AddressPreferredLifetime -le 0 -or $entry.AddressValidLifetime -le 0) {
            $expired++
            continue
        }
        if ($entry.DuplicateAddressDetectionState -ne 'Preferred') {
            $pending++
            continue
        }
        $private = ($ip.GetAddressBytes()[0] -band 0xfe) -eq 0xfc
        if ($private -and -not $hasGateway) {
            $noGateway++
            continue
        }
        $score = 0
        if ($private) { $score += 2 }
        if ($entry.SuffixOrigin -eq [Net.NetworkInformation.SuffixOrigin]::Random) { $score++ }
        [pscustomobject]@{ Score = $score; Address = $ip.ToString() }
    }
    $ordered = @($usable | Sort-Object Score, Address)
    $state = if ($ordered.Count) { 'ready' }
        elseif ($pending) { 'not_preferred' }
        elseif ($noGateway) { 'ula_without_gateway' }
        elseif ($expired) { 'expired' }
        elseif ($excluded) { 'skip_as_source' }
        else { 'no_source' }
    [pscustomobject]@{
        Source = if ($ordered.Count) { $ordered[0].Address } else { $null }
        Evidence = [ordered]@{
            state = $state
            usable = $ordered.Count
            expired = $expired
            skip_as_source = $excluded
            not_preferred = $pending
            ula_without_gateway = $noGateway
            has_ipv6_gateway = $hasGateway
        }
    }
}

# .NET's UnicastIPAddressInformation omits SkipAsSource. Cross-check the
# active Windows table only if the adapter has a candidate address.
function Get-HypoMuxIPv6Source {
    param([Parameter(Mandatory = $true)]$Properties)

    $selection = Select-HypoMuxIPv6Source -Properties $Properties
    if (-not $selection.Source -or [Environment]::OSVersion.Platform -ne 'Win32NT') {
        return $selection
    }
    $index = $Properties.GetIPv6Properties().Index
    $excluded = @(Get-NetIPAddress -AddressFamily IPv6 -PolicyStore ActiveStore -ErrorAction Stop |
        Where-Object { $_.InterfaceIndex -eq $index -and $_.SkipAsSource } |
        ForEach-Object { [Net.IPAddress]::Parse($_.IPAddress) })
    if (-not $excluded.Count) { return $selection }
    Select-HypoMuxIPv6Source -Properties $Properties -SkipAsSource $excluded
}
