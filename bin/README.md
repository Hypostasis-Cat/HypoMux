# Bundled runtime assets

## sing-box

- Version: **1.14.11** (Windows amd64, built with Go 1.26.12).
- Upstream source: [SagerNet v1.14.11](https://github.com/SagerNet/sing-box/tree/v1.14.11), revision `dd41fd809165ededc39f55d8017713cc7a223b30`.
- `sing-box.exe` SHA-256: `80e3da5b558f3f879123caba7ab333e9272cd356676fe7dda4f24223340cb1ea`.

The bundled build uses the upstream Windows feature set and updates the affected
Go modules. [The build script](../tools/Build-SingBox.ps1) pins the upstream
source checksums, toolchain, build flags and dependency updates. From the
repository root, rebuild into the verification directory and scan the result.

```powershell
pwsh -NoProfile -File ./tools/Build-SingBox.ps1
go run golang.org/x/vuln/cmd/govulncheck@v1.6.0 -mode=binary ./.cache/verify/sing-box.exe
```

The release workflow scans the shipped executable with `govulncheck -mode=binary`
before signing an installer for publication.

The bundled binary includes gVisor support. HypoMux explicitly selects the
1.14+ TUN DNS mode: `disabled` for the system DNS policy and `hijack` for the
other policies. Stop and restart TUN after upgrading to load the new core and
regenerate its configuration.

Normal shutdown interrupts the core and allows up to five seconds for it
to save FakeIP metadata and exit before releasing process containment. Windows
uses a private hidden console and a helper that stays attached until the core
exits. Engine tests cover immediate and repeated cached-only restarts. A
desktop regression test terminates the core immediately after a DNS reply,
then verifies that new allocations preserve existing FakeIP mappings.

If the core hangs or the shutdown request is canceled, forced termination still
cleans up its process tree. That fallback (like a crash) cannot guarantee FakeIP
cache preservation; normal shutdown should be used whenever possible.

## wintun

- Version: **0.14.1** (Windows amd64, official WireGuard build).
- Source: https://www.wintun.net/
- `wintun.dll` SHA-256: `e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce`
- Vendor stamp: "Wintun API Library", WireGuard LLC (FileVersion/ProductVersion 0.14.1).

wintun.dll is the driver API library the engine loads for virtual-adapter mode.
It ships inside the installer, is covered by the installer's payload digest
verification, and is replaced only through the protected sidecar upgrade
transaction.
Verify a replacement before committing it:

```powershell
certutil -hashfile bin\wintun.dll SHA256
```

The official archive also contains `libcronet.dll`. It is not shipped: sing-box
loads it only for the naive outbound, which HypoMux never configures, and the
core runs normally without it. Ship it again if a naive outbound is ever added.

Windows packaging copies these runtime assets into `desktop/bin`. When testing
locally, keep that copy synchronized: runtime discovery can select it before
the repository's `bin` directory.
