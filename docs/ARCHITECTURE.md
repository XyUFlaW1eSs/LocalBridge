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
└──────────────────────┘                              │   settings / sync 模块           │
                                                      └───────────┬────────────┬─────────┘
                                                                  │            │
                                                    Win32 适配器  │            │ WebView2 /
                                                                  ▼            ▼ 托盘 / HKCU
                                                      ┌─────────────────┐  ┌─────────────┐
                                                      │ Windows 剪贴板  │  │ 本地桌面GUI │
                                                      └─────────────────┘  └─────────────┘
```

### 交互模式说明
- **iPhone 快捷指令（剪贴板）**：受限于 iOS 后台执行机制，iPhone 不运行常驻服务端；通过用户主动触发的 Push（`POST /api/v1/clipboard`）和 Pull（`GET /api/v1/clipboard/latest`）快捷指令与 Windows 交互。
- **移动端 Web（文件传输）**：Windows 端生成带随机 256-bit Token 的公开能力 URL（`/share/{token}` 与 `/receive/{token}`）和离线 PNG 二维码；能力页面采用自包含服务端渲染的 Liquid Glass 界面（零外部 CDN、无内联 `style=`、按响应随机 nonce CSP、中英双语与浅色/深色/自动三态主题切换），支持图片/视频预览、HTTP Range 下载、多文件队列状态/进度展示与 4 MiB 分片断点续传。
- **桌面 GUI 与系统宿主**：前端源码位于 `web/`（Preact + TypeScript + Vite + 分层 Apple Liquid Glass CSS Tokens + 懒加载 `ToolModule` 插件注册表），采用**薄壳（Thin-Shell）架构**：`App.tsx` 仅负责应用布局、主题/语言、无边框桌面窗口控制、全局 Toast/确认弹窗、首屏轻量引导（`fetchSettings` + `fetchReceives`）与哈希路由懒加载；`registry.ts` 通过精简 `ToolViewProps` 将路由状态与回调（`onBadgeChange`、`onConnectionChange`、`onSettingsSynced` 等）下发给各自治业务视图（`FileTransferView`、`ClipboardView`、`SettingsView`），由各视图自主管理数据拉取、SSE/轮询与状态变更。构建产物提交至 `internal/web/static/` 并通过 `//go:embed static` 内嵌于 `/app/`（并挂载 `GET /favicon.ico`，零外部 CDN、严格 CSP，纯 Go 测试与构建可完全离线运行）。在 Windows 上优先通过纯 Go WebView2 无边框原生窗口承载（保留 Windows 11 圆角、DWM 阴影、Aero Snap 与四边/四角缩放，窗口控制按钮以 Liquid Glass 悬浮胶囊集成至顶栏右侧，关闭动作遵循 `MinimizeToTray` 与 `trayMemoryManager` 内存回收策略），同时统一复用内嵌 `.syso` 图标资源驱动 exe、窗口/任务栏与系统托盘图标；WebView2 不可用时自动记录日志并回退系统浏览器。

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
| `cmd/localbridge` | CLI 参数解析、退出码控制、默认 `GOMEMLIMIT`（未配置时设为 `64 MiB`）、凭据子命令/支持包/单实例 `-share` 入口、信号生命周期与 Windows 多架构 `.syso` 图标资源（`amd64`/`arm64`/`386`） |
| `internal/app` | 依赖组合根（Composition Root），负责实例化存储、模块、聚合模块 `Metadata` 并装配 `device.SetCapabilities` 与 `server` 规则、事件订阅及有序关闭 |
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
| `internal/modules/settings` | 非敏感 GUI/原生设置（含 `tray_memory_mode`）的原子 JSON 持久化、损坏备份恢复与事务性变更监听通知 |
| `internal/modules/device` | 设备身份、显式配对、版本化对端注册表（v4 DPAPI 密文）、Token 轮换、聚合能力注入（`SetCapabilities`）与可选 UDP 发现 |
| `internal/modules/sync` | 同步任务只读查询接口（包装出站剪贴板投递）与模块能力自声明 |
| `internal/native` | Windows HKCU 开机自启/右键菜单同步、命名对象单实例交接、托盘循环与图标加载、托盘内存生命周期状态机（`trayMemoryManager`）、无边框 DWM/WebView2 宿主与窗口桥接、完成通知 |
| `web/` | 桌面 Web GUI 源码工程（Preact + TypeScript + Vite + `App.tsx` 薄壳 + `ToolViewProps` 自治视图 + 分层 Liquid Glass CSS Tokens + Vitest），构建输出至 `internal/web/static/` |
| `internal/web` | 通过 `//go:embed static` 内嵌预构建桌面 GUI 静态资源（`/app/` 与 `/favicon.ico`），提供确定性 MIME、严格 CSP、无缓存与路径穿越防护（零外部 CDN，纯 Go 构建/测试可离线运行） |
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
| UDP 局域网发现 | 不可信提示 | 不含任何凭据、有包大小边界、不自动加入信任列表 |
| 本地持久化状态 | 敏感本地状态 | `0600` 原子替换、版本校验、损坏备份隔离、DPAPI 用户绑定加密 |

### 安全不变量
- 凭据、配对码、能力 Token、剪贴板正文与源文件本地路径**绝不写入日志、支持包或公开接口响应**。
- 所有客户端提交的文件名均经过清洗与校验，服务端始终在受控 `share_dir` / `receive_dir` 内生成目标路径，拒绝符号链接、路径穿越与空字节。
- 关闭 `auto_accept` 时，移动端上传仅先提交元数据进入 `pending` 状态，Windows 用户显式批准前服务端不接收任何文件字节。
- 浏览器访问 `/app/` 施加严格 CSP 与安全响应头（`nosniff`、`DENY`、`no-referrer`、`no-store`、`same-origin`）；能力页面使用按响应生成的随机 nonce CSP，且拒绝内联渲染 HTML/SVG 等主动内容。
