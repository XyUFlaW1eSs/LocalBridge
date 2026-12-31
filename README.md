<div align="center">

<img src="web/src/assets/logo.png" width="88" height="88" alt="PrismDock Logo" />

# PrismDock

**Local-First Windows Collaboration & Transfer Hub**

Fast LAN file transfer, Apple AirDrop for Windows, iPhone clipboard sync, and PrismFlow per-process proxy — all in one lightweight desktop app, with no cloud account required.

[English](README.md) · [简体中文](docs/README.zh-CN.md)

[![Latest Release](https://img.shields.io/github/v/release/XyUFlaW1eSs/PrismDock?label=Download&color=0a84ff)](https://github.com/XyUFlaW1eSs/PrismDock/releases/latest)
[![Platform](https://img.shields.io/badge/Platform-Windows%2010%20%2F%2011%20(x64)-0078d4)](https://github.com/XyUFlaW1eSs/PrismDock/releases)
[![License](https://img.shields.io/badge/License-MIT-34c759)](LICENSE)

</div>

---

## Why PrismDock?

PrismDock connects your Windows PC with iPhone, iPad, Mac, and other local devices directly over your private network—keeping your files, clipboard, and settings completely local.

### Key Features

- **Instant LAN File Sharing & Receiving**
  - Drop files into PrismDock—or right-click any file in Windows File Explorer (**Send with PrismDock**)—to generate a local QR code and link.
  - Phones and tablets can download or upload directly in their browser with resumable transfers—no companion mobile app needed.
  - **Flexible Save Control**: Pick any default save folder at any time, or turn off **Auto-Save** to get a native Windows **Save As** dialog whenever a file arrives (you can also re-save any file later from Receive History).
  - Optional receive approval so incoming transfers wait for your confirmation.

- **Apple AirDrop on Windows** *(Plugin)*
  - Send and receive files directly with nearby iPhone, iPad, and Mac devices, including directly from the Windows right-click menu.
  - Supports on-demand and dual-adapter concurrent Wi-Fi modes, Apple ID certificate sign-in / Mac import, and automatic Windows OEM Wi-Fi driver restoration whenever disabled, reset, uninstalled, or closed.

- **iPhone & iPad Clipboard Sync**
  - Push or pull text between Windows and iOS/iPadOS in one tap using Apple Shortcuts (works great with Action Button, Back Tap, or Siri) with zero cloud relay.

- **PrismFlow Per-Process Proxy** *(Plugin)*
  - Route specific Windows apps or processes through your local SOCKS5/HTTP proxy (such as Clash) with process-name and path rules, live connection monitoring, and traffic statistics—no global TUN mode required.

- **One-Time Privilege Service (No Repeated UAC Prompts)**
  - Register the built-in **PrismDockService** once in the installer or Settings (choose **Start with Windows** or **Follow App On-Demand**).
  - Once registered, elevated features and plugins such as **PrismFlow** and **AirDrop** start cleanly without popping up administrator UAC prompts every time.

- **Upgrade-Safe Settings & Native Desktop Experience**
  - Preferences, transfer history, and plugin configurations are stored in `%APPDATA%\PrismDock\`, so future upgrades keep all your settings intact (portable mode is also supported via `portable.flag`).
  - Lightweight native Windows app window, system tray with low-memory mode, optional startup with Windows, and desktop notifications.

---

## Download & Install

Grab the latest build from **[GitHub Releases](https://github.com/XyUFlaW1eSs/PrismDock/releases/latest)**:

| Edition | File | Best For |
| --- | --- | --- |
| **Full Setup** *(Recommended)* | `PrismDock-Setup-<version>-full-win-x64.exe` | Graphical installer with pre-bundled **AirDrop** and **PrismFlow** offline plugins; lets you pick install folder, default save directory, auto-save toggle, and optional Privilege Service setup |
| **Lite Setup** | `PrismDock-Setup-<version>-lite-win-x64.exe` | Lightweight pure-MIT graphical installer for LAN File Transfer & Clipboard Sync (plugins can be installed anytime later in the Plugin Center) |
| **Full Portable ZIP** | `prismdock-<version>-full.zip` | Extract and run with pre-bundled offline plugins, no installer needed |
| **Lite Portable ZIP** | `prismdock-<version>.zip` | Minimal extract-and-run ZIP (pure MIT) |

> **Tip — Portable Mode**: By default, PrismDock stores your configuration in `%APPDATA%\PrismDock\` so upgrading never overwrites your settings. If you prefer a self-contained portable folder, create an empty `portable.flag` file next to `prismdock.exe`.

### Requirements

- **OS**: Windows 10 / Windows 11 (64-bit)
- **Network**: Devices connected to the same private Wi-Fi / LAN
- **AirDrop Plugin** *(optional)*: A supported Wi-Fi adapter on Windows (managed and automatically restored to its OEM driver by PrismDock)

---

## Quick Start

### 1. Install & Configure
Run `PrismDock-Setup-<version>-full-win-x64.exe` (or extract a Portable ZIP and launch `prismdock.exe`).  
During setup you can choose:
- **Install directory**
- **Default file save folder** and whether to **Auto-Save** received files or prompt **Save As**
- Whether to register the **PrismDock Privilege Service** so PrismFlow and AirDrop launch without repeated UAC dialogs

### 2. Share & Receive Files
- **PC → Phone**: Drag files into **File Sharing** (or right-click files in File Explorer → **Send with PrismDock**), then scan the QR code with your phone camera.
- **Phone → PC**: Open **Receive** to display your receive QR code, scan it on your phone, and select files to upload. Incoming files automatically land in your configured save folder—or pop up a **Save As** window if Auto-Save is turned off.

### 3. Enable Plugins & iPhone Shortcuts *(Optional)*
- **AirDrop & PrismFlow**: Open **Plugins** inside PrismDock to initialize pre-bundled plugins (Full edition), download them in one click (supports custom HTTPS mirrors), or import an offline plugin `.zip` (`prismdock-plugin-airdrop-*.zip` / `prismdock-plugin-prismflow-*.zip`).
- **iPhone Clipboard Sync**: Follow the step-by-step **[iPhone Shortcuts Guide](docs/shortcut/README.md)** to add Push/Pull Clipboard shortcuts to your iPhone or iPad.

---

## Privacy & Local-First Security

- **100% Local**: No cloud accounts, no remote servers, and no telemetry. All transfers stay inside your local network.
- **Protected Sharing**: Every share and receive session uses a temporary high-entropy link that expires automatically or when deleted; local source paths are never exposed.
- **Windows-Native Credential Protection**: Optional LAN authentication tokens and pairing secrets are protected with Windows DPAPI, and logs never record clipboard contents, credentials, or share tokens.
- **Recommended Network**: Use PrismDock on trusted private home or office networks (Windows Firewall set to **Private**).

---

## Documentation & Developers

Looking for technical architecture, HTTP API specs, or build instructions?

- [简体中文说明](docs/README.zh-CN.md)
- [iPhone Shortcuts Guide](docs/shortcut/README.md)
- [Changelog](docs/CHANGELOG.md)
- [Architecture Overview (zh-CN)](docs/ARCHITECTURE.md)
- [Detailed Design & API Reference (zh-CN)](docs/DESIGN.md)

To build or package from source on Windows (requires Go 1.24+ and Node.js):

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
powershell -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Version v0.5.0
```

---

## License & Third-Party Notices

- **PrismDock Core & Lite Releases**: Licensed under the [MIT License](LICENSE).
- **Optional Plugins (Full Releases & Plugin ZIPs)**:
  - **AirDrop Runtime** (`plugins/airdrop/`): Bundles third-party open-source components licensed under GPL-2.0, GPL-3.0, MIT, and BSD-3-Clause (including `nekodrop`, `awdld`, `winawdl`, `ForbiddenItlwm`, and vendor Wi-Fi firmware redistributables). Full attribution and license texts are included in `THIRD_PARTY_NOTICES.md` and `licenses/` inside the Full release and AirDrop plugin archive.
  - **PrismFlow** (`plugins/prismflow/`): Uses WinDivert (`LGPL-3.0`) alongside the PrismFlow MIT-licensed sidecar.
