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
  - Pure-Go WebView2 native host window (falls back to system browser when WebView2 is unavailable), system tray with `minimize_to_tray`, per-user HKCU startup & Explorer context menu (`通过 LocalBridge 分享`) with single-instance `-share` handoff, and transfer-completion notifications.

Runtime logs are printed to the console without logging clipboard contents, credentials, or capability tokens.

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
powershell -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Version v0.2.0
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
| `internal/modules/clipboard` | Clipboard API, deduplication, and Win32 adapter |
| `internal/modules/device` | Device identity, explicit pairing, and peer registry |
| `internal/modules/files` | Share/receive sessions, Range transfer, chunked upload, and QR PNG |
| `internal/modules/settings` | Versioned GUI settings store and transactional listeners |
| `internal/modules/sync` | Read-only sync job inspection |
| `internal/native` | Windows startup, Explorer `-share`, tray, WebView2 host, and notifications |
| `internal/network` | Deterministic LAN interface discovery and canonical URL builder |
| `internal/server` | Standard-library HTTP(S) server, auth boundary, and browser security middleware |
| `internal/syncstore` | Versioned `Envelope` and durable sync job state |
| `internal/transport` | Certificate-pinned HTTP(S) JSON peer transport |
| `internal/web` | Embedded vanilla HTML/CSS/JS GUI (no CDN) |
| `docs` | Architecture, detailed design, changelog, Chinese README, and iPhone Shortcut guides |

## Security boundary

Public `/share/{token}` and `/receive/{token}` capability pages use expiring 256-bit random tokens, while `/api/v1/files/*` and `/api/v1/settings*` management routes are restricted to loopback (when auth is disabled) or authenticated callers. Only deploy on a trusted private LAN with the Windows Firewall restricted to the `Private` profile.

## Documentation

- [简体中文 README](docs/README.zh-CN.md)
- [Architecture (zh-CN)](docs/ARCHITECTURE.md)
- [Detailed Design & API (zh-CN)](docs/DESIGN.md)
- [Changelog (zh-CN)](docs/CHANGELOG.md)
- [iPhone Shortcuts Setup](docs/shortcut/README.md)

## License

LocalBridge is released under the [MIT License](LICENSE).
