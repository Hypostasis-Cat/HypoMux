# Go engine and Wails migration status

Status: production cutover implemented.

The staged Qt/Python/WPF-to-Go-and-Wails migration is complete:

- `hypomux-engine.exe` is the only network backend.
- The desktop application uses Wails v3, Go, React, TypeScript, Vite, and
  HeroUI React 3.2.9.
- The desktop UI uses the [local Agent control protocol](../protocol/control/README.md).
  The Agent calls the Core through the [versioned Engine protocol](../protocol/v1/README.md).
- Go owns ordinary proxy, DNS/DoH, adapter scheduling, telemetry, diagnostics,
  the TUN channel pool, and the managed sing-box process tree.
- Python, PySide6, QFluentWidgets, Nuitka, C# WPF, and their compatibility
  fallbacks are no longer part of the source tree or installer.
- GitHub Actions tests both Go modules, checks the desktop browser fixture, builds the
  React frontend, packages the Windows client with NSIS, and retains the
  SignPath signing path for owned executables and the installer.

The earlier phase-by-phase design records are retained under
`docs/architecture` as historical rationale. They do not describe an active
runtime fallback.
