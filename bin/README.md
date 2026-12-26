# Bundled runtime assets

## sing-box

- Version: **1.14.10** (Windows amd64, official SagerNet build).
- Release: https://github.com/SagerNet/sing-box/releases/tag/v1.14.10
- Archive: `sing-box-1.14.10-windows-amd64.zip`
- Archive SHA-256: `d7511909646e200c4e37ca518755d9c111d890eb41db7314e88c92c5f8005a77`
- `sing-box.exe` SHA-256: `60b7336156e510111d69ebe58a82d3cef4f96450ee1c4aa65927bd2c4bf4f663`
- Upstream revision: `b6687472371b340a3eb800beeba34d899c5df659`

The release workflow scans the shipped executable with `govulncheck -mode=binary`.
The 1.14.10 and 1.14.11 upstream Windows builds both report affected symbols.
The binary scan must pass before the workflow signs an installer for publication.

The official binary includes gVisor support. HypoMux explicitly selects the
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
