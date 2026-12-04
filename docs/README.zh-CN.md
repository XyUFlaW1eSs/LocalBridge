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
  - 纯 Go WebView2 宿主窗口（不可用时自动回退系统浏览器）、原生系统托盘与关闭最小化到托盘（`minimize_to_tray`）、当前用户 HKCU 开机自启、Explorer 右键菜单 `通过 LocalBridge 分享`（支持多文件单实例交接）以及完成通知提示音。

运行日志输出到当前控制台，不会记录剪贴板正文、认证凭据或能力 Token。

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
powershell -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Version v0.2.0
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
| `internal/modules/clipboard` | 剪贴板 API、去重与 Win32 适配器 |
| `internal/modules/device` | 设备身份、显式配对与对端注册表 |
| `internal/modules/files` | 分享/接收会话、Range 下载、断点上传与离线 QR PNG |
| `internal/modules/settings` | 版本化 GUI 设置持久化与事务性变更监听 |
| `internal/modules/sync` | 同步任务只读查询 |
| `internal/native` | Windows 开机自启、Explorer `-share`、托盘、WebView2 宿主与通知 |
| `internal/network` | 确定性局域网网卡发现与规范 URL 构造 |
| `internal/server` | 标准库 HTTP(S) 服务、认证边界与浏览器安全中间件 |
| `internal/syncstore` | 版本化 `Envelope` 与持久化同步任务状态 |
| `internal/transport` | 支持叶证书固定的 HTTP(S) JSON 对端传输 |
| `internal/web` | 内嵌 vanilla HTML/CSS/JS GUI（零外部 CDN） |
| `docs` | 项目架构、详细设计、更新日志、中文说明与 `docs/shortcut` 快捷指令指南 |

## 安全边界

`/share/{token}` 与 `/receive/{token}` 为面向可信局域网的短期随机能力页面；`/api/v1/files/*` 与 `/api/v1/settings*` 等管理接口在未开启认证时仅允许本机回环请求，开启认证后需携带有效 Token。请在 Windows 防火墙中仅放行 `Private` 网络配置文件，不要暴露到公网。

## 文档索引

- [项目架构](ARCHITECTURE.md)
- [详细设计与 API 契约](DESIGN.md)
- [更新日志](CHANGELOG.md)
- [iPhone 快捷指令配置](shortcut/README.zh-CN.md)

## 许可证

LocalBridge 基于 [MIT License](../LICENSE) 开源。
