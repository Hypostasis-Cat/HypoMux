#Requires -Version 7.0
[CmdletBinding()]
param(
    [ValidateSet('Check', 'CLI', 'Frontend', 'Core', 'Desktop', 'Browser', 'Installer', 'All')]
    [string]$Scope = 'Check'
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $false

function Invoke-Checked {
    param([string]$Program, [string[]]$Arguments)

    Write-Host "> $Program $($Arguments -join ' ')"
    & $Program @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "$Program $($Arguments -join ' ') failed with exit code $LASTEXITCODE."
    }
}

function Initialize-Pnpm {
    $nodeMajor = (Get-Content -Raw '.node-version').Trim()
    if (-not (Get-Command node -CommandType Application -ErrorAction SilentlyContinue)) {
        throw "Install Node.js $nodeMajor (.node-version) and add it to PATH."
    }
    $nodeVersion = & node --version
    if ($LASTEXITCODE -ne 0 -or $nodeVersion -notmatch ('^v' + [regex]::Escape($nodeMajor) + '\.')) {
        throw "Expected Node.js $nodeMajor (.node-version), found '$nodeVersion'. Put the required Node.js on PATH first."
    }
    $manager = (Get-Content -Raw 'desktop/frontend/package.json' | ConvertFrom-Json).packageManager
    if ($manager -notmatch '^pnpm@(\d+\.\d+\.\d+)$') {
        throw 'Expected an exact pnpm version in desktop/frontend/package.json.'
    }
    $version = $Matches[1]
    if ((Get-Command pnpm -ErrorAction SilentlyContinue) -and (pnpm --version) -eq $version) { return }

    $prefix = Join-Path $PSScriptRoot ".tools/verify/pnpm-$version"
    $binDir = if ($IsWindows) { $prefix } else { Join-Path $prefix 'bin' }
    $commandName = if ($IsWindows) { 'pnpm.cmd' } else { 'pnpm' }
    $pnpm = Join-Path $binDir $commandName
    if (-not (Test-Path -LiteralPath $pnpm -PathType Leaf) -or (& $pnpm --version) -ne $version) {
        Invoke-Checked npm @('install', '--global', '--prefix', $prefix, $manager, '--no-audit', '--no-fund')
    }
    $env:Path = "$binDir$([IO.Path]::PathSeparator)$env:Path"
}

function Test-WailsVersion {
    param([string]$Compiler, [string]$Module, [string]$Version)

    if (-not (Test-Path -LiteralPath $Compiler -PathType Leaf)) { return $false }
    $metadata = & go version -m -json $Compiler
    if ($LASTEXITCODE -ne 0 -or -not $metadata) { return $false }
    $build = $metadata | ConvertFrom-Json
    return $build.Main.Path -ceq $Module -and $build.Main.Version -ceq $Version
}

function Initialize-Wails {
    $module = 'github.com/wailsapp/wails/v3'
    $version = & go -C desktop list -mod=readonly -m -f '{{.Version}}' $module
    if ($LASTEXITCODE -ne 0 -or -not $version) { throw 'Could not read the Wails version from desktop/go.mod.' }
    $existing = Get-Command wails3 -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($existing -and (Test-WailsVersion $existing.Source $module $version)) { return $existing.Source }

    $binDir = Join-Path $PSScriptRoot ".tools/verify/wails-$version"
    $commandName = if ($IsWindows) { 'wails3.exe' } else { 'wails3' }
    $compiler = Join-Path $binDir $commandName
    if (-not (Test-WailsVersion $compiler $module $version)) {
        $savedGoBin = $env:GOBIN
        try {
            $env:GOBIN = $binDir
            Invoke-Checked go @('install', "$module/cmd/wails3@$version") | Out-Host
        } finally {
            $env:GOBIN = $savedGoBin
        }
        if (-not (Test-WailsVersion $compiler $module $version)) { throw "Expected Wails CLI $version at $compiler." }
    }
    $env:Path = "$binDir$([IO.Path]::PathSeparator)$env:Path"
    return $compiler
}

function Invoke-GoTests {
    param([string]$Module, [string[]]$TestArguments, [string]$RequiredPassingTest)

    Write-Host "> go -C $Module test -mod=readonly -count=1 -json $($TestArguments -join ' ')"
    $counts = @{ pass = 0; fail = 0; skip = 0 }
    $packageOutput = @{}
    $testNotes = @{}
    $requiredTestPassed = $false

    & go -C $Module test -mod=readonly -count=1 -json @TestArguments | ForEach-Object {
        $line = $_
        try {
            $event = ConvertFrom-Json -InputObject $line
        } catch {
            Write-Host $line
            return
        }

        if ($event.Action -eq 'build-output') {
            Write-Host $event.Output -NoNewline
        } elseif ($event.Action -eq 'output') {
            if (-not $packageOutput.ContainsKey($event.Package)) {
                $packageOutput[$event.Package] = [System.Collections.Generic.List[string]]::new()
            }
            $packageOutput[$event.Package].Add($event.Output)
            if ($event.Test -and $event.Output -match '^\s+.*\.go:\d+: (.+)') {
                $testNotes["$($event.Package) $($event.Test)"] = $Matches[1].Trim()
            }
        } elseif ($counts.ContainsKey($event.Action)) {
            if ($event.Test) {
                $counts[$event.Action]++
                $test = "$($event.Package) $($event.Test)"
                if ($event.Action -eq 'pass' -and $event.Test -ceq $RequiredPassingTest) {
                    $requiredTestPassed = $true
                }
                if ($event.Action -eq 'skip') {
                    $note = $testNotes[$test]
                    if ($note) { Write-Host "SKIP $test ($note)" } else { Write-Host "SKIP $test" }
                } elseif ($event.Action -eq 'fail' -and $env:GITHUB_ACTIONS -eq 'true' -and $testNotes.ContainsKey($test)) {
                    # Surface the failing assertion without duplicating its parent test's failure.
                    $message = "$test — $($testNotes[$test])"
                    $message = $message.Replace('%', '%25').Replace("`r", '%0D').Replace("`n", '%0A')
                    Write-Host "::error title=Go test failed::$message"
                }
                $testNotes.Remove($test)
            } else {
                Write-Host "$($event.Action.ToUpperInvariant()) $($event.Package)"
                if ($event.Action -eq 'fail' -and $packageOutput.ContainsKey($event.Package)) {
                    Write-Host ($packageOutput[$event.Package] -join '')
                }
                $packageOutput.Remove($event.Package)
            }
        }
    }
    $testExit = $LASTEXITCODE
    Write-Host "$Module Go tests (including subtests): $($counts.pass) passed, $($counts.fail) failed, $($counts.skip) skipped."
    if ($testExit -ne 0) { throw "$Module Go tests failed with exit code $testExit." }
    if ($RequiredPassingTest -and -not $requiredTestPassed) {
        throw "$Module Go tests did not report a pass for required test $RequiredPassingTest."
    }
}

function Invoke-GoChecks {
    param([string]$Module, [string[]]$Packages)

    $files = @(git -c core.quotepath=false ls-files --cached --others --exclude-standard -- "$Module/*.go")
    if ($LASTEXITCODE -ne 0) { throw "Could not list $Module Go files." }
    $files = @($files | Sort-Object -Unique | Where-Object { Test-Path -LiteralPath $_ -PathType Leaf })
    if ($files.Count -eq 0) { throw "No Go files found in $Module." }

    $unformatted = @(gofmt -l @files)
    if ($LASTEXITCODE -ne 0) { throw "gofmt failed for $Module." }
    if ($unformatted.Count -gt 0) { throw "Run gofmt on the following files:`n$($unformatted -join "`n")" }

    Invoke-Checked go @('-C', $Module, 'mod', 'verify')
    Invoke-GoTests $Module $Packages
    Invoke-Checked go (@('-C', $Module, 'vet', '-mod=readonly') + $Packages)
}

$checkFrontend = $Scope -in 'Check', 'Frontend', 'All'
$checkCore = $Scope -in 'Check', 'Core', 'All'
$checkDesktop = $Scope -in 'Check', 'Desktop', 'All'
$checkBrowser = $Scope -in 'Browser', 'All'
$checkInstaller = $Scope -in 'Installer', 'All'
$savedMakeNsis = $env:MAKENSIS
$savedPath = $env:Path

Push-Location $PSScriptRoot
try {
    if (($checkDesktop -or $checkInstaller) -and -not $env:MAKENSIS) {
        $compiler = Get-Command makensis -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($compiler) { $env:MAKENSIS = $compiler.Source }
    }
    if ($checkInstaller -and -not $env:MAKENSIS) {
        throw 'Install NSIS or set MAKENSIS to the path of makensis.exe before verifying the installer.'
    }

    if ($checkFrontend -or $checkDesktop -or $checkBrowser -or $checkInstaller) {
        Initialize-Pnpm
    }
    if ($Scope -eq 'CLI') {
        Invoke-GoChecks engine @('./cmd/hypomux-engine', './internal/api/v1')
        Invoke-GoChecks desktop @('./cmd/hypomux-cli', './cmd/hypomux-mcp', './cmd/release-version', './cmd/update-manifest-sign', './internal/agent', './internal/agentclient', './internal/control', './internal/releaseversion')
    }
    if ($checkFrontend -or $checkDesktop -or $checkBrowser) {
        Invoke-Checked pnpm @('--dir', 'desktop/frontend', 'install', '--frozen-lockfile')
    }
    if ($checkFrontend) {
        Invoke-Checked pnpm @('--dir', 'desktop/frontend', 'lint:css')
        Invoke-Checked pnpm @('--dir', 'desktop/frontend', 'test')
    }
    if ($checkFrontend -or $checkDesktop) {
        Invoke-Checked pnpm @('--dir', 'desktop/frontend', 'build')
    }
    if ($checkCore) { Invoke-GoChecks engine @('./...') }
    if ($checkCore -or $checkDesktop) {
        $coreDir = New-Item -ItemType Directory -Force -Path '.cache/verify'
        $core = Join-Path $coreDir.FullName 'hypomux-engine.exe'
        Invoke-Checked go @('-C', 'engine', 'build', '-mod=readonly', '-trimpath', '-o', $core, './cmd/hypomux-engine')
    }
    if ($checkDesktop) {
        $savedEnginePath = $env:HYPOMUX_ENGINE_PATH
        $savedTestEnginePath = $env:HYPOMUX_TEST_ENGINE_PATH
        try {
            $env:HYPOMUX_ENGINE_PATH = $core
            $env:HYPOMUX_TEST_ENGINE_PATH = $core
            # Desktop build output can contain local Go programs outside these packages.
            Invoke-GoChecks desktop @('.', './cmd/...', './frontend', './build', './build/windows/syso', './internal/...')
        } finally {
            $env:HYPOMUX_ENGINE_PATH = $savedEnginePath
            $env:HYPOMUX_TEST_ENGINE_PATH = $savedTestEnginePath
        }
    }
    if ($checkBrowser) {
        Invoke-Checked pnpm @('--dir', 'desktop/frontend', 'test:browser')
    }
    if ($checkInstaller) {
        $wails = Initialize-Wails
        $savedWails = $env:WAILS3
        Push-Location desktop
        try {
            $env:WAILS3 = $wails
            Invoke-Checked $wails @('task', 'windows:package')
        } finally {
            $env:WAILS3 = $savedWails
            Pop-Location
        }
        $savedHelper = $env:HYPOMUX_DESKTOP_HELPER_TEST
        try {
            $env:HYPOMUX_DESKTOP_HELPER_TEST = (Resolve-Path 'desktop/bin/hypomux.exe').Path
            $installerTests = if ($checkDesktop) { '^TestInstallerNativeHelperEntrypoints$' } else { '^TestInstaller(.*NSIS|NativeHelperEntrypoints)$' }
            Invoke-GoTests desktop @('-run', $installerTests, '.') -RequiredPassingTest 'TestInstallerNativeHelperEntrypoints'
        } finally {
            $env:HYPOMUX_DESKTOP_HELPER_TEST = $savedHelper
        }
        $savedCLI = $env:HYPOMUX_CLI_E2E_EXE
        try {
            $env:HYPOMUX_CLI_E2E_EXE = (Resolve-Path 'desktop/bin/hypomux-cli.exe').Path
            Invoke-GoTests desktop @('-run', '^TestCLIFreshAgentProcess$', './cmd/hypomux-cli') -RequiredPassingTest 'TestCLIFreshAgentProcess'
        } finally {
            $env:HYPOMUX_CLI_E2E_EXE = $savedCLI
        }
    }
    Write-Host "Verification passed ($Scope)."
} finally {
    $env:MAKENSIS = $savedMakeNsis
    $env:Path = $savedPath
    Pop-Location
}
