# LocalBridge 项目架构

## 1. 定位与设计目标

LocalBridge（Su~）是一个面向可信私有局域网的轻量级、本地优先（Local-First）跨设备协作与传输应用，以 Windows 为首选桌面端，协同 iPhone/iPad 及其他局域网设备完成文本剪贴板同步与文件传输，不依赖云账号、公网中继或第三方二维码服务。

核心设计原则：
- **本地优先与零云依赖**：所有路由、静态资源、二维码生成与状态持久化均在本地完成，不引入公网服务或遥测。
- **稳定核心与模块化功能**：核心层负责进程生命周期、配置、日志、HTTP(S) 传输、凭据保护与事件总线；业务能力作为实现 `module.Module` 接口的独立模块接入，通过 `EventBus` 解耦。
- **最小依赖与标准库优先**：HTTP 服务基于 Go 标准库 `net/http` 与方法路由 `ServeMux`；外部依赖仅保留纯 Go 离线二维码（`go-qrcode`）、纯 Go WebView2 宿主（`go-webview2`）与 `golang.org/x/sys`。
- **平台隔离与可测试性**：Win32 剪贴板、DPAPI 凭据保护、注册表集成、托盘与 WebView2 宿主均通过构建标签（`*_windows.go` / `*_other.go`）与接口隔离，确保非 Windows 环境仍可编译与测试核心逻辑。

---

## 2. 运行时拓扑与分层

```text
                       可信私有局域网 (HTTP / HTTPS)
┌──────────────────────┐        API / 能力页面        ┌──────────────────────────────────┐
│ iPhone / 移动浏览器   │ ◄──────────────────────────► │ LocalBridge (Windows)            │
│ - 快捷指令 Push/Pull  │                              │ - HTTP(S) Server (/api/v1, /app) │
│ - /share/{token}     │                              │ - EventBus + 模块管理器          │
│ - /receive/{token}   │                              │ - clipboard / files / device /   │
└──────────────────────┘                              │   settings / sync / plugins /      │
│   airdrop 模块                      │
└───────────┬────────────┬────────────┘
            │            │
Win32/Pipe  │            │ WebView2 /
适配器      ▼            ▼ 托盘 / HKCU
┌──────────────────────┐  ┌─────────────┐
│ 剪贴板 / Sidecar管道  │  │ 本地桌面GUI │
└──────────────────────┘  └─────────────┘
```

### 交互模式说明
- **iPhone 快捷指令（剪贴板）**：受限于 iOS 后台执行机制，iPhone 不运行常驻服务端；通过用户主动触发的 Push（`POST /api/v1/clipboard`）和 Pull（`GET /api/v1/clipboard/latest`）快捷指令与 Windows 交互。
- **移动端 Web（文件传输）**：Windows 端生成带随机 256-bit Token 的公开能力 URL（`/share/{token}` 与 `/receive/{token}`）和离线 PNG 二维码；能力页面采用自包含服务端渲染的 Liquid Glass 界面（零外部 CDN、无内联 `style=`、按响应随机 nonce CSP、中英双语与浅色/深色/自动三态主题切换），支持图片/视频预览、HTTP Range 下载、多文件队列状态/进度展示与 4 MiB 分片断点续传。
- **桌面 GUI 与系统宿主**：前端源码位于 `web/`（Preact + TypeScript + Vite + 分层 Apple Liquid Glass CSS Tokens + 懒加载 `ToolModule` 插件注册表），采用**薄壳（Thin-Shell）架构**：`App.tsx` 仅负责应用布局、主题/语言、无边框桌面窗口控制、全局 Toast/确认弹窗、首屏轻量引导（`fetchSettings` + `fetchReceives` + `fetchPlugins`）与哈希路由懒加载；`registry.ts` 通过精简 `ToolViewProps` 将路由状态与回调（`onBadgeChange`、`onConnectionChange`、`onSettingsSynced`、`onPluginsSynced` 等）下发给各自治业务视图（`FileTransferView` 含 `AirDropView` 空间雷达双栏、`ClipboardView`、`PluginsView` 扩展管理中心、`SettingsView`），由各视图自主管理数据拉取、SSE/轮询与状态变更。构建产物提交至 `internal/web/static/` 并通过 `//go:embed static` 内嵌于 `/app/`（并挂载 `GET /favicon.ico`，零外部 CDN、严格 CSP，纯 Go 测试与构建可完全离线运行）。在 Windows 上优先通过纯 Go WebView2 无边框原生窗口承载（保留 Windows 11 圆角、DWM 阴影、Aero Snap 与四边/四角缩放，窗口控制按钮以 Liquid Glass 悬浮胶囊集成至顶栏右侧，关闭动作遵循 `MinimizeToTray` 与 `trayMemoryManager` 内存回收策略），同时统一复用内嵌 `.syso` 图标资源驱动 exe、窗口/任务栏与系统托盘图标；WebView2 不可用时自动记录日志并回退系统浏览器。

### 运行时生命周期

```text
加载配置 -> 校验与内存迁移(v0->v1) -> 解析凭据引用(DPAPI) -> 可选加载 TLS 证书
  -> 创建 Logger / EventBus / ModuleManager -> 注册模块并聚合模块自声明 Metadata
  -> 下发 Capabilities / 公开前缀 / 本地管理与安静日志规则 -> 挂载路由
  -> 启动各模块后台监听（Win32 事件驱动剪贴板监听 / 发现 / 对端健康检查 / 原生托盘与宿主）
  -> 启动 HTTP(S) Server
  -> 等待 SIGINT / SIGTERM 或托盘退出指令
  -> 停止原生宿主与 HTTP Server -> 按逆序停止已注册模块
```

---

## 3. 代码目录与包边界

| 路径 | 职责边界 |
| --- | --- |
| `cmd/localbridge` | 主桌面应用入口：CLI 参数解析、默认 `GOMEMLIMIT`（`64 MiB`）、加载 `brand.json` 品牌配置与统一用户目录布局（`internal/paths`）、遗留数据平滑迁移、凭据子命令/支持包/单实例 `-share` 与 `-airdrop-send` 入口、信号生命周期与 Windows `.syso` 图标资源 |
| `cmd/prismdock-service` | 统一 Windows 系统权限服务（`PrismDockService`）：以 `LocalSystem` 运行，支持 `auto`（开机自启）与 `on_demand`（跟随应用按需启动，启动时以 Windows SCM `StartType` 与 `service.json` 为准）双模式，通过受 ACL + 256-bit Token 保护的本地 Named Pipe 优先承接所有受信任扩展插件的提权执行（含 PrismFlow/WinDivert、AirDrop 服务控制与白名单维护脚本 `run_script`），实现日常零 UAC 弹窗 |
| `cmd/prismdock-setup` | 纯 Go 自包含 Windows 图形化安装与卸载向导（WebView2 Apple Liquid Glass 界面 + 静默 CLI 模式）：内嵌自解压 ZIP 载荷，支持自选安装目录、文件默认保存目录、自动保存开关、统一权限服务注册、快捷方式与 Windows 卸载注册表集成 |
| `internal/brand` | 品牌名解耦包（`brand.json` + 编译期 `ldflags`）：驱动窗口/托盘标题、HKCU 自启与右键菜单键名、WebView2/用户数据目录名、系统服务名与命名管道名，默认品牌为 `PrismDock` |
| `internal/paths` | 统一用户目录路径解析（默认 `%APPDATA%\<DataDirName>\` + 默认下载目录 `Downloads\<DataDirName>` + `portable.flag` 便携模式）与非破坏性历史配置平滑迁移 |
| `internal/privservice` | 统一权限服务协议、安全校验（插件可执行路径白名单 + 受控系统服务白名单 + 插件维护脚本与参数白名单 `run_script`）、无 `os.NewFile` 句柄回收风险的 Windows SCM/Named Pipe 服务端、客户端与 `/api/v1/system/service/*` 管理模块 |
| `internal/app` | 依赖组合根（Composition Root），负责实例化存储、模块、聚合模块 `Metadata` 并装配 `device.SetCapabilities` 与 `server` 规则、事件订阅及有序关闭；含 `airdrop_runtime_adapter.go` 将 `airdrop.RuntimeManager` 适配为 `plugins.RuntimeManager` |
| `internal/config` | 严格版本化 YAML/JSON 配置加载、v0→v1 内存迁移、校验与脱敏诊断结构输出 |
| `internal/credentials` | 平台凭据保护接口；Windows 使用当前用户 DPAPI + purpose entropy 与 `0600` 原子替换 |
| `internal/server` | 标准库 HTTP(S) 服务、TLS 1.2+ 加载、`X-Request-ID`、认证边界（`SetPublicPathPrefixes` / `SetLocalManagementRules` / `SetQuietGetRules`）与浏览器安全头/Origin/CSP 中间件 |
| `internal/module` | 稳定的模块接口（`Module`）、可选自声明接口（`MetadataProvider` / `Metadata`）与统一生命周期管理器（`Manager.AggregateMetadata()`） |
| `internal/eventbus` | 进程内类型化发布/订阅总线（非阻塞投递，慢订阅者不阻塞主流程） |
| `internal/network` | 确定性局域网地址发现（过滤回环及低优先级虚拟/VPN 网卡）与公开基准 URL 构造 |
| `internal/diagnostics` | 生成不覆盖已有文件的脱敏支持包 ZIP，仅含脱敏配置、运行时信息与状态文件元数据 |
| `internal/syncstore` | 版本化 `Envelope` 与持久化同步 `Job` 状态存储 |
| `internal/transport` | 有边界的 HTTP(S) JSON 对端传输客户端（支持叶证书 SHA-256 固定、禁止重定向） |
| `internal/modules/clipboard` | 文本剪贴板接口、SHA-256 去重、回环抑制、自声明能力/状态规则与 Win32 事件驱动剪贴板监听（含 300ms 轮询回退） |
| `internal/modules/files` | 分享/接收会话持久化、`QuickDigest` 与读锁快路径、流式分片接收（`UploadStream` + 64 KiB `sync.Pool` + 分上传锁与增量哈希）、能力 URL 与自包含 Liquid Glass 移动端页面、路径安全检查、HTTP Range 下载及离线 QR PNG |
| `internal/modules/plugins` | 扩展市场与插件管理中心：`Store`（内建注册、`data/plugins.json` 原子 `0600` 持久化、多维度排序、拖拽排序、启停事务钩子回滚、声明式 `ConfigSchema` 与 `MarketSettings`）、`RuntimeManager` 契约与通用 `GenericSidecarRuntimeManager`、`plugins-manifest.json` 解析、HTTPS+镜像前缀校验、流式 SHA-256 下载与 Zip-Slip/符号链接安全解压 |
| `internal/modules/airdrop` | Apple AirDrop Sidecar 模块：Windows `\\.\pipe\nekodrop` JSON-lines 控制客户端、运行时自动发现、三层网卡 OEM 驱动强制还原（管道 `stop` / `--give-back` / `restore.ps1`）、`RuntimeManager`（就地部署 `<exeDir>/plugins/airdrop`、在线下载/本地导入、UAC 提权安装/修复/卸载、独立版服务保护与 `nekodrop.exe` 冲突探测）、SSE 实时推送与安全接收路径校验 |
| `internal/modules/procbridge` | ProcBridge 进程级透明代理 Sidecar 模块：通过可注入客户端对接独立 `procbridge.exe` 本地回环 HTTP API（支持按需 `ShellExecuteExW` 提权启动与 `POST /api/v1/shutdown` 优雅回收）、挂载 `GenericSidecarRuntimeManager`（`<exeDir>/plugins/procbridge`），面向前端提供规则/上游/进程选择/实时连接接口 |
| `plugins/ProcBridge` | 独立可运行、命名配置解耦的纯 Go (`CGO_ENABLED=0`) Windows 进程透明代理软件（WHQL 签名 WinDivert 2.2 + 按进程 Fake-IP DNS `198.19.0.0/16` + TLS SNI/HTTP Host 嗅探 + SOCKS5 TCP/UDP + 独立 Liquid Glass 控制台与打包脚本） |
| `internal/modules/settings` | 非敏感 GUI/原生设置（含 `tray_memory_mode`）的原子 JSON 持久化、损坏备份恢复与事务性变更监听通知 |
| `internal/modules/device` | 设备身份、显式配对、版本化对端注册表（v4 DPAPI 密文）、Token 轮换、聚合能力注入（`SetCapabilities`）与可选 UDP 发现 |
| `internal/modules/sync` | 同步任务只读查询接口（包装出站剪贴板投递）与模块能力自声明 |
| `internal/native` | Windows HKCU 开机自启/右键菜单同步、命名对象单实例交接、托盘循环与图标加载、托盘内存生命周期状态机（`trayMemoryManager`）、无边框 DWM/WebView2 宿主与窗口桥接、完成通知 |
| `web/` | 桌面 Web GUI 源码工程（Preact + TypeScript + Vite + `App.tsx` 薄壳 + `ToolViewProps` 自治视图 + `PluginsView` / `PluginRuntimeSection` / `AirDropView` + 分层 Liquid Glass CSS Tokens + Vitest），构建输出至 `internal/web/static/` |
| `internal/web` | 通过 `//go:embed static` 内嵌预构建桌面 GUI 静态资源（`/app/` 与 `/favicon.ico`），提供确定性 MIME、严格 CSP、无缓存与路径穿越防护（零外部 CDN，纯 Go 构建/测试可离线运行） |
| `scripts/` | 构建、静态检查、测试与双轨发布脚本（`build.ps1`、`build.sh`、`release.ps1`、`bundle-airdrop-runtime.ps1` 及 `scripts/airdrop/` 提权部署/卸载/Wi-Fi 恢复脚本） |
| `internal/modules/{file,image,notification}` | 预留扩展占位目录 |

---

## 4. 关键架构决策摘要

以下长期有效决策浓缩自项目演进过程中的架构决策记录（ADR）：

1. **标准库 HTTP 与版本化前缀（原 ADR 0002）**：统一使用 `net/http` 与 `/api/v1/...` 路由前缀，避免框架耦合；不兼容变更才引入 `/api/v2`。
2. **模块与进程内 EventBus 解耦（原 ADR 0001 / 0003）**：功能模块不直接互相引用，通过 `EventBus` 传递轻量元数据事件（如 `clipboard.changed`、`file.sent`、`file.received`、`file.receive_requested`）；事件队列有界非阻塞，不承担持久化保证。
3. **请求追踪与双层认证边界（原 ADR 0004 / 0009）**：全链路透传受长度限制的 `X-Request-ID`；区分**管理 Token**与**已配对对端（Peer）Token**（256-bit 随机生成，支持有界重叠期轮换与撤销）；`GET /api/v1/system/health` 免认证用于本机探测；启用认证时，本机回环请求仅豁免本地管理与只读状态路径（`/`、`/favicon.ico`、`/app/*`、`/api/v1/files/*`、`/api/v1/settings*` 与 `GET /api/v1/clipboard/status`），而剪贴板读写接口（`GET /api/v1/clipboard/latest`、`POST /api/v1/clipboard`）及所有非回环请求始终受认证保护。
4. **发现不等于信任（原 ADR 0005 / 0006）**：可选 UDP 广播发现仅提供未认证的可达性提示，绝不自动信任或授权 API 访问；只有携带本地配对码的显式配对才能写入对端注册表。
5. **出站同步为尽力而为与信封抽象（原 ADR 0007 / 0008）**：`Envelope` 与 `syncstore` 统一描述跨设备传输任务，但当前出站转发仍属尽力而为，未实现离线自动重放与冲突合并。
6. **版本化配置与脱敏诊断（原 ADR 0010）**：配置根 Schema 为 `version: 1`，仅在内存中兼容迁移 v0，拒绝未知字段与未来版本；诊断 API 与支持包严禁暴露密钥、本地绝对路径与载荷正文。
7. **可选 TLS 1.2+ 与精确证书固定（原 ADR 0011）**：启用 `tls_enabled: true` 时强制仅以 HTTPS 启动，绝不静默降级 HTTP；HTTPS 对端通过叶证书 DER 小写 SHA-256 指纹固定校验，并拒绝任何重定向。
8. **Windows DPAPI 凭据保护与防降级迁移（原 ADR 0012）**：在 Windows `auto`/`required` 模式下，凭据存储（`credentials.json`）与设备注册表 v4 仅持久化当前用户 DPAPI + purpose entropy 密文；从明文注册表升级失败时保持原文件不变，已受保护的 v4 注册表禁止降级为 `disabled`。
9. **模块元数据自声明与聚合装配**：`internal/module` 定义 `Metadata` 结构（包含 `Capabilities`、`PublicPathPrefixes`、`LocalManagementPaths`、`LocalManagementPrefixes`、`QuietGetPaths`、`QuietGetPrefixes`）与可选接口 `MetadataProvider`。各功能模块（`files`、`clipboard`、`settings`、`device`、`sync`）自主声明自身能力与路由边界，`app.NewWithOptions` 通过 `Manager.AggregateMetadata()` 聚合去重后：
   - 组合系统核心能力（`system.health`、`system.capabilities`、`system.config.read`）、模块能力与传输能力（`transport.http`/`transport.https`），同步注入 `devices.SetCapabilities(capabilities)` 与 `server.SetRuntimeInfo`；
   - 通过 `server.SetPublicPathPrefixes`、`server.SetLocalManagementRules` 与 `server.SetQuietGetRules` 下发给 HTTP 服务，同时保持严格的剪贴板安全边界（`clipboard` 仅声明 `/api/v1/clipboard/status` 为回环管理豁免路径，`/api/v1/clipboard/latest` 与 `POST /api/v1/clipboard` 始终不豁免）。
10. **前端薄壳与自治视图架构**：`web/src/App.tsx` 保持薄壳职责，仅协调顶层布局、主题/语言、桌面窗口控制、轻量首屏引导与全局提示；`web/src/registry.ts` 定义精简 `ToolViewProps`，由 `FileTransferView`、`ClipboardView` 与 `SettingsView` 各自自治完成接口请求、事件流订阅与业务状态维护，并通过 `onBadgeChange`、`onConnectionChange` 与 `onSettingsSynced` 回传角标与跨视图同步信号。
11. **托盘 WebView2 内存生命周期（`trayMemoryManager`）**：`internal/native/lifecycle.go` 抽象平台可测状态机，支持 `hide`（常驻内存）、`delayed_release`（隐藏后默认 60s 延迟释放）与 `immediate_release`（隐藏立即释放）三种模式。触发释放时 `windowsHost.Release()` 仅销毁 WebView2 实例以回收渲染进程内存，同时通过 `shouldInvokeOnClosed(wasStopping, wasReleasing)` 屏蔽 `onClosed`/`OnExit` 保证常驻托盘与后台服务存活；延迟期间再次打开窗口会取消释放定时器，释放后重新打开（`windowsHost.Open`）则重建 WebView2 并恢复既有的 URL、窗口坐标/尺寸与最大化状态。
12. **Windows 事件驱动剪贴板监听**：`internal/modules/clipboard/platform_windows.go` 在独占 OS 线程（`runtime.LockOSThread()`）上创建隐藏消息窗口（`HWND_MESSAGE`）并注册 `AddClipboardFormatListener` 监听 `WM_CLIPBOARDUPDATE`（`0x031D`），结合 `GetClipboardSequenceNumber` 去重；当消息窗口或监听器注册失败时自动平滑回退至 300ms 定时轮询，并在 `ctx.Done()` 时有序移除监听并销毁窗口。
13. **文件传输低内存与并发优化架构**：
    - **下载快速校验与零多余哈希分配**：`storedFile` 记录 `ModTimeUnixNano` 与 `QuickDigest`（`<= 192 KiB` 取全文件 SHA-256，`> 192 KiB` 取首/中/尾各 64 KiB 分段加帧哈希）；每次下载先校验时间戳与 `QuickDigest`（兼容旧版缺失字段的 `files.json` 自动回退全文件 `hashOpenFile`），仅在非 `Range` 且无条件头的 `GET 200` 请求上分配 `downloadResponseWriter` 流式校验全文件 SHA-256 并发布 `file.sent`，`HEAD` 与 `Range` 请求直接由 `http.ServeContent` 零额外哈希开销输出；
    - **读锁快路径**：查询接口通过 `withReadState`/`tryReadState` 优先持 `s.mu.RLock()` 检测是否存在过期项（`hasExpiredLocked`），仅在确有过期记录时升级写锁执行 `expireLocked` 与持久化；
    - **流式分片上传与分上传锁**：`handleUploadChunk` 通过 `Store.UploadStream` 与 `sync.Pool` 复用的 64 KiB 缓冲区将分片直接流式落盘（消除 16 MiB `io.ReadAll` 缓冲分配），并在全局 `s.mu` 之外以每 `uploadID` 独立互斥锁（`uploadState.mu`）串行执行磁盘写入与顺序增量 SHA-256 计算；跨重启续传缺少内存哈希状态时自动回退至 `fileSHA256` 校验。
14. **可扩展插件市场与通用 Sidecar 运行时架构**：
    - `LocalBridge` 保持纯 Go 与 MIT 许可边界，通过 `internal/modules/plugins` 统一管理插件注册表、自定义排序（`custom` / `usage` / `added_at` / `updated_at`）、声明式 `ConfigSchema`（`PluginConfigField` / `PluginConfigOption`，支持前端 `PluginsView` 自动渲染配置表单）、市场配置（`MarketSettings`：`manifest_url`、`mirror_base`、`custom_sources`）以及目录合并（`CatalogEntry` / `CatalogResponse`）。
    - **运行时管理抽象（`plugins.RuntimeManager`）**：定义统一的 `Status` / `StartDownload` / `ImportZip` / `Provision` / `Repair` / `Uninstall` 接口，返回**剥离宿主机绝对路径的脱敏快照** `RuntimeStatus`（经 `SanitizeDiagnosticText` 与 `sanitizeRuntimeStatus` 过滤盘符、UNC 路径、Unix 用户目录及 URL 内嵌凭据）。
      - 通用二进制侧车（`RuntimeKindSidecarBinary`）可直接复用内置 `GenericSidecarRuntimeManager`，基于 `RuntimePackageSpec`、`plugins-manifest.json`（`RuntimeManifest`）及 `.localbridge-runtime.json` 元数据开箱接入；
      - 需 Windows 系统服务、驱动签名与提权部署的插件（`RuntimeKindSidecarService`，如 `airdrop`）通过专属 `RuntimeManager` + 适配器（`internal/app/airdrop_runtime_adapter.go`）接入，并向 `airdrop.StatusSnapshot` 透出 `standalone_conflict`、`service_path_mismatch`、`runtime_managed` 与 `runtime_state` 诊断字段。
    - **远程下载与解压安全守卫**：`validateRemoteURL` 与 `BuildMirroredURL` 强制校验原始地址与 `mirror_base` 均为严格 `https://`（拒绝内嵌凭据、`mirror_base` 查询参数/片段及重定向上非 HTTPS 跳转，先校验原地址再拼接镜像前缀）；`DownloadAndVerifyFile` 采用大小上限限制、流式写入临时文件与流式 SHA-256 校验，仅在校验通过后原子替换落盘；`ExtractZipSafely`（`ZipExtractOptions`）先在临时目录解压并严格拦截 Zip-Slip、绝对路径/盘符路径、符号链接（`os.ModeSymlink` 与 Unix `S_IFLNK`）、特殊文件与解压炸弹上限（文件数 / 单文件 / 总字节）。`IsVersionCompatible` 对 `min_app_version` 执行 semver 校验（`dev` 或空版本视为兼容）。
15. **AirDrop Sidecar 就地部署、外部服务共存与强制还卡机制**：
    - `internal/modules/airdrop` 以 Sidecar 进程模式对接 Windows `\\.\pipe\nekodrop` 控制管道与无线驱动适配层（按 `runtime_dir` -> `<exeDir>/plugins/airdrop` -> `%ProgramFiles%\nekodrop` 顺序探测），并复用既有 `receive_dir` 与 `auto_accept` 设置；前端在「文件传输」二级导航保留「AirDrop」入口，插件关闭时置灰禁用，开启后进入**空间雷达双栏（Spatial Radar Split）**工作区，未就绪时在详情弹窗通过 `PluginRuntimeSection` 一键下载/导入/提权初始化。
    - **就地部署安全模型**：运行时默认部署于 `<exeDir>/plugins/airdrop`。Go 与 PowerShell 双侧均在部署/修复/卸载前校验路径（拒绝空路径、空字节、相对路径 `..`、UNC 路径、磁盘根目录、符号链接与 NTFS 重解析点，并对 OneDrive/可移动磁盘发出非致命告警）；`install-airdrop.ps1` 通过 Windows `ShellExecuteExW`（`"runas"`、`SW_HIDE`）提权运行（错误摘要写入 `%ProgramData%\LocalBridge\airdrop-install-error.txt` 并经脱敏回显），使用 `icacls` 收紧目录 ACL（`Administrators` 与 `SYSTEM` 完全控制、`Users` / AppContainer 仅只读执行），遇到服务运行中被锁定 `.exe` 时先暂存 `StageDir` 再通过 `-StageDir` 与 `MoveFileEx` 替换，并写入 `.localbridge-managed.json`（标记 `runtime_version` 与 `appleid_variant`: `localbridge-patched` / `upstream`）；`uninstall-airdrop.ps1` 在还卡、删服务、清驱动与证书后执行 `icacls /reset` 还原权限并按需安全清理目录。
    - **独立版 NekoDrop 共存与保护**：检测到系统已有独立安装版 `NekoDropService`（位于插件目录之外且无托管标记）时，自动进入只读复用共存模式，默认拒绝未授权覆盖或卸载（返回 `ErrTakeoverRequired` / `ErrProtectedExternalService`），仅在用户显式确认接管（`force_takeover=true` / `-ForceTakeover`）或强制卸载（`force=true` / `-Force`）时变更；若检测到独立版客户端 `nekodrop.exe` 正在运行，立即报告 `conflict`（`ErrRuntimeConflict` / `standalone_conflict`）并阻断生命周期变更以防争夺管道与网卡。
    - **强制还卡不变量**：无论用户手动关闭 AirDrop 开关、点击「重置并还卡」、发起运行时卸载，还是优雅退出 LocalBridge（`Module.Stop`），均立即停止广播计时器与引擎进程并依次执行三层恢复（命名管道 `{"do":"stop"}` 触发 `giveBack` → `NekoDropService.exe --give-back` → `restore.ps1`），确保无线网卡即时归还给 Windows 原厂驱动。
    - **双轨发行与许可隔离**：`scripts/release.ps1` 与 `scripts/bundle-airdrop-runtime.ps1` 构建 **Lite 轻量版**（纯 MIT，`localbridge-<ver>.zip`）、**AirDrop 插件独立包**（`localbridge-plugin-airdrop-<ver>-win-x64.zip` + `.sha256`，自动剔除 `nekodrop.exe`/WPF/无关分享后端）、**Full 离线全量包**（`localbridge-<ver>-full.zip`，预置 `plugins/airdrop/` 与 `THIRD_PARTY_NOTICES.md`）及 `plugins-manifest.json`，实现 MIT 主体与 GPL-2.0/GPL-3.0/MIT 侧车组件的清晰边界。

---

## 5. 安全模型与信任边界

LocalBridge 的运行前提是**可信私有局域网**与**可信本机操作系统账号**，不支持路由器端口映射、公网暴露或公共不可信 Wi-Fi 环境。

### 信任边界表

| 边界 | 信任级别 | 核心控制措施 |
| --- | --- | --- |
| 回环 GUI 与原生宿主 | 本地管理 | 仅允许本机回环或同源请求，严格校验 `Origin` 与 `Sec-Fetch-Site`；启用认证时回环仅放行 `/app/*`、`/api/v1/files/*`、`/api/v1/settings*` 与只读 `GET /api/v1/clipboard/status`，剪贴板正文读写（`/api/v1/clipboard/latest`、`POST /api/v1/clipboard`）仍须认证 |
| 已认证管理客户端 | 最高远程权限 | 校验管理 Bearer Token（常量时间比较），Peer Token 调用管理接口返回 `403` |
| 已配对对端（Peer） | 内容传输权限 | 每设备独立 256-bit Token，支持过期与撤销；HTTPS 场景强制叶证书指纹固定 |
| 公开能力 URL（`/share/` `/receive/`） | 单次会话能力 | 256-bit 随机 Token、TTL 过期控制、路径隔离、Range/Size 校验、零内联 `style=` 与按响应独立 nonce CSP |
| 插件市场与 Sidecar 运行时 | 受控远程/提权边界 | 仅允许 `https://` 清单/镜像/下载且禁用内嵌凭据，下载流式 SHA-256 校验，ZIP 解压拦截 Zip-Slip/符号链接/炸弹；就地部署拒绝 UNC/重解析点/根目录并施加 `icacls` ACL 加固，通过 `ShellExecuteExW` 隔离 UAC 提权且保护外部独立 `NekoDropService` |
| UDP 局域网发现 | 不可信提示 | 不含任何凭据、有包大小边界、不自动加入信任列表 |
| 本地持久化状态 | 敏感本地状态 | `0600` 原子替换、版本校验、损坏备份隔离、DPAPI 用户绑定加密 |

### 安全不变量
- 凭据、配对码、能力 Token、剪贴板正文与源文件本地路径**绝不写入日志、支持包或公开接口响应**。
- 所有客户端提交的文件名均经过清洗与校验，服务端始终在受控 `share_dir` / `receive_dir` 内生成目标路径，拒绝符号链接、路径穿越与空字节。
- 关闭 `auto_accept` 时，移动端上传仅先提交元数据进入 `pending` 状态，Windows 用户显式批准前服务端不接收任何文件字节。
- 浏览器访问 `/app/` 施加严格 CSP 与安全响应头（`nosniff`、`DENY`、`no-referrer`、`no-store`、`same-origin`）；能力页面使用按响应生成的随机 nonce CSP，且拒绝内联渲染 HTML/SVG 等主动内容。
