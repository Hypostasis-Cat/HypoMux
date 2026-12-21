# Standalone host check. Only literal loopback addresses and ephemeral ports.
[CmdletBinding()]
param(
    [ValidateRange(200, 10000)][int] $TimeoutMs = 1200,
    [switch] $AsJson
)

$ErrorActionPreference = 'Stop'

function Test-LocalTransport {
    param([System.Net.IPAddress] $Address, [string] $Protocol, [bool] $BindSource)

    $server = $client = $accepted = $ping = $null
    $step = 'create'
    $result = [ordered]@{
        Address = $Address.ToString()
        Protocol = $Protocol
        Source = if ($BindSource) { 'bound' } else { 'auto' }
        Passed = $false
        Phase = ''
        Status = ''
        Code = $null
    }
    try {
        if ($Protocol -eq 'ICMP') {
            $ping = [System.Net.NetworkInformation.Ping]::new()
            $step = 'echo'
            $reply = $ping.Send($Address, $TimeoutMs)
            $result.Status = $reply.Status.ToString()
            $result.Code = [int]$reply.Status
            $result.Passed = $reply.Status -eq [System.Net.NetworkInformation.IPStatus]::Success
        } else {
            $tcp = $Protocol -eq 'TCP'
            $kind = if ($tcp) { 'Stream' } else { 'Dgram' }
            $server = [System.Net.Sockets.Socket]::new($Address.AddressFamily, $kind, $Protocol)
            $client = [System.Net.Sockets.Socket]::new($Address.AddressFamily, $kind, $Protocol)
            foreach ($sock in @($server, $client)) {
                $sock.SendTimeout = $TimeoutMs
                $sock.ReceiveTimeout = $TimeoutMs
            }
            $step = 'listen'
            $server.Bind([System.Net.IPEndPoint]::new($Address, 0))
            if ($tcp) { $server.Listen(1) }
            if ($BindSource) {
                $step = 'bind'
                $client.Bind([System.Net.IPEndPoint]::new($Address, 0))
            }
            $step = 'connect'
            if ($tcp) {
                $async = $client.BeginConnect($server.LocalEndPoint, $null, $null)
                if (-not $async.AsyncWaitHandle.WaitOne($TimeoutMs)) { throw [TimeoutException]::new() }
                $client.EndConnect($async)
            } else {
                $client.Connect($server.LocalEndPoint)
            }
            $step = 'send'
            if ($client.Send([byte[]]@(73)) -ne 1) { throw 'Short write' }
            $step = 'receive'
            $receiver = $server
            if ($tcp) {
                if (-not $server.Poll($TimeoutMs * 1000, [System.Net.Sockets.SelectMode]::SelectRead)) {
                    throw [TimeoutException]::new()
                }
                $accepted = $server.Accept()
                $accepted.ReceiveTimeout = $TimeoutMs
                $receiver = $accepted
            }
            $packet = [byte[]]::new(8)
            if ($receiver.Receive($packet) -ne 1 -or $packet[0] -ne 73) { throw 'Unexpected data' }
            $result.Passed = $true
            $result.Status = 'Success'
            $result.Code = 0
        }
    } catch {
        $cause = $_.Exception.GetBaseException()
        $result.Status = $cause.GetType().Name
        if ($cause -is [System.Net.Sockets.SocketException]) {
            $result.Status = $cause.SocketErrorCode.ToString()
            $result.Code = $cause.NativeErrorCode
        } elseif ($cause -is [System.ComponentModel.Win32Exception]) {
            # Windows PowerShell 5.1 throws for some native ICMP failures
            # that newer .NET versions expose as PingReply.Status.
            $result.Code = $cause.NativeErrorCode
            if ([Enum]::IsDefined([System.Net.NetworkInformation.IPStatus], [int]$result.Code)) {
                $result.Status = ([System.Net.NetworkInformation.IPStatus]$result.Code).ToString()
            }
        }
    } finally {
        foreach ($item in @($accepted, $client, $server, $ping)) {
            if ($null -ne $item) { $item.Dispose() }
        }
    }
    $result.Phase = $step
    [pscustomobject]$result
}

$checks = @(
    foreach ($ip in @([System.Net.IPAddress]::Loopback, [System.Net.IPAddress]::IPv6Loopback)) {
        Test-LocalTransport $ip 'ICMP' $false
        foreach ($protocol in @('TCP', 'UDP')) {
            Test-LocalTransport $ip $protocol $false
            Test-LocalTransport $ip $protocol $true
        }
    }
)
if ($AsJson) { $checks | ConvertTo-Json -Depth 3 } else { $checks | Format-Table -AutoSize }
if ($checks.Where({ -not $_.Passed }).Count -gt 0) { exit 1 }
exit 0
