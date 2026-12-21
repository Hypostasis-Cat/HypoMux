$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
. (Join-Path $PSScriptRoot 'ipv6-source.ps1')

function New-TestIPv6Entry {
    param([string]$Address, [int]$Preferred = 100, [int]$Valid = 200,
        [string]$State = 'Preferred', [string]$Origin = 'LinkLayerAddress')
    [pscustomobject]@{
        Address = [Net.IPAddress]::Parse($Address)
        AddressPreferredLifetime = $Preferred
        AddressValidLifetime = $Valid
        DuplicateAddressDetectionState = $State
        SuffixOrigin = [Net.NetworkInformation.SuffixOrigin]$Origin
    }
}

function Assert-SourceSelection {
    param([object[]]$Addresses, [string]$State, [string]$Expected = '', [switch]$Gateway,
        [Net.IPAddress[]]$SkipAsSource = @())
    $gateways = @()
    if ($Gateway) { $gateways += [pscustomobject]@{ Address = [Net.IPAddress]::Parse('fe80::1') } }
    $result = Select-HypoMuxIPv6Source -SkipAsSource $SkipAsSource -Properties ([pscustomobject]@{
        GatewayAddresses = $gateways
        UnicastAddresses = $Addresses
    })
    if ($result.Evidence.state -ne $State -or [string]$result.Source -ne $Expected) {
        throw "Unexpected selection: $($result | ConvertTo-Json -Compress)"
    }
    $result
}

$local = New-TestIPv6Entry 'fe80::1'
$private = New-TestIPv6Entry 'fd00::1'
$stable = New-TestIPv6Entry '2001:db8::ff'
$temporary = New-TestIPv6Entry '2001:db8::1' -Origin Random
$expired = New-TestIPv6Entry '2001:db8::2' -Preferred 0
$invalid = New-TestIPv6Entry '2001:db8::3' -Valid 0
$tentative = New-TestIPv6Entry '2001:db8::4' -State Tentative
$null = Assert-SourceSelection @() no_source
$null = Assert-SourceSelection @($local, (New-TestIPv6Entry '::'), (New-TestIPv6Entry '::1'), (New-TestIPv6Entry 'ff02::1'), (New-TestIPv6Entry '192.0.2.1')) no_source
$null = Assert-SourceSelection @($local, $private) ula_without_gateway
$null = Assert-SourceSelection @($private) ready 'fd00::1' -Gateway
$null = Assert-SourceSelection @($expired, $invalid, $local) expired
$null = Assert-SourceSelection @($tentative, $local) not_preferred
$null = Assert-SourceSelection @($temporary, $private) ready '2001:db8::1' -Gateway
$result = Assert-SourceSelection @($temporary, $invalid, $expired, $stable, $private, $tentative) ready '2001:db8::ff'
if ($result.Evidence.expired -ne 2 -or $result.Evidence.usable -ne 2 -or
    $result.Evidence.not_preferred -ne 1 -or $result.Evidence.ula_without_gateway -ne 1) {
    throw 'Source counts do not match the test fixture.'
}
$result = Assert-SourceSelection @($stable) skip_as_source -SkipAsSource $stable.Address
if ($result.Evidence.skip_as_source -ne 1) { throw 'SkipAsSource restriction was not recorded.' }
$null = Assert-SourceSelection @($stable, $temporary) ready '2001:db8::1' -SkipAsSource $stable.Address
'IPv6 source selection passed (10 cases).'
