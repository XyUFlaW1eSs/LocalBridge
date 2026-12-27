# LocalBridge

语言： [English](../README.md) · [简体中文](README.zh-CN.md)

LocalBridge（Su~）是一个轻量级、本地优先（Local-First）的局域网协作与文件传输工具，面向 Windows 桌面端与 iPhone/iPad。它无需云账号或中继服务，通过 iPhone 快捷指令实现文本剪贴板同步，并通过内嵌 Web GUI、离线二维码和可断点续传的 HTTP 协议完成双向文件传输。

## 核心功能

```text
iPhone 快捷指令 --HTTP POST--> Windows 上的 LocalBridge --Win32--> Windows 剪贴板
iPhone 快捷指令 <--HTTP GET--- Windows 上的 LocalBridge <--Win32-- Windows 剪贴板
```

- **剪贴板同步**：
  - `POST /api/v1/clipboard` 接收来自 iPhone 快捷指令或已配对对端的 UTF-8 文本。
  - `GET /api/v1/clipboard/latest` 返回供 Pull 快捷指令拉取的最新条目。
  - Windows 监听器轮询 Win32 剪贴板序列号，结合 SHA-256 哈希去重与抑制表防止反馈回环。
  - 支持已配对的 LocalBridge 桌面端之间通过受认证的尽力而为路径转发本地剪贴板事件。
- **文件分享与接收**：
  - 内嵌 Web GUI 位于 `http://127.0.0.1:38899/app/`，提供**文件分享**、**接收记录**与**设置**三大区域。
  - 每次选择创建独立的分享会话（256-bit 随机能力 URL），本地生成离线 PNG 二维码，支持 HTTP `Range` 断点下载及浏览器安全 multipart 上传（落盘于受控 `files.share_dir`，不暴露本地真实路径）。
  - 手机端支持多文件顺序分片断点续传（`Content-Range`），Windows 端支持关闭 `auto_accept` 后先审批元数据再接收字节，并按次聚合接收历史。
- **Windows 原生集成**：
  - 纯 Go WebView2 无边框宿主窗口（不可用时自动回退系统浏览器）、原生系统托盘与可配置托盘内存策略（`tray_memory_mode`）、当前用户 HKCU 开机自启、Explorer 级联右键菜单 `使用 LocalBridge 发送`（支持局域网分享 `-share` 与 AirDrop `-airdrop-send` 单实例交接）以及完成通知提示音。
- **扩展市场与 AirDrop 侧车**：
  - 可扩展插件管理中心（`#plugins`），支持基于 `plugins-manifest.json` 拉取目录、纯 HTTPS 镜像加速前缀、流式 SHA-256 校验、安全本地 ZIP 导入与声明式配置表单自动渲染。
  - 可选 Apple AirDrop 侧车模块（`#airdrop`），支持按需/并发双无线模式、Apple ID 证书登录或 Mac 导入，以及停用、重置、卸载或退出时的多层 Windows 原厂无线网卡驱动自动还原。

运行日志输出到当前控制台，不会记录剪贴板正文、认证凭据或能力 Token。

## 发行版本选择与插件市场工作流

LocalBridge 在 [GitHub Releases](https://github.com/XyUFlaW1eSs/LocalBridge/releases) 提供两种主程序发行包：

| 版本类型 | 压缩包文件名 | 包含内容与许可边界 | 适用场景 |
| --- | --- | --- | --- |
| **Lite 轻量版** | `localbridge-<version>.zip` | 纯 Go `localbridge.exe`、配置模板与快捷指令文档（纯 **MIT**） | 仅需剪贴板与局域网传输，或希望按需在线/离线安装插件的用户 |
| **Full 全量离线版** | `localbridge-<version>-full.zip` | **Lite** 全部内容 + 预置 `plugins/airdrop/` 离线运行时 + `THIRD_PARTY_NOTICES.md` | 希望开箱即用、离线初始化 AirDrop 的用户 |

### AirDrop 运行时配置与生命周期操作

打开 Web GUI **扩展中心**（`#plugins`）并点击 **AirDrop** 卡片，即可一站式完成以下操作：

1. **自动识别预置离线包（Full 版）**：主程序自动识别同级目录的 `plugins/airdrop/`（状态为`已预置待初始化`）。点击 **一键初始化 (UAC)** 并通过管理员授权后，将自动完成路径安全校验、目录 ACL 权限加固、自签名代理驱动注册、AirDrop 防火墙放行并启动 `NekoDropService`。
2. **一键在线下载（Lite 版）**：点击 **一键下载运行时**，自动从 `plugins-manifest.json` 获取最新版本。支持填写可选 HTTPS 镜像前缀（如 `https://gh-proxy.com/`）及可选 SHA-256 校验值；所有远端地址强制校验 `https://`，下载过程实时流式比对 SHA-256，解压阶段严格拦截 Zip-Slip 路径穿越与符号链接。
3. **本地 ZIP 导入**：也可单独下载 `localbridge-plugin-airdrop-<version>-win-x64.zip`，点击 **导入本地 ZIP**（可选填入 `.sha256` 摘要）完成离线部署。
4. **独立版 NekoDrop 共存与冲突保护**：
   - 若本机已安装独立版 `NekoDropService`（位于 `plugins/airdrop` 之外），LocalBridge 会安全复用该服务（`external_nekodrop`），未经用户确认不会擅自覆盖或卸载。
   - 若检测到独立版客户端 `nekodrop.exe` 正在运行，界面将提示 `conflict` 冲突告警并锁定安装/修复/卸载操作，请先关闭独立版 `nekodrop.exe` 后点击刷新。
5. **路径修复、卸载与网卡还原**：移动程序目录后若出现 `path_mismatch`，点击 **修复服务 (UAC)** 即可重新注册服务路径与驱动证书；点击 **卸载运行时** 会先将无线网卡归还给 Windows 原厂驱动，再清理服务/驱动/证书/防火墙并执行 `icacls /reset` 恢复权限（可勾选同时删除 `plugins/airdrop/` 目录；目录内另附 `restore-wifi.cmd` 与 `uninstall-airdrop.cmd` 一键恢复/卸载批处理）。

## Windows 快速开始

环境要求：Go 1.24 或更高版本，以及可信私有局域网。局域网部署建议开启认证，严禁将服务端口暴露到公网。

```powershell
Copy-Item configs/config.example.yaml configs/config.yaml
go run ./cmd/localbridge -config configs/config.yaml
```

默认监听地址为 `0.0.0.0:38899`。在本机验证服务健康状态：

```powershell
Invoke-RestMethod http://127.0.0.1:38899/api/v1/system/health
```

在 Windows 上，`credential_protection: auto` 默认启用当前用户 DPAPI 保护凭据存储与对端注册表。请通过标准输入写入秘密，避免秘密出现在命令行参数中：

```powershell
"长随机管理令牌" | .\dist\localbridge.exe -config .\configs\config.yaml -credential-action set -credential-name management
"本地配对码" | .\dist\localbridge.exe -config .\configs\config.yaml -credential-action set -credential-name pairing
```

随后在 `configs/config.yaml` 中配置 `bearer_token_ref: management` 与 `pairing_code_ref: pairing` 并保持内联秘密为空（`status` 和 `delete` 使用相同参数）。

如需在不启动服务的情况下生成脱敏排障支持包：

```powershell
.\dist\localbridge.exe -support-bundle .\support.zip -config .\configs\config.yaml
```

接着参考 [`docs/shortcut/README.zh-CN.md`](shortcut/README.zh-CN.md)，将 `WINDOWS_IP` 替换为 Windows 私有 IPv4 地址并创建 Push/Pull 快捷指令。

## 开发与发布命令

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\test.ps1
powershell -ExecutionPolicy Bypass -File .\scripts\lint.ps1
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
powershell -ExecutionPolicy Bypass -File .\scripts\run.ps1
# 仅构建纯 MIT Lite 发行包：
powershell -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Version v0.3.0
# 同时构建 Lite + AirDrop 插件 ZIP + Full 全量离线包 + plugins-manifest.json：
powershell -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Version v0.3.0 -AirDropRuntimeSource .\nekodrop.zip
```

本地开发可使用 `configs/config.dev.yaml`。非 Windows 平台使用空平台适配器编译与运行核心 HTTP 测试，便于 CI 验证。

## 仓库结构

| 路径 | 职责 |
| --- | --- |
| `cmd/localbridge` | CLI 入口、参数解析与信号生命周期 |
| `internal/app` | 运行时依赖组合与优雅关闭 |
| `internal/config` | 版本化 YAML 配置加载、迁移与校验 |
| `internal/credentials` | Windows 当前用户 DPAPI 受保护凭据存储 |
| `internal/diagnostics` | 脱敏排障支持包生成 |
| `internal/eventbus` | 非阻塞进程内类型化事件总线 |
| `internal/module` | 稳定的模块接口与生命周期管理 |
| `internal/modules/airdrop` | AirDrop Sidecar 命名管道、Wi-Fi 原厂驱动三层还原、就地生命周期管理与 Apple ID 认证 |
| `internal/modules/clipboard` | 剪贴板 API、去重与 Win32 适配器 |
| `internal/modules/device` | 设备身份、显式配对与对端注册表 |
| `internal/modules/files` | 分享/接收会话、Range 下载、断点上传与离线 QR PNG |
| `internal/modules/plugins` | 插件注册表、插件市场目录、HTTPS/SHA-256/ZIP 运行时管理与配置存储 |
| `internal/modules/settings` | 版本化 GUI 设置持久化与事务性变更监听 |
| `internal/modules/sync` | 同步任务只读查询 |
| `internal/native` | Windows 开机自启、Explorer `-share`/`-airdrop-send`、托盘、WebView2 宿主与通知 |
| `internal/network` | 确定性局域网网卡发现与规范 URL 构造 |
| `internal/server` | 标准库 HTTP(S) 服务、认证边界与浏览器安全中间件 |
| `internal/syncstore` | 版本化 `Envelope` 与持久化同步任务状态 |
| `internal/transport` | 支持叶证书固定的 HTTP(S) JSON 对端传输 |
| `internal/web` | 内嵌 Preact/TypeScript/Vite GUI 静态资源（零外部 CDN） |
| `scripts` | 构建、静态检查、测试、双轨发布与 AirDrop 提权部署/卸载/还原脚本 |
| `docs` | 项目架构、详细设计、更新日志、中文说明与 `docs/shortcut` 快捷指令指南 |

## 安全边界

`/share/{token}` 与 `/receive/{token}` 为面向可信局域网的短期随机能力页面；`/api/v1/files/*` 与 `/api/v1/settings*` 等管理接口在未开启认证时仅允许本机回环请求，开启认证后需携带有效 Token。请在 Windows 防火墙中仅放行 `Private` 网络配置文件，不要暴露到公网。

## 文档索引

- [项目架构](ARCHITECTURE.md)
- [详细设计与 API 契约](DESIGN.md)
- [更新日志](CHANGELOG.md)
- [iPhone 快捷指令配置](shortcut/README.zh-CN.md)

## 许可证与第三方声明

- **LocalBridge 主程序与 Lite 轻量版**：基于 [MIT License](../LICENSE) 开源。
- **可选 AirDrop 侧车运行时（`plugins/airdrop/`）**：随 **Full 全量离线版**提供，或通过插件市场在线下载/导入 `localbridge-plugin-airdrop-*-win-x64.zip`。侧车组件包含遵守 **GPL-2.0**、**GPL-3.0**、**MIT** 与 **BSD-3-Clause** 协议的第三方开源项目及固件（如 `nekodrop`、`awdld`、`winawdl`、`ForbiddenItlwm` 等），完整声明与许可原文见 Full 发行包与插件包内的 `THIRD_PARTY_NOTICES.md` 及 `licenses/` 目录。
