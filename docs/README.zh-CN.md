<div align="center">

<img src="../web/src/assets/logo.png" width="88" height="88" alt="PrismDock Logo" />

# PrismDock

**轻量级本地优先的 Windows 跨设备协同与传输工作台**

集局域网文件互传、Windows 原生体验 Apple AirDrop、iPhone 剪贴板同步与 PrismFlow 进程级代理于一身 —— 全本地直连，无需云账号。

[English](../README.md) · [简体中文](README.zh-CN.md)

[![最新版本](https://img.shields.io/github/v/release/XyUFlaW1eSs/PrismDock?label=%E4%B8%8B%E8%BD%BD%E6%9C%80%E6%96%B0%E7%89%88&color=0a84ff)](https://github.com/XyUFlaW1eSs/PrismDock/releases/latest)
[![支持平台](https://img.shields.io/badge/%E6%94%AF%E6%8C%81%E5%B9%B3%E5%8F%B0-Windows%2010%20%2F%2011%20(x64)-0078d4)](https://github.com/XyUFlaW1eSs/PrismDock/releases)
[![开源协议](https://img.shields.io/badge/%E5%BC%80%E6%BA%90%E5%8D%8F%E8%AE%AE-MIT-34c759)](../LICENSE)

</div>

---

## 为什么选择 PrismDock？

PrismDock 致力于让 Windows 电脑与 iPhone、iPad、Mac 及其他局域网设备无缝互联，所有文件传输、剪贴板内容与个人设置均留在你的本地设备与局域网中。

### 核心亮点

- **局域网极速文件分享与接收**
  - 拖入文件，或在 Windows 资源管理器中右键任意文件选择 **「使用 PrismDock 发送」**，即可生成本地二维码与分享链接。
  - 手机和平板直接用浏览器扫码即可下载或上传，支持大文件断点续传，手机端无需安装任何 App。
  - **灵活的文件保存方式**：随时在设置中更换默认保存目录；也可关闭 **「自动保存到默认目录」** 开关，收到文件后自动弹出 Windows 原生「另存为」窗口选择路径（也可在接收记录中随时另存为）。
  - 支持开启接收审批，接收文件前先确认再落盘。

- **Windows 上的 Apple AirDrop** *（内置插件）*
  - 直接与附近的 iPhone、iPad、Mac 通过隔空投送互传文件，同样支持 Windows 右键菜单一键发起。
  - 支持按需模式与双网卡并发 Wi-Fi 模式、Apple ID 证书登录或 Mac 证书导入，并在停用、重置、卸载或退出时自动将无线网卡还原为 Windows 原厂驱动。

- **iPhone / iPad 剪贴板同步**
  - 搭配苹果自带「快捷指令」（可绑定操作按钮、轻点背面或 Siri），局域网一键推送或拉取文本剪贴板，零云端中转。

- **PrismFlow 进程级透明代理** *（内置插件）*
  - 无需开启全局 TUN 模式，按进程名或路径规则精准将指定 Windows 应用（如浏览器、开发工具、客户端等）流量路由至本地 Clash / SOCKS5 / HTTP 代理，内置实时连接监控与流量统计。

- **统一系统权限服务（告别反复 UAC 弹窗）**
  - 在安装向导或设置中注册一次 **PrismDockService**（支持「开机自启」或「跟随应用按需启动」）。
  - 注册后，PrismFlow、AirDrop 及后续需要高权限的扩展均可免管理员弹窗直接启动。

- **升级不丢配置 & 原生桌面体验**
  - 用户偏好、接收记录与各插件配置统一保存在 `%APPDATA%\PrismDock\`，后续版本升级无缝保留全部配置（也支持通过 `portable.flag` 开启绿色便携模式）。
  - 轻量无边框原生桌面窗口、系统托盘与低内存模式、开机自启与传输完成通知。

---

## 下载与安装

前往 **[GitHub Releases](https://github.com/XyUFlaW1eSs/PrismDock/releases/latest)** 下载适合你的版本：

| 版本 | 安装包 / 压缩包 | 适用人群 |
| --- | --- | --- |
| **Full 安装版** *（推荐）* | `PrismDock-Setup-<version>-full-win-x64.exe` | 图形化安装向导，内置 **AirDrop** 与 **PrismFlow** 离线插件；安装时可自选安装目录、文件默认保存目录、自动保存开关与权限服务注册 |
| **Lite 轻量安装版** | `PrismDock-Setup-<version>-lite-win-x64.exe` | 纯 MIT 轻量图形化安装版，包含局域网文件传输与剪贴板同步（后续可随时在扩展中心按需安装插件） |
| **Full 便携压缩包** | `prismdock-<version>-full.zip` | 免安装解压即用，已预置 AirDrop 与 PrismFlow 离线插件 |
| **Lite 便携压缩包** | `prismdock-<version>.zip` | 极简免安装压缩包（纯 MIT） |

> **提示 — 便携模式**：默认情况下 PrismDock 将配置保存在 `%APPDATA%\PrismDock\`，方便日后直接覆盖升级而不丢失设置。如果你希望所有数据都留在程序目录内，只需在 `prismdock.exe` 同级目录新建一个空文件 `portable.flag`。

### 运行环境要求

- **操作系统**：Windows 10 / Windows 11（64 位）
- **网络环境**：电脑与手机处于同一私有 Wi-Fi / 局域网
- **AirDrop 插件** *（可选）*：需配备兼容的 Windows 无线网卡（使用完毕后 PrismDock 会自动还原原厂网卡驱动）

---

## 快速上手

### 1. 安装与初始化
运行 `PrismDock-Setup-<version>-full-win-x64.exe`（或解压便携版后运行 `prismdock.exe`）。  
在安装向导中可以一步配置：
- **软件安装目录**
- **默认文件保存目录** 以及是否开启 **收到后自动保存**（关闭则每次弹出「另存为」）
- 是否注册 **PrismDock 权限服务**，以便后续免 UAC 直接启动 PrismFlow 与 AirDrop

### 2. 跨设备文件互传
- **电脑发给手机**：将文件拖入 **文件分享**（或在资源管理器右键文件 → **使用 PrismDock 发送**），手机相机扫码即可下载。
- **手机发给电脑**：打开 **接收文件** 展示二维码，手机扫码选择文件即可上传；文件将自动保存至你设置的目录，或在关闭自动保存时弹出「另存为」窗口。

### 3. 开启插件与 iPhone 快捷指令 *（可选）*
- **AirDrop 与 PrismFlow**：进入主界面 **扩展中心**，Full 版可直接一键初始化离线插件，Lite 版支持一键在线下载（可填写 HTTPS 镜像加速前缀）或导入离线插件包（`prismdock-plugin-airdrop-*.zip` / `prismdock-plugin-prismflow-*.zip`）。
- **iPhone 剪贴板同步**：按照 **[iPhone 快捷指令配置指南](shortcut/README.zh-CN.md)** 几步即可创建一键推送/拉取剪贴板的快捷指令。

---

## 隐私与本地安全

- **100% 本地运行**：无云端账号、无第三方中转服务器、无遥测数据，全部文件与数据仅在局域网内流转。
- **安全分享机制**：每次分享与接收均生成独立的随机高强度临时链接，到期或删除后立即失效，绝不暴露电脑真实本地路径。
- **Windows 原生凭据保护**：可选的局域网认证 Token 与配对密钥由 Windows DPAPI 加密保护，日志永不记录剪贴板正文、凭据或分享 Token。
- **网络建议**：请在受信任的家庭或办公私有局域网中使用，并仅在 Windows 防火墙的 **专用网络（Private）** 配置文件中放行。

---

## 文档与开发者参考

如需查看技术架构、HTTP API 契约或从源码构建，请参阅技术文档：

- [English README](../README.md)
- [iPhone 快捷指令配置指南](shortcut/README.zh-CN.md)
- [版本更新日志](CHANGELOG.md)
- [项目架构说明](ARCHITECTURE.md)
- [详细设计与 API 契约](DESIGN.md)

从源码构建或打包（Windows，需安装 Go 1.24+ 与 Node.js）：

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
powershell -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Version v0.5.0
```

---

## 开源许可与第三方声明

- **PrismDock 主程序与 Lite 版本**：基于 [MIT License](../LICENSE) 开源。
- **可选扩展插件（Full 版本与独立插件包）**：
  - **AirDrop 运行时**（`plugins/airdrop/`）：集成遵循 GPL-2.0、GPL-3.0、MIT 与 BSD-3-Clause 协议的第三方开源组件与网卡固件（包括 `nekodrop`、`awdld`、`winawdl`、`ForbiddenItlwm` 等），完整声明与许可原文附于 Full 发行包与 AirDrop 插件包内的 `THIRD_PARTY_NOTICES.md` 与 `licenses/` 目录。
  - **PrismFlow**（`plugins/prismflow/`）：侧车主体采用 MIT 协议，并集成了基于 `LGPL-3.0` 协议的 WinDivert 驱动组件。
