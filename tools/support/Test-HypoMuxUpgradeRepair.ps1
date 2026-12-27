#requires -Version 5.1
$ErrorActionPreference = 'Stop'
$tokens = $null
$errors = $null
$script = [System.Management.Automation.Language.Parser]::ParseFile(
    (Join-Path $PSScriptRoot 'Repair-HypoMuxUpgrade.ps1'), [ref]$tokens, [ref]$errors)
if ($errors.Count) { throw ($errors | Out-String) }
$function = $script.Find({ param($node)
    $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and $node.Name -eq 'Get-OwnedProcesses'
}, $false)
. ([scriptblock]::Create($function.Extent.Text))

function Get-Process {
    param([string[]]$Name, [string]$ErrorAction)
    [pscustomobject]@{ ProcessName = 'hypomux-engine'; Id = 12345; Path = $null }
    [pscustomobject]@{ ProcessName = 'hypomux-engine'; Id = 12346; Path = 'C:\other\hypomux-engine.exe' }
    [pscustomobject]@{ ProcessName = 'hypomux-engine'; Id = 12347; Path = 'C:\test\hypomux-engine.exe' }
}

$paths = @('C:\test\hypomux-engine.exe')
$result = @(Get-OwnedProcesses $paths -CheckOnly 3>&1)
if ($result.Count -ne 2 -or $result[0] -isnot [System.Management.Automation.WarningRecord] -or
    $result[0].Message -notmatch 'hypomux-engine PID=12345' -or $result[1].Id -ne 12347) {
    throw "Read-only process check did not report the unreadable path and continue: $result"
}

$repairError = $null
try { $null = @(Get-OwnedProcesses $paths) } catch { $repairError = $_ }
if ($null -eq $repairError -or $repairError.Exception.Message -notmatch 'hypomux-engine PID=12345') {
    throw 'Repair did not stop at the unverified process path'
}
Write-Host 'PASS: read-only process checks warn and continue, repair requires a verified path.'
