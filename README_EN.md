# HypoMux

<p align="center">
  <img src="support/icon.ico" alt="HypoMux icon" width="128" height="128"><br><br>
  <a href="README.md">简体中文</a> | <a href="README_EN.md">English</a>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Version-3.0.2-0078d4?style=flat-square" alt="Version 3.0.2">
  <img src="https://img.shields.io/badge/Core-Go-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go">
  <img src="https://img.shields.io/badge/Desktop-Wails%20v3-CB3837?style=flat-square" alt="Wails v3">
  <img src="https://img.shields.io/badge/UI-React%20%2B%20HeroUI-61DAFB?style=flat-square&logo=react&logoColor=black" alt="React and HeroUI">
  <img src="https://img.shields.io/badge/Platform-Windows%2010%20%2F%2011-0078D4?style=flat-square&logo=windows" alt="Windows 10 and 11">
</p>

HypoMux is an open-source Windows tool that distributes connections across network adapters. Steam and IDM downloads can use Ethernet, Wi-Fi, and a mobile hotspot at the same time. Local aggregation assigns each TCP connection to one link.

[Website](https://hypomux.com/en/) · [Documentation](https://hypomux.com/en/docs/) · [FAQ](https://hypomux.com/en/faq/) · [Support on Ko-fi](https://ko-fi.com/hypomux) · Business inquiries [business@hypomux.com](mailto:business@hypomux.com)

## Download

**Windows 10 / 11** · [GitHub Releases](https://github.com/Hypostasis-Cat/HypoMux/releases/latest) · [Tencent CNB mirror](https://cnb.cool/Hypostasis-Cat/HypoMux/-/releases/latest)

Download the latest `HypoMux_Setup_*.exe` and check that the [digital signature](#sponsors) lists **SignPath Foundation** as the publisher.

**[3.0.2 stable release notes](.github/release-notes/v3.0.2.en.md)** · Upgrading from 2.x, Beta or RC? Back up your settings and stop aggregation before running the full installer. Local aggregation works without a server. To carry one TCP connection or UDP session over multiple links, deploy a [Linux Cloud Gateway](https://hypomux.com/en/docs/gateway) with the same full version as the Windows client.

## UI preview

<p align="center">
  <img src="assets/ui_idle_2.5.png" alt="Default HypoMux desktop interface" width="49%">
  <img src="assets/paper_dark.png" alt="Custom dark theme in HypoMux" width="49%">
</p>

## Quick start

On a new installation, HypoMux uses Simplified Chinese for a Chinese Windows display language and English otherwise. To switch, open **Settings → General → Language** (**设置 → 常规 → 软件语言**) and choose **English** or **简体中文 (Chinese)**. Your saved preference takes priority on future launches. When aggregation is stopped, choose **Quick start** on Home for a walkthrough.

1. Connect to at least two networks, such as Ethernet and a phone using USB tethering.
2. Choose **Rescan** on Home, enable the adapters you want to use, then check each link under **Diagnostics**.
3. Choose a mode below and click **Start** before starting the download. Restart Steam if prompted.
4. Stop aggregation or quit the Agent from the system tray when done. Closing the window keeps aggregation running by default.

| Mode | When to use it |
| --- | --- |
| System Proxy | For proxy-aware apps such as Steam, IDM, and browsers. Use the Windows system proxy or configure the local HTTP or SOCKS5 port in an app. |
| Virtual NIC | For apps such as WeGame that ignore the system proxy. The Core service and a virtual adapter handle a wider range of TCP and UDP traffic. |

## Core features

- **Adapter scheduling** distributes connections across adapters and skips links that cannot reach a given domain.
- **[Routing rules](https://hypomux.com/en/docs/routing)** let you choose aggregation, a direct connection, or a specific adapter by process, domain, IP address, or CIDR range.
- **Local and LAN proxies** are available in TUN mode. Add a SOCKS5 or HTTP CONNECT server under **Routing → Proxy servers**. Choose it alongside the adapter in a manual rule or set a **Default proxy server** under **Settings → Advanced Network** for unmatched traffic. Default changes take effect the next time TUN starts. Search for the proxy name in **Active connections** to see the original apps and destinations. **Test proxy** checks the port, HTTPS certificate and UDP replies through the proxy. Most edits apply to new connections without interrupting existing sessions. Restart TUN when prompted. SOCKS5 forwards TCP and, by default, UDP including QUIC. The server must support UDP ASSOCIATE. HTTP CONNECT and SOCKS5 with UDP disabled block matching UDP traffic. Start the local proxy first and turn off its own TUN. All connections from that proxy process share one egress.
- **Network diagnostics** show per-adapter speeds, connection counts, and total throughput. Check latency, jitter, packet loss, and DNS.
- **Encrypted DNS** supports DoH and custom DoT servers. Failed DoT queries never fall back to plaintext DNS.

## Usage notes

- Each link keeps its own public IP in local aggregation mode. With a gateway or proxy, the destination sees that server's exit IP. Aggregation does not guarantee lower latency. Use direct routing for competitive games, voice chat, and meetings.
- Avoid letting two apps control the system proxy or claim the default route through virtual adapters at the same time. See [compatibility notes](https://hypomux.com/en/docs/routing#third-party-proxies-and-accelerators).
- The desktop interface runs without elevated privileges. The Core service processes traffic locally. When stopped, it tries to restore the network settings it managed and preserves changes other apps made to the system proxy. Retry from Home or the tray if needed.
- HypoMux does not read game memory, inject DLLs, or alter private game protocol packets. Follow each platform’s terms and anti-cheat rules.
- Use only devices and networks you own or have permission to manage. Do not bypass access controls, security measures, or platform restrictions.

<details>
<summary>Download tests with IDM, Steam, and WeGame</summary>

Screenshots from earlier versions. Speeds vary with the network links, download source, connection count, disk, and CPU.

| IDM multi-threaded download | Steam game update |
| --- | --- |
| <img src="assets/screenshot_2.0_idm.png" alt="IDM multi-adapter download" width="420"> | <img src="assets/screenshot_steam.png" alt="Steam multi-adapter update" width="420"> |

| WeGame game download | Task Manager throughput |
| --- | --- |
| <img src="assets/screenshot_2.0_wegame.png" alt="WeGame multi-adapter download" width="420"> | <img src="assets/screenshot_taskmgr.png" alt="Multi-adapter throughput in Task Manager" width="300"> |

</details>

To check whether two adapters are downloading at the same time, open PowerShell in the installation directory and run `.\hypomux-cli.exe traffic summary`. Run `.\hypomux-cli.exe skill` to export the [AI troubleshooting skill](desktop/cmd/hypomux-cli/skills/hypomux/SKILL.md) in Chinese. On older versions, check available commands with `.\hypomux-cli.exe --help`. See the [CLI guide](desktop/cmd/hypomux-cli/README.md#给-ai-助手接入-hypomux) for setup.

For development, see [SKILL.md](SKILL.md) and [GUIDE.md](GUIDE.md).

Use a plain `git clone` for the desktop app and Core. Omit `--recurse-submodules` because the optional [website submodule](GUIDE.md#官网子模块) is private and fails to clone without access. Please report security issues privately as described in [SECURITY.md](SECURITY.md).

<details>
<summary>Development and build instructions</summary>

Use Windows 10/11, PowerShell 7, and the Go, Node.js, and pnpm versions listed in the guide. Browser checks use Edge, and native packaging requires the Wails CLI and NSIS.

The bundled sing-box version is **1.14.13**, including gVisor support and dependency security updates. See the [runtime notes](bin/README.md) for its source and SHA-256 checksum.

```powershell
pwsh -NoProfile -File ./Verify.ps1
pwsh -NoProfile -File ./Verify.ps1 -Scope Browser
pwsh -NoProfile -File ./Verify.ps1 -Scope Installer

Set-Location desktop
wails3 task dev
```

See [`.github/workflows/build.yml`](.github/workflows/build.yml) for the complete release pipeline.

</details>

## Acknowledgments

<details>
<summary>Open-source dependencies</summary>

| Project | Role in HypoMux |
| --- | --- |
| [Wails](https://github.com/wailsapp/wails) | Desktop application framework |
| [sing-box](https://github.com/SagerNet/sing-box) | TUN core for Virtual NIC mode |
| [Wintun](https://www.wintun.net/) | Windows virtual adapter driver |
| [gVisor](https://github.com/google/gvisor) | User-space network stack used by sing-box |
| [React](https://github.com/facebook/react) · [HeroUI](https://github.com/heroui-inc/heroui) · [Lucide](https://lucide.dev/) · [Motion](https://motion.dev/) | Desktop UI, icons and animations |
| [pion/stun](https://github.com/pion/stun) | STUN and NAT detection |
| [go-winio](https://github.com/microsoft/go-winio) | Windows named-pipe communication |
| [NSIS](https://nsis.sourceforge.io/) | Windows installer |

</details>

Thanks to everyone who has contributed code to this project. Pull requests are welcome:

<a href="https://github.com/Hypostasis-Cat/HypoMux/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=Hypostasis-Cat/HypoMux" alt="HypoMux contributors" />
</a>

## Sponsors

<p>
  <a href="https://signpath.io/"><img src="support/SignPath/SignPath.png" alt="SignPath" height="38" /></a>
</p>

Free code signing provided by [SignPath.io](https://signpath.io/), certificate by [SignPath Foundation](https://signpath.org/).

**Code signing policy**

- **Releases**: Official installers are built from this repository by GitHub Actions and signed through SignPath; the publisher should show as **SignPath Foundation**. GitHub Releases is the authoritative release page and Tencent CNB Release is the official mainland China mirror; both distribute the same installer. Automatic updates use a separate signed update channel and verify the Ed25519 manifest, installer size, SHA-256, and Authenticode signature.
- **Committer and reviewer**: [Hypostasis-Cat](https://github.com/Hypostasis-Cat). Pull requests from non-committers must be reviewed by the maintainer before merging.
- **Approver**: [Hypostasis-Cat](https://github.com/Hypostasis-Cat). Each production signing request is manually approved in SignPath.
- **Privacy policy**: HypoMux does not sell personal data or upload telemetry by default. It communicates with other networked systems only when the user or operator requests the relevant feature: forwarding selected traffic, checking for updates, downloading installers, and validating connectivity. The desktop app has no built-in chat or model calls. The [optional MCP tool](desktop/cmd/hypomux-mcp/README.md) returns limited status and link data to the requesting client. Diagnostics are redacted by default, but application names, adapter identifiers, routing values, and manually entered text can contain personal information. See [local control protocol and role permissions](protocol/control/README.md).

## Support the project

I develop and maintain HypoMux in my spare time as a student. Its core features will always be free. If HypoMux has helped you, you can [buy me a coffee on Ko-fi](https://ko-fi.com/hypomux) or scan a WeChat Pay or Alipay code below. Thank you to everyone on the [Supporter Wall](https://hypomux.com/en/sponsor/wall/). Donations are voluntary and do not include custom work or influence the project's direction.

<div align="center">
  <table>
    <tr>
      <td align="center" width="320">
        <img src="support/wei.png" alt="WeChat donation QR code" width="260" />
        <br />
        <sub>WeChat (leave a nickname; otherwise listed as anonymous)</sub>
      </td>
      <td align="center" width="320">
        <img src="support/zhi.jpg" alt="Alipay donation QR code" width="260" />
        <br />
        <sub>Alipay (leave a nickname; otherwise listed as anonymous)</sub>
      </td>
    </tr>
  </table>
</div>

## Star History

[![Star History Chart](https://api.star-history.com/svg?repos=Hypostasis-Cat/HypoMux&type=Date)](https://star-history.com/#Hypostasis-Cat/HypoMux&Date)

## License

This project is licensed under the **AGPL-3.0** License. The software is provided "as is", and the author assumes no liability for any direct or indirect damages resulting from its use.
