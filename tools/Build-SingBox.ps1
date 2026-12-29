#Requires -Version 7.0
[CmdletBinding()]
param(
    [string]$Output = (Join-Path $PSScriptRoot '../.cache/verify/sing-box.exe')
)

$ErrorActionPreference = 'Stop'
$module = 'github.com/sagernet/sing-box'
$version = '1.14.12'
$sourceSum = 'h1:w0HdF9007DAy8ZQ1p4bpCtAWnkUuSJ+e/QfLMgpdWsQ='
$goModSum = 'h1:t9XTOGlyRYQwSfOMy8UiPswKCT6CAl5fQoFb/uLBOME='
$Output = [IO.Path]::GetFullPath($Output, $PWD.ProviderPath)

# Keep the Windows release features and update the modules flagged by govulncheck.
$tags = 'with_gvisor,with_quic,with_dhcp,with_wireguard,with_utls,with_acme,with_clash_api,with_tailscale,with_cloudflared,with_naive_outbound,with_purego,with_usbip,with_openvpn,with_openconnect,http2legacy,badlinkname,tfogo_checklinkname0'
$dependencies = @(
    'github.com/andybalholm/brotli@v1.2.7'
    'github.com/go-chi/chi/v5@v5.5.0'
    'github.com/go-jose/go-jose/v4@v4.1.6'
    'github.com/insomniacslk/dhcp@v0.0.0-20260719225207-c76316d4aa82'
    'github.com/klauspost/compress@v1.20.2'
    'github.com/pion/dtls/v3@v3.1.14'
    'github.com/pkg/sftp@v1.13.13'
    'golang.org/x/crypto@v0.60.0'
    'golang.org/x/mod@v0.42.0'
    'golang.org/x/net@v0.64.0'
    'google.golang.org/grpc@v1.83.2'
)

$scratchName = "hypomux-sing-box-$([Guid]::NewGuid().ToString('N'))"
$scratch = [IO.Directory]::CreateDirectory((Join-Path ([IO.Path]::GetTempPath()) $scratchName))
$modFile = Join-Path $scratch.FullName 'go.mod'
$sumFile = Join-Path $scratch.FullName 'go.sum'
$exe = Join-Path $scratch.FullName 'sing-box.exe'
$toolchain = $env:GOTOOLCHAIN
$work = $env:GOWORK
$os = $env:GOOS
$arch = $env:GOARCH
$cgo = $env:CGO_ENABLED
$amd64 = $env:GOAMD64
try {
    $env:GOTOOLCHAIN = 'go1.26.12'
    $env:GOWORK = 'off'
    $env:GOOS = 'windows'
    $env:GOARCH = 'amd64'
    $env:CGO_ENABLED = '0'
    $env:GOAMD64 = 'v1'

    $source = go -C $scratch.FullName mod download -json "$module@v$version" | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0) { throw "Downloading $module v$version failed." }
    if ($source.Sum -cne $sourceSum -or $source.GoModSum -cne $goModSum) {
        throw "Unexpected source checksum for $module v$version."
    }
    # Use an alternate module file so the authenticated upstream source stays immutable.
    [IO.File]::WriteAllBytes($modFile, [IO.File]::ReadAllBytes($source.GoMod))
    [IO.File]::WriteAllBytes($sumFile, [IO.File]::ReadAllBytes((Join-Path $source.Dir 'go.sum')))
    $requirements = $dependencies | ForEach-Object { "-require=$_" }
    go -C $source.Dir mod edit "-modfile=$modFile" @requirements
    if ($LASTEXITCODE -ne 0) { throw 'Applying the dependency updates failed.' }
    $ldflags = "-s -w -buildid= -X $module/constant.Version=$version -X runtime.godebugDefault=multipathtcp=0,tlssha1=1 -checklinkname=0"
    go -C $source.Dir build -mod=mod "-modfile=$modFile" -trimpath -buildvcs=false -tags $tags -ldflags $ldflags -o $exe ./cmd/sing-box
    if ($LASTEXITCODE -ne 0) { throw 'Building sing-box failed.' }

    [IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($Output)) | Out-Null
    [IO.File]::Copy($exe, $Output, $true)
    Get-FileHash -LiteralPath $Output -Algorithm SHA256
} finally {
    $env:GOTOOLCHAIN = $toolchain
    $env:GOWORK = $work
    $env:GOOS = $os
    $env:GOARCH = $arch
    $env:CGO_ENABLED = $cgo
    $env:GOAMD64 = $amd64
    foreach ($file in $modFile, $sumFile, $exe) { [IO.File]::Delete($file) }
    $scratch.Delete()
}
