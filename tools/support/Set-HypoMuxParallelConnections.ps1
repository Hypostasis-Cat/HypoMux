# Changes only WCM_MinimizeConnections on a personal computer. No service
# restart, adapter changes, system-wide refresh, or connection is requested.
# Restore is for a value previously created by Allow from an unset policy.
[CmdletBinding(SupportsShouldProcess)]
param(
    [ValidateSet('Status', 'Allow', 'Restore')]
    [string]$Mode = 'Status'
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
if (-not ('HypoMuxWcmPolicy' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;

public static class HypoMuxWcmPolicy {
    [DllImport("wcmapi.dll", ExactSpelling = true)]
    [DefaultDllImportSearchPaths(DllImportSearchPath.System32)]
    static extern uint WcmQueryProperty(IntPtr adapter, IntPtr profile, int kind, IntPtr reserved, out uint size, out IntPtr bytes);

    [DllImport("wcmapi.dll", ExactSpelling = true)]
    [DefaultDllImportSearchPaths(DllImportSearchPath.System32)]
    static extern void WcmFreeMemory(IntPtr memory);

    public static int[] Read() {
        const int MinimizePolicy = 1; // wcm_global_property_minimize_policy
        IntPtr data;
        uint size;
        uint status = WcmQueryProperty(IntPtr.Zero, IntPtr.Zero, MinimizePolicy, IntPtr.Zero, out size, out data);
        if (status != 0) throw new System.ComponentModel.Win32Exception((int)status);
        try {
            if (data == IntPtr.Zero || size != 8) throw new InvalidOperationException("Unexpected WCM_POLICY_VALUE");
            return new[] { Marshal.ReadInt32(data), Marshal.ReadInt32(data, 4) };
        } finally {
            if (data != IntPtr.Zero) WcmFreeMemory(data);
        }
    }
}
'@
}

$policyPath = 'HKLM:\SOFTWARE\Policies\Microsoft\Windows\WcmSvc\GroupPolicy'
$valueName = 'fMinimizeConnections'

function Get-HypoMuxConnectionPreference {
    $values = [HypoMuxWcmPolicy]::Read()
    $configured = $null
    if (Test-Path -LiteralPath $policyPath) {
        $key = Get-Item -LiteralPath $policyPath
        if ($key.GetValueNames() -contains $valueName) {
            if ($key.GetValueKind($valueName) -ne 'DWord') { throw 'Unexpected policy value type.' }
            $configured = $key.GetValue($valueName)
        }
    }
    [pscustomobject]@{
        MinimizeConnections = $values[0]
        IsGroupPolicy = [bool]$values[1]
        ConfiguredValue = $configured
    }
}

$before = Get-HypoMuxConnectionPreference
if ($Mode -eq 'Status') { return $before }
if ((Get-CimInstance -ClassName Win32_ComputerSystem).PartOfDomain) {
    throw 'Domain-joined computer. Contact the administrator to configure WCM.'
}
if ($Mode -eq 'Allow') {
    if ($null -ne $before.ConfiguredValue -or $before.IsGroupPolicy -or $before.MinimizeConnections -ne 1) {
        throw 'Allow requires the default, unmanaged setting and an absent registry value.'
    }
    if (-not $PSCmdlet.ShouldProcess($policyPath, "Create $valueName = 0 (allow parallel connections)")) { return }
    if (-not (Test-Path -LiteralPath $policyPath)) {
        New-Item -Path $policyPath | Out-Null
    }
    New-ItemProperty -LiteralPath $policyPath -Name $valueName -Value 0 -PropertyType DWord | Out-Null
    $desired = 0
} else {
    if ($before.ConfiguredValue -ne 0) { throw 'Restore requires the DWORD 0 previously created by Allow.' }
    if (-not $PSCmdlet.ShouldProcess($policyPath, "Remove only $valueName to restore the unconfigured default")) { return }
    Remove-ItemProperty -LiteralPath $policyPath -Name $valueName
    $desired = 1
}

$after = Get-HypoMuxConnectionPreference
if (($Mode -eq 'Allow' -and $after.ConfiguredValue -ne 0) -or ($Mode -eq 'Restore' -and $null -ne $after.ConfiguredValue)) {
    throw 'Local policy write could not be verified.'
}
for ($attempt = 0; $attempt -lt 10 -and $after.MinimizeConnections -ne $desired; $attempt++) {
    Start-Sleep -Milliseconds 300
    $after = Get-HypoMuxConnectionPreference
}
if ($after.MinimizeConnections -ne $desired) {
    Write-Warning 'The stored value changed, but Windows Connection Manager has not applied it yet.'
}
$after
