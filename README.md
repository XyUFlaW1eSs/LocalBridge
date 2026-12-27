# LocalBridge

Language: [English](README.md) · [简体中文](docs/README.zh-CN.md)

LocalBridge (`Su~`) is a lightweight, local-first LAN collaboration and file-transfer tool for Windows and iPhone/iPad. It bridges text clipboard sync via iPhone Shortcuts and bidirectional file transfer via an embedded Web GUI, QR codes, and resumable HTTP transfers—with no cloud account or relay service required.

## What it does

```text
iPhone Shortcut --HTTP POST--> LocalBridge on Windows --Win32--> Windows Clipboard
iPhone Shortcut <--HTTP GET--- LocalBridge on Windows <--Win32-- Windows Clipboard
```

- **Clipboard sync**:
  - `POST /api/v1/clipboard` accepts UTF-8 text from an iPhone Shortcut or paired peer.
  - `GET /api/v1/clipboard/latest` returns the latest item for the Pull Shortcut.
  - A Windows watcher polls the Win32 clipboard sequence number and deduplicates updates with SHA-256 hashes to prevent feedback loops.
  - Paired LocalBridge desktop peers can forward local clipboard events over a best-effort authenticated path.
- **File sharing & receiving**:
  - Embedded Web GUI at `http://127.0.0.1:38899/app/` (with File Sharing, Receive History, and Settings).
  - Multi-file share sessions with 256-bit capability URLs, offline-generated PNG QR codes, HTTP `Range` downloads, and browser-safe multipart uploads (`files.share_dir`, never exposing local source paths).
  - Resumable chunked uploads from mobile browsers (`Content-Range`), configurable receive approval (`auto_accept`), and persistent grouped receive history.
- **Windows desktop integration**:
  - Pure-Go WebView2 borderless native host window (falls back to system browser when WebView2 is unavailable), system tray with configurable `tray_memory_mode`, per-user HKCU startup & cascading Explorer context menu (`使用 LocalBridge 发送` -> LAN File Transfer / AirDrop) with single-instance handoff (`-share` / `-airdrop-send`), and transfer-completion notifications.
- **Plugin Marketplace & AirDrop sidecar**:
  - Extensible Plugin Center (`#plugins`) supporting `plugins-manifest.json` catalog discovery, HTTPS-only mirror prefixes, streaming SHA-256 verification, safe ZIP import, and declarative plugin configuration forms.
  - Optional Apple AirDrop sidecar integration (`#airdrop`) with on-demand or concurrent Wi-Fi modes, Apple ID certificate sign-in / Mac import, and multi-layer automatic Windows OEM Wi-Fi driver restoration on disable, reset, uninstall, or exit.

Runtime logs are printed to the console without logging clipboard contents, credentials, or capability tokens.

## Release options & Plugin Marketplace

LocalBridge provides two release packages on [GitHub Releases](https://github.com/XyUFlaW1eSs/LocalBridge/releases):

| Package | Archive | Contents & License | Best For |
| --- | --- | --- | --- |
| **Lite** | `localbridge-<version>.zip` | Pure-Go `localbridge.exe`, config templates, and Shortcut guides (**MIT** only) | Users who only need Clipboard + LAN File Transfer, or prefer to install AirDrop on demand |
| **Full** | `localbridge-<version>-full.zip` | Everything in **Lite** plus pre-bundled `plugins/airdrop/` offline runtime and `THIRD_PARTY_NOTICES.md` | One-stop offline AirDrop setup without downloading the plugin archive separately |

### AirDrop runtime setup & lifecycle workflows

Open **Plugins** (`#plugins`) and click **AirDrop** to manage its runtime without touching system files manually:

1. **Offline bundled setup (Full package)**: LocalBridge automatically detects `plugins/airdrop/` next to `localbridge.exe` (`bundled_uninitialized`). Click **Initialize (UAC)** to grant administrator approval once—LocalBridge validates the path, hardens directory ACLs, signs and registers the register-proxy driver, configures AirDrop firewall rules, and starts `NekoDropService`.
2. **One-click online download (Lite package)**: Click **Download Runtime** to fetch the verified runtime package from `plugins-manifest.json`. You can configure an optional HTTPS mirror prefix (such as `https://gh-proxy.com/`) and an optional SHA-256 digest; all remote URLs require `https://`, downloads are verified with streaming SHA-256, and ZIP extraction blocks Zip-Slip traversal and symlinks.
3. **Local ZIP import**: Download `localbridge-plugin-airdrop-<version>-win-x64.zip` separately and click **Import Local ZIP** (optionally providing the `.sha256` checksum) to install offline.
4. **External NekoDrop coexistence & conflict protection**:
   - If a standalone `NekoDropService` is already installed on your PC (outside `plugins/airdrop`), LocalBridge detects and reuses it safely (`external_nekodrop`) without modifying or uninstalling it unless you explicitly confirm **Switch to Bundled Runtime** or force removal.
   - If the standalone `nekodrop.exe` desktop client is running at the same time, LocalBridge reports a `conflict` warning so the two apps do not compete for the control pipe or Wi-Fi adapter—close standalone `nekodrop.exe` and click **Refresh**.
5. **Path repair, uninstall & Wi-Fi restore**: If you move the LocalBridge folder (`path_mismatch`), click **Repair Service (UAC)** to re-register the service path and certificates. **Uninstall** restores Windows OEM Wi-Fi drivers first, removes the service/drivers/certificates/firewall rules, resets directory ACLs, and optionally deletes `plugins/airdrop/` (standalone `restore-wifi.cmd` and `uninstall-airdrop.cmd` are also included inside `plugins/airdrop/`).

## Quick start on Windows

Requirements: Go 1.24 or newer and a trusted private LAN. Enable authentication for LAN use and never expose the service to the public internet.

```powershell
Copy-Item configs/config.example.yaml configs/config.yaml
go run ./cmd/localbridge -config configs/config.yaml
```

The default listen address is `0.0.0.0:38899`. Verify health from Windows:

```powershell
Invoke-RestMethod http://127.0.0.1:38899/api/v1/system/health
```

On Windows, `credential_protection: auto` uses current-user DPAPI for the credential store and peer registry. Store secrets via stdin without passing them on the command line:

```powershell
"a-long-random-management-token" | .\dist\localbridge.exe -config .\configs\config.yaml -credential-action set -credential-name management
"a-local-pairing-code" | .\dist\localbridge.exe -config .\configs\config.yaml -credential-action set -credential-name pairing
```

Set `bearer_token_ref: management` and `pairing_code_ref: pairing` in `configs/config.yaml` and leave inline fields empty (`status` and `delete` use the same flags).

Create a redacted diagnostic support bundle without starting the service:

```powershell
.\dist\localbridge.exe -support-bundle .\support.zip -config .\configs\config.yaml
```

Then replace `WINDOWS_IP` in [`docs/shortcut/README.md`](docs/shortcut/README.md) to set up the Push Clipboard and Pull Clipboard iPhone Shortcuts.

## Development & Release

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\test.ps1
powershell -ExecutionPolicy Bypass -File .\scripts\lint.ps1
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
powershell -ExecutionPolicy Bypass -File .\scripts\run.ps1
# Lite MIT release:
powershell -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Version v0.3.0
# Lite + AirDrop plugin ZIP + Full offline release + plugins-manifest.json:
powershell -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Version v0.3.0 -AirDropRuntimeSource .\nekodrop.zip
```

For local development configuration, use `configs/config.dev.yaml`. Non-Windows builds compile and run the HTTP service with no-op platform adapters so core packages can be tested in CI.

## Repository map

| Path | Responsibility |
| --- | --- |
| `cmd/localbridge` | CLI entry point, flags, and signal lifecycle |
| `internal/app` | Runtime composition and graceful shutdown |
| `internal/config` | Versioned YAML configuration, migration, and validation |
| `internal/credentials` | Windows current-user DPAPI credential store |
| `internal/diagnostics` | Redacted support-bundle ZIP generator |
| `internal/eventbus` | Non-blocking typed in-process event bus |
| `internal/module` | Module interface and lifecycle manager |
| `internal/modules/airdrop` | AirDrop sidecar IPC, Wi-Fi OEM restoration, in-place runtime lifecycle, and Apple ID manager |
| `internal/modules/clipboard` | Clipboard API, deduplication, and Win32 adapter |
| `internal/modules/device` | Device identity, explicit pairing, and peer registry |
| `internal/modules/files` | Share/receive sessions, Range transfer, chunked upload, and QR PNG |
| `internal/modules/plugins` | Plugin registry, marketplace catalog, HTTPS/SHA-256/ZIP runtime manager, and config store |
| `internal/modules/settings` | Versioned GUI settings store and transactional listeners |
| `internal/modules/sync` | Read-only sync job inspection |
| `internal/native` | Windows startup, Explorer `-share`/`-airdrop-send`, tray, WebView2 host, and notifications |
| `internal/network` | Deterministic LAN interface discovery and canonical URL builder |
| `internal/server` | Standard-library HTTP(S) server, auth boundary, and browser security middleware |
| `internal/syncstore` | Versioned `Envelope` and durable sync job state |
| `internal/transport` | Certificate-pinned HTTP(S) JSON peer transport |
| `internal/web` | Embedded Preact/TypeScript/Vite GUI assets (no CDN) |
| `scripts` | Build, lint, test, dual-track release, and elevated AirDrop lifecycle scripts |
| `docs` | Architecture, detailed design, changelog, Chinese README, and iPhone Shortcut guides |

## Security boundary

Public `/share/{token}` and `/receive/{token}` capability pages use expiring 256-bit random tokens, while `/api/v1/files/*` and `/api/v1/settings*` management routes are restricted to loopback (when auth is disabled) or authenticated callers. Only deploy on a trusted private LAN with the Windows Firewall restricted to the `Private` profile.

## Documentation

- [简体中文 README](docs/README.zh-CN.md)
- [Architecture (zh-CN)](docs/ARCHITECTURE.md)
- [Detailed Design & API (zh-CN)](docs/DESIGN.md)
- [Changelog (zh-CN)](docs/CHANGELOG.md)
- [iPhone Shortcuts Setup](docs/shortcut/README.md)

## License & Third-Party Notices

- **LocalBridge core & Lite release**: Released under the [MIT License](LICENSE).
- **Optional AirDrop sidecar runtime (`plugins/airdrop/`)**: Included in the **Full** release or installed separately via the Plugin Marketplace (`localbridge-plugin-airdrop-*-win-x64.zip`). The sidecar bundles third-party open-source components licensed under **GPL-2.0**, **GPL-3.0**, **MIT**, and **BSD-3-Clause** (including `nekodrop`, `awdld`, `winawdl`, `ForbiddenItlwm`, and vendor Wi-Fi firmware redistributables). Full attribution and license texts are provided in `THIRD_PARTY_NOTICES.md` and the `licenses/` directory shipped inside the Full release and plugin package.
