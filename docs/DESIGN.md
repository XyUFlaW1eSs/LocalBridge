# LocalBridge 详细设计

> 本文档依据当前源码与 [config.example.yaml](../configs/config.example.yaml) 校对整理，覆盖核心模块实现细节、HTTP API 与 CLI 契约、配置 Schema 以及构建/部署/发布流程。

---

## 1. 核心模块详细设计

### 1.1 剪贴板模块（`internal/modules/clipboard`）
- **数据模型**：Phase 1 专注于 UTF-8 文本，单条项目包含 `id`、`type`（`text`）、`mime_type`（`text/plain`）、`content`、`hash`（小写 SHA-256）、`device_id`、`source`（`local`/`remote`）与 `created_at`（RFC 3339 UTC）。最新项目仅驻留内存，不持久化历史文件。
- **去重与防回环**：
  - 远端推送（`POST /api/v1/clipboard`）校验长度上限（默认 `1048576` 字节）与 SHA-256；若与当前 `latest` 一致，返回 `accepted: false` 且不重复写入系统剪贴板。
  - 写入 Windows 剪贴板时将哈希登记至短时抑制表，防止本地 Win32 序列号监听器将刚写入的远端文本误判为本地新复制而触发 `clipboard.changed` 事件回环。
- **Windows 适配器**：`platform_windows.go` 默认采用事件驱动监听——在独占 OS 线程（`runtime.LockOSThread()`）中创建隐藏消息窗口（`HWND_MESSAGE`）并调用 `AddClipboardFormatListener` 响应 `WM_CLIPBOARDUPDATE`（`0x031D`），配合 `GetClipboardSequenceNumber` 去重；若窗口或监听器注册失败，自动平滑回退至定时器轮询（默认间隔 `300ms`）；非 Windows 平台编译 `platform_other.go` 空操作适配器以支持跨平台 CI 测试。

### 1.2 文件分享与接收模块（`internal/modules/files`）
- **分享会话（Share Session）**：
  - 一次文件选择/拖拽操作（或 Explorer 单次多选）生成一条逻辑 `Share` 会话，会话拥有独立 `id` 与 256-bit 随机能力 `token`。
  - 通过本地选择器/Explorer 传入的文件路径只保存在私有存储 `storedFile.SourcePath`，接口对外返回的 `File` 仅含 `id`、`name`、`size`、`mime_type`、`sha256`；浏览器上传（`POST /api/v1/files/browser-shares`）则将 multipart 内容写入受控 `files.share_dir` 并标记 `owned: true`，删除或过期清理时同步清理归属文件。
  - 所有接口支持 `Idempotency-Key`（或请求体 `idempotency_key`）以防止重试产生重复会话。
- **公开能力页面与安全下载**：
  - `GET /share/{token}` 渲染自包含的 Liquid Glass 移动端页面（零外部 CDN、无内联 `style=` 属性、按响应随机 nonce CSP，支持简体中文/英文与浅色/深色/自动三态主题切换并以 `localStorage` + 内存存储兜底）：头部展示文件数、总大小与局域网直连状态，为安全栅格图片（`loading="lazy"`）与视频（`playsinline`）提供内联预览卡片，底部显示本地化有效期，同时始终保留不依赖 JS 的普通 HTTP 下载/打开链接；`navigator.share()`/`canShare()` 仅在安全上下文作为渐进增强启用。
  - `GET /share/{token}/files/{fileID}` 与 `HEAD` 委托 `http.ServeContent` 流式输出，完整支持 `Accept-Ranges: bytes`、非零起始 `Range` 断点下载、非法 Range 拒绝，并附加 `X-Content-SHA256`。
  - **下载校验与读锁优化**：
    - `storedFile` 记录 `mod_time_unix_nano`（`ModTimeUnixNano`）与 `quick_digest`（`QuickDigest`）：`inspectSource` 对 `<= 192 KiB` 文件直接复用全文件 SHA-256，对 `> 192 KiB` 文件按 `"localbridge-quick-v1:"` 帧头与首/中/尾各 64 KiB 分段计算快速摘要。下载前 `verifyStoredFileContent` 校验时间戳与 `QuickDigest`（即使是同毫秒同大小篡改也会返回 `410 Gone`）；若加载自旧版 `files.json`（缺失 `ModTimeUnixNano` 或 `QuickDigest`），自动回退全文件 `hashOpenFile` 比对。
    - 仅当 `shouldTrackFullDownload` 为真（无 `Range` 及条件请求头的 `GET`）时，才包装 `downloadResponseWriter` 在单遍流式写回的同时计算全文件 SHA-256；`HEAD`、断点 `Range` 与条件请求直接跳过 `downloadResponseWriter` 与 `sha256.New()` 分配。
    - 查询路径（`ListShares`、`GetShare`、`ShareCapability`、`PublicShare`、`SourceFile`、`ActiveReceiver`、`ListReceivers`、`Receiver`）通过 `withReadState` 先获取 `RLock` 检查是否有过期条目（`hasExpiredLocked`），仅在确有过期项时升级写锁执行 `expireLocked` 与持久化。
  - **下载完成通知语义**：仅当非条件 `HTTP 200 GET` 完整写出全部已校验字节且无中途取消/短写时，才发布 `file.sent` 事件；`HEAD` 与分片 `Range` 请求不触发重复发送完成通知。
- **移动端上传、审批与断点续传**：
  - 桌面端“接收记录”视图复用同一个活跃接收入口（`POST /api/v1/files/receivers/ensure` 与 `GET /api/v1/files/receivers/active`），结合 `internal/network` 选出的最优局域网地址生成唯一离线 QR PNG 与上传链接。
  - `GET /receive/{token}` 渲染同款自包含 Liquid Glass 移动端上传页（零外部 CDN、无内联 `style=`、按响应随机 nonce CSP、双语与三态主题切换），提供点击/拖拽选文件卡片、多文件队列展示（文件名、格式化大小、单文件移除、单文件状态徽标 `待发送`/`等待 Windows 批准`/`上传中 XX%`/`已完成`/`失败`）、单文件与总进度 `<progress>` 进度条及重试/继续发送交互。
  - 手机上传通过 `POST /receive/{token}/uploads` 创建上传任务，提交 `{name, size, sha256, session_id}`：
    - 当 `settings.auto_accept` 为 `false` 时，任务进入 `pending` 状态（HTTP `202`）并发布 `file.receive_requested`；手机端轮询 `GET /receive/{token}/uploads/{uploadID}` 等待 Windows 端调用 `/approve` 后才开始分片上传；若被 `/reject`，进入终态 `rejected`。
    - 上传分片使用 `PUT /receive/{token}/uploads/{uploadID}` 配合 `Content-Range: bytes start-end/total`（前端按 `4 MiB` 分片发送，服务端单片上限 `16 MiB`）。`handleUploadChunk` 委托 `Store.UploadStream` 配合 `sync.Pool` 复用的 64 KiB 缓冲区将分片直接流式写入 `.part` 临时文件（消除整片 `io.ReadAll` 内存缓冲），并在全局 `s.mu` 外通过每 `uploadID` 独立互斥锁（`uploadState.mu`）串行推进磁盘写盘与顺序增量 SHA-256 计算；若服务重启后断点续传缺失内存增量哈希状态，自动回退至 `fileSHA256` 校验。服务端校验连续偏移：对已持久化字节范围的相同重试幂等返回成功，跳偏或冲突字节返回 `409`。
    - 为兼容普通局域网 HTTP 非安全上下文（无 `window.crypto.subtle`）及隐私模式禁用 `localStorage` 的浏览器，移动端脚本采用确定性 128-bit 降级恢复键与页面内存状态兜底，服务端通过匹配文件元数据校验幂等重用，大文件最终 SHA-256 由服务端在流式落盘完成后统一计算。
    - 接收完成的文件直接以发送端原始文件名落盘至 `files.receive_dir`（保留普通 Unicode、空格、多点扩展名、无扩展名与点文件；仅对 Windows 非法字符、末尾点/空格及保留设备名进行安全映射），发生重名冲突时自动编号去重（如 `stem (1).ext`），绝不覆盖已有文件，同时兼容读取历史 `<uploadID>-<name>` 文件。
    - 同一次手机多选携带统一 `session_id`，在 Windows 接收历史中按会话聚合展示；Web GUI 通过 `GET /api/v1/files/events` SSE 实时事件流（辅以自适应轮询与窗口焦点刷新）即时同步接收状态，并支持一键清除历史记录（保留本地已接收文件）。

### 1.3 Web GUI 与静态安全（`web/`、`internal/web` & `internal/server`）
- **前端工程与分层架构（`web/`）**：
  - 基于 **Preact + TypeScript + Vite**（测试采用 Vitest）构建，使用分层纯 CSS Tokens（`src/styles/tokens.css`、`glass.css`、`layout.css`、`components.css`）实现 Apple Liquid Glass 材质视觉、透明冰晶玻璃品牌图标（`.brand-emblem`）、内联 SVG 图标集、XHR 进度条上传与自定义 Liquid Glass 确认弹窗/Toast，零外部 CDN 依赖。
  - 在桌面 WebView2 宿主内自动启用统一顶栏拖拽区（约 42px 高）与右上角 Windows 顺序（最小化 / 最大化-还原 / 关闭）Liquid Glass 悬浮胶囊，与文件传输居中子导航胶囊水平对齐，并在剪贴板/设置页保持空白拖拽区而不遮挡正文；普通浏览器访问时自动隐藏窗口控制胶囊与边缘缩放热区。
  - 浏览器标签页通过 `/app/favicon.png`、`/app/favicon.ico` 与 `GET /favicon.ico` 加载同一套多尺寸品牌图标。
  - 通过 `src/registry.ts` 中的懒加载 `ToolModule` 插件注册表与精简 `ToolViewProps`（配合 `App.tsx` 薄壳引导）按需加载业务模块：
    - **文件传输**（`FileTransferView`，`file-transfer`）：聚合**文件分享**（`#shares`）、**接收记录**（`#receives`）与 **AirDrop**（`#airdrop`，启用插件后激活，未启用/冲突/路径失配时显示单一诊断引导卡片跳转插件详情）；
    - **剪贴板**（`ClipboardView`，`clipboard`）：仅通过 `GET /api/v1/clipboard/status` 只读查询模块状态，并展示当前局域网基准地址与 iPhone 快捷指令 Push/Pull 端点，绝不请求或展示剪贴板正文；
    - **扩展中心**（`PluginsView`，`plugins`）：聚合本地插件与远程 `plugins-manifest.json` 目录，提供搜索、分类筛选（`all` / `file-transfer` 等）、市场源与镜像抽屉、拖拽排序、声明式 `ConfigSchema` 表单自动渲染，以及嵌入式 `PluginRuntimeSection`（展示在线下载进度、本地 ZIP 导入、UAC 初始化/升级/修复/切换内置版/卸载清理）；
    - **设置**（`SettingsView`，`settings`）：分组管理桌面集成（含 `tray_memory_mode` 下拉选择器 `#setting-tray_memory_mode`）、传输与通知、局域网分享地址，并同步未保存更改角标与局域网基准 URL。
  - 支持简体中文（默认）/ 英文双语切换与浅色 / 深色 / 跟随系统（Light/Dark/System）三态主题切换。
- **内嵌静态资源与离线可构建性（`internal/web`）**：
  - Vite 构建产物（`index.html` 与 `assets/` 下入口、样式及各模块懒加载 chunk）输出并提交至 `internal/web/static/`，通过 `//go:embed static` 打包进 Go 二进制并挂载在 `/app/`（`/` 与 `/app` 自动重定向至 `/app/`）；纯 Go `go test` / `go build` 无需 Node.js 即可完全离线运行。
  - `internal/web/web.go` 对常见静态扩展名提供确定性 MIME 类型，拒绝路径穿越并返回 `404`，对入口文档施加严格 CSP（`script-src 'self'; style-src 'self'`，无 `'unsafe-inline'`，禁止外部来源）与 `Cache-Control: no-store`。
- **浏览器安全边界（`browser_security.go`）**：
  - 所有响应附加 `X-Content-Type-Options: nosniff`、`Referrer-Policy: no-referrer`、`X-Frame-Options: DENY`、`Cross-Origin-Resource-Policy: same-origin`、`Cache-Control: no-store` 与基础 CSP。
  - 管理接口写操作强制校验同源 `Origin` 与 `Sec-Fetch-Site`（兼容无浏览器的 CLI/iPhone 快捷指令请求）。
  - 公开能力页面使用按响应生成的随机 nonce CSP，无内联 `style=` 属性，且严禁内联渲染 HTML/SVG 等主动内容。

### 1.4 设置持久化与 Windows 原生集成（`internal/modules/settings` & `internal/native`）
- **设置模型（`Settings` v1）**：包含 `auto_start`、`minimize_to_tray`、`tray_memory_mode`、`explorer_context_menu`、`auto_accept`、`receive_dir`（可实时修改的文件传输默认保存目录，空值回退系统默认下载目录）、`auto_save_receive_dir`（默认 `true`；关闭时收到局域网或 AirDrop 文件后自动弹出 Windows 原生「另存为」窗口选择路径并原子移动）、`notification_sound`、`send_sound`、`receive_sound`、`lan_address`；默认 `tray_memory_mode` 为 `"delayed_release"` 并开启 `auto_save_receive_dir` 与三项提示音。读取接口返回 `SettingsView`，附带 `has_unsaved_changes`、`default_receive_dir`、`effective_receive_dir` 以及动态探测的可用局域网网卡候选列表与基准 URL；并新增 `POST /api/v1/settings/pick-receive-dir`（原生文件夹选择器）与 `POST /api/v1/files/receives/{id}/save-as`。
  - **`tray_memory_mode` 契约与校验**：合法枚举值为 `"hide"`（仅隐藏窗口，常驻内存）、`"delayed_release"`（默认，隐藏 60 秒后释放 WebView2）与 `"immediate_release"`（隐藏时立即释放）。为兼容历史 `settings.json` 与省略该字段的 JSON 请求，加载或解码时缺失/空字符串会自动归一化为 `"delayed_release"`（`NormalizeTrayMemoryMode`）；若请求体传入非空非法值，HTTP 接口（`PUT /api/v1/settings`、`PUT /api/v1/settings/runtime`）返回 `400 Bad Request`，磁盘文件含非法值时触发损坏恢复并备份原文件；该字段全程支持 `Set`、`Apply`、`ApplyDefaults`、`Discard` 与 `Reset` 事务生命周期。
- **即时生效与持久化分离**：GUI 中的开关、托盘内存模式、分享地址与“恢复默认”操作会先通过运行时接口立即生效于当前进程与系统集成（不改写 `data/settings.json`），支持随时“放弃未保存更改”回退；点击“保存设置”才以 `0600` 权限原子替换 `data/settings.json` 供下次启动生效。若存在未保存改动且进程优雅退出，原生模块会自动将 HKCU 注册表恢复为上次保存快照；若遭遇异常退出，下次启动加载 `data/settings.json` 时会重新初始化同步一次。
- **存储韧性**：以 `0600` 权限原子替换 `data/settings.json`；若发现损坏、超大或不支持的未来版本，先将原文件备份至私有诊断文件再原子写入默认值，普通 I/O 错误直接失败。
- **事务性原生同步**：更新或应用设置时，按顺序串行执行 Windows 注册表同步与托盘内存策略同步（`trayMemoryManager.SetMode`）等外部 applier；任一步骤失败时按逆序回滚已应用的原生改动，未提交前绝不改写持久化文件或通知监听器。
- **Windows 桌面能力**：
  - **开机自启与级联右键菜单**：仅写入当前用户 `HKCU` 注册表（无需管理员权限）；文件右键主菜单为 `使用 LocalBridge 发送`（`SubCommands` 级联子菜单），包含 `局域网文件传输`（`-share %*`）与 `AirDrop 隔空投送`（`-airdrop-send %*`），迁移升级时自动清理旧版扁平 `command` 键并支持空格与中文/Unicode 路径。
  - **单实例分享与 AirDrop 交接**：使用按监听端口隔离的 Windows 命名内核对象实现单实例租约；右键 `-share` 通过回环 `POST /api/v1/files/shares` 创建分享并打开 `#shares`；右键 `-airdrop-send` 通过回环 `POST /api/v1/airdrop/queue` 暂存文件清单并打开 `#airdrop` 空间雷达双栏工作区。
  - **WebView2 无边框宿主、托盘内存回收与图标**：纯 Go `go-webview2` 窗口仅导航至本地 `/app/` 来源；通过 `WM_NCCALCSIZE`、`WM_NCHITTEST`、Windows 11 `DWMWA_WINDOW_CORNER_PREFERENCE` 与 `DwmExtendFrameIntoClientArea` 移除系统原生标题栏并保留圆角、DWM 阴影、Aero Snap 与四边/四角缩放；通过 `Bind`/`Init`/`Eval` 仅暴露窗口最小化、最大化/还原、关闭、拖拽、顶边缩放与最大化状态同步（不暴露任何文件或凭据能力）；开启 `minimize_to_tray` 时关闭按钮与系统关闭消息统一拦截隐藏至托盘并记录 `windowBounds`（位置、尺寸与最大化状态），由 `trayMemoryManager` 按 `tray_memory_mode` 决定常驻、延迟 60s 释放或立即释放 WebView2（`windowsHost.Release()` 释放渲染实例时屏蔽 `onClosed`/`OnExit`，不退出服务与托盘；延迟期间或释放后再次从托盘打开时取消定时器或重建 WebView2，并恢复原 URL 与窗口几何/最大化状态）。`cmd/localbridge/rsrc_windows_{amd64,arm64,386}.syso` 在 `CGO_ENABLED=0` 下内嵌 `RT_GROUP_ICON`（ID `1`，含 16/24/32/48/64/128/256px 帧），同时驱动 `.exe` 图标、窗口/任务栏大/小图标（`IconId: 1` + `WM_SETICON`）及系统托盘图标（`LoadImageW` 配合 `IDI_APPLICATION` 回退）。

### 1.5 设备配对、传输与同步引擎（`internal/modules/device` / `transport` / `syncstore`）
- **设备配对与 Token 生命周期**：`POST /api/v1/devices/pair` 校验配置中的 `pairing_code`，发放 256-bit Peer Token；支持 `POST /api/v1/devices/{id}/token/rotate` 在 `token_overlap_ttl` 内平滑轮换，过期或被 `DELETE` 的对端立即失效。
- **注册表 v4 与 DPAPI**：Windows `auto`/`required` 模式下，`data/devices.json`（v4）仅保存 DPAPI 加密后的 `token_ciphertext` 与 `previous_token_ciphertext`。
- **同步任务（`syncstore`）**：为剪贴板出站投递记录 `Envelope` 与状态机（`pending -> delivering -> delivered / failed / canceled / expired`），受 `max_jobs`（默认 `1000`）与 `job_retention`（默认 `168h`）约束，通过 `/api/v1/sync/jobs` 提供只读查询。

### 1.6 插件管理中心与 AirDrop 隔空投送模块（`internal/modules/plugins` & `internal/modules/airdrop`）
- **插件注册、声明式配置与市场持久化（`data/plugins.json`）**：
  - `Store` 以 `0600` 权限原子替换持久化插件开关、排序索引（`order`）、使用计数（`usage_count`）、时间字段、配置（`config`）及市场设置 `MarketSettings`（`manifest_url`、`mirror_base`、`custom_sources`，默认指向 GitHub Releases `plugins-manifest.json`），支持损坏备份恢复与启停事务钩子回滚。
  - `PluginRecord` 声明 `runtime_kind`（`builtin` / `sidecar_service` / `sidecar_binary` / `external_app`）、`has_runtime`、`tags`、`license`、`runtime_spec`（`RuntimePackageSpec`）与声明式 `config_schema`（`[]PluginConfigField` 支持 `string`/`boolean`/`select`/`number` 与 `PluginConfigOption`，前端 `PluginsView` 可据其自动生成配置表单）。
  - **目录合并与兼容性检查**：`buildCatalog` 带 5 分钟 TTL 缓存拉取 `plugins-manifest.json`（`RuntimeManifest`：`schema_version: 1`、上限 `2 MiB`），与本地内置插件合并为 `CatalogEntry` 列表；`IsVersionCompatible` 按 semver 校验 `min_app_version`（`dev` 或空版本视为兼容），并由 `isNewerSemver` 计算 `update_available`。
- **可扩展运行时与下载/解压安全守卫（`plugins/runtime.go`）**：
  - 统一契约 `RuntimeManager` 定义 `PluginID`、`Status`、`StartDownload`、`ImportZip`、`Provision`、`Repair`、`Uninstall`；返回的 `RuntimeStatus` 经 `SanitizeDiagnosticText` 与 `sanitizeRuntimeStatus` 剥离宿主机盘符、UNC 路径、Unix 用户目录与 URL 内嵌凭据，绝不向前端/接口泄露本机绝对路径。
  - 通用二进制侧车（`RuntimeKindSidecarBinary`）可直接实例化 `GenericSidecarRuntimeManager`，在目标目录写入 `.localbridge-runtime.json` 跟踪版本/来源/SHA-256。
  - **远程与归档防护**：`validateRemoteURL` 与 `BuildMirroredURL` 强制要求原始地址与 `mirror_base` 均为 `https://`（仅测试模式允许 loopback HTTP），禁止内嵌凭据与 `mirror_base` 中的查询参数/片段，且重定向（最多 5 跳）每跳均校验 HTTPS；`DownloadAndVerifyFile` 流式落盘临时文件、限制最大字节（默认 `512 MiB`）并实时计算 SHA-256，校验通过后才原子提交；`ExtractZipSafely`（`ZipExtractOptions`：默认最多 `4096` 个条目、单文件 `512 MiB`、解压总计 `1 GiB`）先解至临时 staging 目录，拒绝 Zip-Slip 路径穿越、绝对路径/盘符路径、空字节、符号链接（`os.ModeSymlink` 与 Unix `S_IFLNK` `0120000`）及特殊文件。
- **AirDrop 运行时就地部署、共存与安全模型（`airdrop/runtime_manager.go`、`service_windows.go` & `app/airdrop_runtime_adapter.go`）**：
  - **状态机与诊断字段**：`RuntimeManager.Status` 按严格优先级裁决状态为 `incompatible` → `conflict` → `error` → `path_mismatch` → `ready` → `bundled_uninitialized` → `not_installed`；`airdrop.StatusSnapshot` 新增 `standalone_conflict`、`service_path_mismatch`、`runtime_managed`、`runtime_state`，与 `/api/v1/plugins/airdrop/runtime` 保持一致。
  - **路径验证与就地部署**：运行时默认部署于 `<exeDir>/plugins/airdrop`（并在需要升级运行中服务时先解压暂存到 `<DataDir>/staging/airdrop/ready`）。`ValidateInplaceInstallDir`（Go）与 `Test-SafeInstallPath`（PowerShell）均拒绝空路径、空字节、相对跳转 `..`、UNC 路径、磁盘根目录、符号链接及 NTFS 重解析点，并对 OneDrive 与可移动磁盘输出非致命警告。
  - **UAC 提权与 ACL 加固**：`runElevatedPowerShellScript` 通过 `ShellExecuteExW`（`"runas"`、`SW_HIDE`、`SEE_MASK_NOCLOSEPROCESS`）在无控制台 `-H=windowsgui` 环境下静默拉起管理员权限脚本，并读取 `%ProgramData%\LocalBridge\airdrop-install-error.txt` / `airdrop-uninstall-error.txt` 脱敏错误摘要（Windows PowerShell 5.1 启动时自动重置 `PSModulePath` 以确保 `Microsoft.PowerShell.Security` 与 `Cert:` 正常加载）。`install-airdrop.ps1` 执行四步：停服与进程清理 → 若有 `-StageDir` 则同步并借助 `MoveFileEx(..., MOVEFILE_DELAY_UNTIL_REBOOT)` 移开锁定 `.exe`，使用 `icacls` 加固目录 ACL（`SYSTEM` 与 `Administrators` `(OI)(CI)F`，`Users` 与 AppContainer `(OI)(CI)RX`）→ 签发本机自签名证书导入 `LocalMachine\Root` 与 `TrustedPublisher` 并签名 `winawdl_regproxy.*`（及可选 `nekodrop_winusb.cat`）入驱动库、按需配置 TAP 与入站作用域限 `fe80::/64` 的 `LocalBridge AirDrop` 防火墙规则 → 注册/更新 `NekoDropService` 并写入 `.localbridge-managed.json`（含 `appleid_variant`: `localbridge-patched` 或 `upstream`）。`uninstall-airdrop.ps1` 在执行 `restore.ps1` 还卡、删服务、清驱动与证书、删防火墙规则与 `.localbridge-managed.json` 后调用 `icacls /reset /T /C /Q` 恢复权限，并在 `-DeleteFiles` 时经 `Test-AirDropRuntimeDir` 与 `Remove-SafeRuntimeTree`（逐层拒绝重解析点）安全删除目录。
  - **外部 NekoDrop 共存与冲突保护**：若 `NekoDropService` 已注册且二进制位于插件托管目录之外，状态记为 `source: "external_nekodrop"` 并直接复用；未传 `force_takeover=true` / `-ForceTakeover` 时拒绝覆写接管（`409 ErrTakeoverRequired`），未传 `force=true` / `-Force` 时拒绝卸载（`409 ErrProtectedExternalService`）。若探测到独立版 `nekodrop.exe` 进程正在运行，立即置 `conflict`（`409 ErrRuntimeConflict`）并禁用部署/修复/卸载按钮以防冲突。
- **AirDrop Sidecar 传输、始终监听、Apple 证书身份与并发 Wi-Fi 控制**：Windows 上通过 `golang.org/x/sys/windows` 连接 `\\.\pipe\nekodrop` JSON-lines 控制管道查询状态/硬件网卡列表/Wi-Fi 列表（`status` / `cards`）、切换按需或并发模式（`ondemand` / `concurrent`）并触发 `wake`；启用 AirDrop 插件默认自动进入**持续监听模式**（不再设置 10 分钟定时过期，支持在工作区顶部手动「暂停/开启监听」，按需模式暂停即还卡、并发模式暂停仅停止监听而保持 Wi-Fi）；支持通过 `appleid` 身份管理器自动复用 `%LOCALAPPDATA%\nekodrop\appleid\identity` 已有证书、调用 `appleid.exe --json` 进行 Apple ID 登录（含双重验证与 `--refresh` / `--contacts` 续期，密码与验证码仅内存透传不落盘不打日志）、从 Mac 校验并原子导入 `certificate.pem`/`key.pem`/`validation_record.cms` 及 `.vcf` 通讯录哈希，在激活且选择 `contacts` / `everyone` 模式时向 `engine.py` 注入 `NEKODROP_IDENTITY` 与 `NEKODROP_RECEIVE`；内置 5 类设备识别（`iphone`/`ipad`/`mac`/`android`/`other`）与空间雷达 3D 磨砂玻璃图标；并发模式下支持通过 `wifi-scan` / `wifi-connect` / `wifi-disconnect` / `wifi-forget` / `wifi-auto` 管理 Wi-Fi（密码仅通过本地命名管道透传给 `NekoDropService`，绝不落盘或打印日志）；前端上传支持基于 `MultipartReader` 与 `64 KiB` `sync.Pool` 的流式暂存，接收请求严格执行文件名单段清洗（拒绝 `..`、分隔符、控制字符及 Windows 保留设备名）与 `receive_dir` 防穿越校验；关闭插件、点击重置或服务停止时执行三层网卡驱动归还（管道 `stop` + `client-quit`、`NekoDropService.exe --give-back`、`restore.ps1`）。

---

## 2. HTTP API 与 CLI 契约

默认监听地址：`http://<windows-ip>:38899`（启用 `server.tls_enabled: true` 时仅监听 `https://<windows-ip>:38899`）。

### 2.1 系统与管理接口

| 方法与路径 | 说明 | 认证边界 |
| --- | --- | --- |
| `GET /api/v1/system/health` | 返回服务状态、品牌名、UTC 时间与 `request_id` | 免认证（便于本地探活） |
| `GET /api/v1/system/brand` | 返回当前生效的解耦品牌元数据（`brand.json` / `ldflags`） | 免认证只读 |
| `GET /api/v1/system/service` | 查询统一 Windows 权限服务（`PrismDockService`）安装/运行态、以 Windows SCM 为准的启动策略（`auto`/`on_demand`）与托管插件列表 | 仅本机回环或已认证 |
| `POST /api/v1/system/service/{install\|uninstall\|start\|stop}`、`PUT .../mode` | 注册/卸载/启停统一权限服务或切换启动策略（安装一次后所有受信任插件提权与维护脚本优先经由服务免 UAC 执行，未启用时自动回退至加固 UAC 提权） | 仅本机回环或已认证 |
| `GET /api/v1/system/capabilities` | 返回服务版本、传输 `scheme`、叶证书指纹及能力列表 | 启用认证时需 Bearer/Peer Token |
| `GET /api/v1/system/config` | 返回脱敏后的生效配置 JSON 与来源信息 | 仅本机回环或管理 Token（拒绝 Peer Token） |
| `GET /api/v1/settings` | 读取当前设置、未保存标记及局域网地址候选（`SettingsView`） | 同上（文件/设置管理边界） |
| `PUT /api/v1/settings` | 事务性更新设置、同步 Windows 原生集成并持久化供下次启动 | 同上 |
| `POST /api/v1/settings/reset` | 恢复默认设置、同步原生集成并持久化 | 同上 |
| `PUT /api/v1/settings/runtime` | 仅在当前运行时立即生效并同步原生集成（不写盘） | 同上 |
| `POST /api/v1/settings/runtime/reset` | 将默认设置仅应用到当前运行时（不写盘） | 同上 |
| `POST /api/v1/settings/runtime/discard` | 放弃未保存改动，回退运行时与原生集成至上次保存快照 | 同上 |

### 2.2 剪贴板与设备同步接口

| 方法与路径 | 说明 | 认证边界 |
| --- | --- | --- |
| `POST /api/v1/clipboard` | 接收 JSON（`content`/`text`）或 `text/plain` 文本，写入本地剪贴板并返回 `accepted` | 启用认证时需 Bearer/Peer Token（回环不豁免） |
| `GET /api/v1/clipboard/latest` | 获取内存中最新的剪贴板文本条目（为空返回 `404`） | 启用认证时需 Bearer/Peer Token（回环不豁免） |
| `GET /api/v1/clipboard/status` | 返回剪贴板模块启用状态与是否有最新条目（不含正文） | 本机回环免认证只读访问；非回环启用认证时需 Bearer/Peer Token |
| `GET /api/v1/devices` / `GET /api/v1/devices/{id}` | 查询本地设备信息与已配对对端元数据（不含 Token） | 启用认证时需 Bearer/Peer Token |
| `GET /api/v1/devices/discovered` | 查询 UDP 局域网发现的临时可达节点（不代表已信任） | 启用认证时需 Bearer/Peer Token |
| `POST /api/v1/devices/pair` | 使用 `pairing_code` 显式配对对端，单次返回 Peer Token | 启用认证时需 Bearer/Peer Token（另校验配对码） |
| `POST /api/v1/devices/{id}/token/rotate` | 轮换目标对端 Token，旧 Token 在重叠期内保持有效 | 启用认证时需管理 Token 或该设备自身有效 Token（未启用认证时支持本机回环） |
| `DELETE /api/v1/devices/{id}` | 撤销并删除指定对端 | 启用认证时需 Bearer/Peer Token |
| `GET /api/v1/sync/jobs` / `GET /api/v1/sync/jobs/{id}` | 只读查询同步任务列表（`limit` 范围 `1..1000`）与详情 | 启用认证时需 Bearer/Peer Token |

### 2.3 文件管理与公开能力接口

| 分类 | 方法与路径 | 说明 |
| --- | --- | --- |
| 分享管理 | `GET /api/v1/files/shares`、`POST /api/v1/files/shares` | 列出或基于本地路径创建分享会话（隐藏本地路径） |
| 浏览器分享 | `POST /api/v1/files/browser-shares` | 接收 multipart `files` 上传到 `share_dir` 并创建分享 |
| 会话查询/删除 | `GET/DELETE /api/v1/files/shares/{id}`、`DELETE /api/v1/files/shares` | 查询、单条删除或清空全部活跃分享并失效对应 Token |
| 分享二维码 | `GET /api/v1/files/shares/{id}/qr`、`/qr.png` | 返回渲染无关 QR JSON 契约或 `256x256` 离线 PNG |
| 接收入口管理 | `GET/POST /api/v1/files/receivers`、`POST .../ensure`、`GET .../active` | 创建或复用全局活跃接收器；`/active/qr` 与 `/active/qr.png` 返回对应二维码 |
| 接收记录与审批 | `GET /api/v1/files/events`、`GET /api/v1/files/receives`、`DELETE .../receives`、`DELETE .../receives/{id}`、`POST /api/v1/files/uploads/{uploadID}/approve\|reject` | SSE 实时推送接收/上传状态变更；列出接收记录；一键清空全部接收/上传记录（保留磁盘已完成文件）；删除单条记录与对应文件；批准或拒绝 `pending` 状态的待上传文件 |
| 公开分享页面 | `GET /share/{token}`、`GET /share/{token}/metadata` | 移动端分享页 HTML 与快捷指令友好的 JSON 元数据 |
| 公开文件下载 | `GET/HEAD /share/{token}/files/{fileID}` | 支持 `Range` 断点续传的流式文件下载，附带 `X-Content-SHA256` |
| 公开上传页面 | `GET /receive/{token}`、`GET /receive/{token}/metadata` | 移动端多文件选择上传页面与元信息 |
| 断点上传协议 | `POST /receive/{token}/uploads`、`GET/PUT /receive/{token}/uploads/{uploadID}` | 创建上传任务、查询已落盘 `received_bytes`/状态、按 `Content-Range` 分片上传 |

- **本机回环与文件/扩展管理权限边界**：
  - 即使 `security.auth_enabled` 为 `false`，`/api/v1/files/*`、`/api/v1/settings*`、`/api/v1/plugins*` 与 `/api/v1/airdrop/*` 仍只允许本机回环请求，拒绝未认证的局域网直接管理调用（返回 `403`）；启用认证后非回环访问需携带有效 Bearer/Peer Token。
- `-share <file> [file...]`：Explorer 右键局域网文件分享入口，校验普通非符号链接文件后优先交由已运行实例创建分享。
- `-airdrop-send <file> [file...]`：Explorer 右键 AirDrop 隔空投送入口（与 `-share` 互斥），校验普通非符号链接文件后优先交由已运行实例暂存并打开 `#airdrop`。

### 2.5 插件管理与 AirDrop 接口

| 方法与路径 | 说明 | 认证边界 |
| --- | --- | --- |
| `GET /api/v1/plugins?sort=...` | 列出插件，支持 `custom` / `usage` / `added_at` / `updated_at` 排序 | 本机回环或已认证 |
| `PUT /api/v1/plugins/order` | 保存拖拽自定义排序（`{"order":[...]}`） | 本机回环或已认证 |
| `POST /api/v1/plugins/{id}/toggle` | 启停插件（关闭 AirDrop 立即触发驱动归还） | 本机回环或已认证 |
| `PUT /api/v1/plugins/{id}/config` | 校验并持久化插件配置并即时应用 | 本机回环或已认证 |
| `POST /api/v1/plugins/{id}/config/reset` | 恢复插件默认配置 | 本机回环或已认证 |
| `POST /api/v1/plugins/{id}/usage` | 递增插件使用次数 | 本机回环或已认证 |
| `GET /api/v1/plugins/market/settings` | 读取插件市场配置（`manifest_url`、`mirror_base`、`custom_sources`） | 本机回环或已认证 |
| `PUT /api/v1/plugins/market/settings` | 校验 HTTPS 协议并原子更新插件市场配置，同时清空目录缓存 | 本机回环或已认证 |
| `GET /api/v1/plugins/catalog` | 获取合并后的插件目录（`CatalogResponse`，带 5 分钟缓存；支持 `?refresh=1\|true` 强制刷新） | 本机回环或已认证 |
| `POST /api/v1/plugins/catalog/refresh` | 强制从远端 `manifest_url` 刷新插件目录并返回合并快照 | 本机回环或已认证 |
| `GET /api/v1/plugins/{id}/runtime` | 查询指定插件脱敏后的 `RuntimeStatus`（含进度、服务状态、冲突与权限按钮标记） | 本机回环或已认证 |
| `POST /api/v1/plugins/{id}/runtime/download` | 异步下载并流式校验 SHA-256 与安全解压运行时包（支持覆盖 `manifest_url` / `mirror_base` / `download_url` / `expected_sha256`，返回 `202`） | 本机回环或已认证 |
| `POST /api/v1/plugins/{id}/runtime/import` | 通过 `multipart/form-data`（字段 `file` 上限 `512 MiB`、可选 `expected_sha256`）导入本地运行时 ZIP | 本机回环或已认证 |
| `POST /api/v1/plugins/{id}/runtime/provision` | 提权初始化或应用已暂存升级（`{"force_takeover": bool}`；存在外部服务且未确认时返回 `409`） | 本机回环或已认证 |
| `POST /api/v1/plugins/{id}/runtime/repair` | 提权修复服务二进制路径失配、自签名驱动证书与防火墙规则 | 本机回环或已认证 |
| `POST /api/v1/plugins/{id}/runtime/start-service` | 启动已安装但停止的系统服务（`sidecar_service` 插件；标准用户权限不足时自动触发 UAC 提权启动并重连管道） | 本机回环或已认证 |
| `POST /api/v1/plugins/{id}/runtime/uninstall` | 还卡并提权卸载服务/驱动/证书/防火墙规则并重置 ACL（`{"delete_files": bool, "force": bool}`；外部服务未传 `force` 返回 `409`） | 本机回环或已认证 |
| `GET /api/v1/airdrop/status` / `cards` | 查询驱动状态、网卡候选、持续监听状态、并发 Wi-Fi 状态/列表（`wifi_ssid`/`wifi_networks`/`wifi_known_networks`）、运行时诊断字段（`standalone_conflict`/`service_path_mismatch`/`runtime_managed`/`runtime_state`）、设备与传输队列 | 本机回环或已认证 |
| `GET /api/v1/airdrop/events` | SSE 实时推送 AirDrop 状态与接收审批变更 | 本机回环或已认证 |
| `POST /api/v1/airdrop/discoverable` | 切换 `everyone`（`duration_seconds <= 0` 为持续监听）或 `off`（暂停监听；按需模式同步还卡） | 本机回环或已认证 |
| `POST /api/v1/airdrop/mode` | 立即切换无线模式（`ondemand` / `concurrent`）并持久化到插件配置 | 本机回环或已认证 |
| `POST /api/v1/airdrop/identity/mode` | 切换 `apple_id_enabled` 与 `receive_mode`（`everyone` / `contacts`），未配置证书开启时返回 `409` | 本机回环或已认证 |
| `POST /api/v1/airdrop/identity/signin` / `code` / `cancel` | 通过 `appleid.exe --json` 登录 Apple ID（支持 `region`: `cn`/`global`、`country_code`、`client_profile` 兼容标识）、提交双重验证码或取消登录（凭据仅内存透传） | 本机回环或已认证 |
| `POST /api/v1/airdrop/identity/refresh` / `signout` | 刷新 Apple ID 证书与通讯录，或删除本机证书身份（保留 `%LOCALAPPDATA%\WirDrop\icloud` 缓存） | 本机回环或已认证 |
| `POST /api/v1/airdrop/identity/import-mac` / `import-contacts` | 校验并原子导入 Mac 导出的 `certificate.pem`/`key.pem`/`validation_record.cms` 与 `.vcf` 通讯录哈希 | 本机回环或已认证 |
| `POST /api/v1/airdrop/wifi/scan` | 并发模式下触发附近 Wi-Fi 扫描（`wifi-scan`） | 本机回环或已认证 |
| `POST /api/v1/airdrop/wifi/connect` | 并发模式下连接指定 Wi-Fi（`ssid`/`password`/`auto`/`hidden`，密码仅透传管道不落盘、不打日志） | 本机回环或已认证 |
| `POST /api/v1/airdrop/wifi/disconnect` | 并发模式下断开当前 Wi-Fi 连接 | 本机回环或已认证 |
| `POST /api/v1/airdrop/wifi/forget` | 并发模式下忘记已保存的 Wi-Fi 网络 | 本机回环或已认证 |
| `POST /api/v1/airdrop/wifi/auto` | 并发模式下切换指定 Wi-Fi 的自动连接开关 | 本机回环或已认证 |
| `POST /api/v1/airdrop/send` | JSON（`peer_id` + `paths`/`file_ids`）或流式 `multipart/form-data` 投送文件 | 本机回环或已认证 |
| `POST/DELETE /api/v1/airdrop/queue` | 从 CLI/Explorer 暂存或清空待发送文件清单（响应不暴露宿主机绝对路径） | 本机回环或已认证 |
| `POST /api/v1/airdrop/receive/{id}/decision` | 审批或拒绝待接收 AirDrop 文件（`accept` / `decline`） | 本机回环或已认证 |
| `POST /api/v1/airdrop/reset` | 立即停止 AirDrop 并强制执行三层网卡 OEM 驱动还原 | 本机回环或已认证 |
| `GET /api/v1/procbridge/status` | 聚合查询 ProcBridge 侧车在线态、WinDivert 驱动/提权状态、规则、上游与实时连接（路径脱敏、空切片 `[]`） | 本机回环或已认证 |
| `POST /api/v1/procbridge/sidecar/{start\|stop}` | 按需拉起（支持 `elevate: true` UAC 提权）或通过 `POST /api/v1/shutdown` 优雅关闭 ProcBridge 侧车 | 本机回环或已认证 |
| `POST /api/v1/procbridge/engine/{start\|stop\|reload\|elevate}` | 启停/热重载 WinDivert 拦截引擎或提权重启侧车 | 本机回环或已认证 |
| `GET/POST/PUT/DELETE /api/v1/procbridge/{rules\|upstreams}` | 代理管理 ProcBridge 进程规则、上游列表及 `POST .../upstreams/{id}/test` 连通性测速 | 本机回环或已认证 |
| `GET /api/v1/procbridge/{processes\|connections}` | 获取脱敏本机运行进程列表（仅 PID/进程名）与实时代理连接快照 | 本机回环或已认证 |

---

## 3. 配置 Schema、构建与运维

### 3.1 配置 Schema v1 核心项（参照 `configs/config.example.yaml`）

| 节 | 关键字段与默认值 | 说明 |
| --- | --- | --- |
| 根键 | `version: 1` | 必填 Schema 版本；缺失或 `0` 仅内存迁移，未来版本与未知字段直接拒绝 |
| `server` | `host: "0.0.0.0"`, `port: 38899`, `tls_enabled: false` | 启用 TLS 需同时提供 `tls_cert_file` 与 `tls_key_file`，最低 TLS 1.2 |
| `security` | `credential_protection: auto`, `auth_enabled: false`, `peer_token_ttl: 720h`, `token_overlap_ttl: 10m` | 推荐开启 `auth_enabled: true` 并使用 `bearer_token_ref` / `pairing_code_ref` 引用 DPAPI 存储；`required` 拒绝内联密钥 |
| `discovery` | `enabled: false`, `port: 8898`, `announce_interval: 10s` | 可选 UDP 局域网发现开关 |
| `sync` | `enabled: true`, `store_path: "data/sync-jobs.json"`, `max_jobs: 1000`, `job_retention: 168h` | 同步任务存储与保留策略 |
| `clipboard` | `enabled: true`, `max_text_bytes: 1048576`, `watch_interval: 300ms` | 剪贴板文本上限与轮询周期 |
| `files` | `enabled: true`, `share_dir: "data/shared"`, `receive_dir: "data/received"`, `max_file_bytes: 2GiB`, `max_total_bytes: 4GiB`, `max_files_per_share: 100`, `share_ttl: 24h`, `upload_ttl: 24h` | 文件分享/接收目录、单文件与总配额、有效期控制 |
| `settings` | `store_path: "data/settings.json"` | GUI 与 Windows 原生集成偏好持久化路径 |
| `logging` | `level: "info"`, `format: "pretty"` | 日志级别（`debug`/`info`/`warn`/`error`）与格式（`pretty`/`text`/`json`）；仓库附带 `config.dev.yaml`（`info`/`pretty`）与 `config.release.yaml`（`warn`/`text`） |

### 3.2 官方构建、测试与发布工作流

所有官方脚本位于 `scripts/` 目录，不依赖当前工作目录；由于预构建后的 `internal/web/static/` 随仓库提交，纯 Go 测试（`scripts/test.ps1` / `go test ./...`）与直接 `go build` 均可在无 Node.js 环境下离线运行。完整构建脚本会自动先编译 `web/` 前端至 `internal/web/static/` 再执行 Go 测试、静态检查与二进制构建（任意步骤失败均返回非零退出码）：

```powershell
# 1. 运行全量 Go 测试（离线可用，使用仓库内嵌的 internal/web/static/）
powershell -ExecutionPolicy Bypass -File .\scripts\test.ps1

# 2. 前端类型检查、静态构建与 Vitest 单元测试（修改 web/ 时）
npm run build --prefix web
npm test --prefix web

# 3. 静态检查（gofmt + go vet）
powershell -ExecutionPolicy Bypass -File .\scripts\lint.ps1

# 4. 完整构建：构建 web/ -> internal/web/static/ + Go 测试 + go vet + 构建 Windows 控制台 Dev 可执行文件（默认 dist\localbridge.exe；可加 -HideConsole 隐藏终端）
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1

# 5. 前台运行并观察日志（仓库模式按 config.yaml -> config.dev.yaml -> config.example.yaml 查找配置）
powershell -ExecutionPolicy Bypass -File .\scripts\run.ps1

# 6. 构建正式发布包（从环境变量 LOCALBRIDGE_VERSION / VERSION 读取版本，默认一次构建 Lite 版 + 独立插件包 + Full 完整版 + plugins-manifest.json；也可传 -Version / -LiteOnly 覆盖）
$env:LOCALBRIDGE_VERSION = "v0.4.0"
$env:LOCALBRIDGE_AIRDROP_RUNTIME_SOURCE = "D:\Tools\nekodrop" # 若 dist/ 已有插件 ZIP 也可省略自动复用
powershell -ExecutionPolicy Bypass -File .\scripts\release.ps1

# 7. 仅构建 Lite 轻量版（纯 MIT，不含插件运行时）
powershell -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Version v0.4.0 -LiteOnly

# 8. 可选：独立裁剪并打包 AirDrop 运行时插件 ZIP（支持 -SourceDir / -UpstreamZip / -UpstreamSetupExe，可选 -AppleIDOverrideDir；内含 NekoDropService --selftest 与脚本 -SelfTest 验证）
powershell -ExecutionPolicy Bypass -File .\scripts\bundle-airdrop-runtime.ps1 -RuntimeVersion v0.4.0 -UpstreamZip .\nekodrop.zip

# 9. 可选：从 assets/icons/localbridge-512.png 重新生成多尺寸 ICO、Web Favicon 与多架构 .syso 图标资源
go run .\scripts\gen_icons.go
```

> **双轨发行流水线说明（`scripts/bundle-airdrop-runtime.ps1` & `scripts/release.ps1`）**：
> - `bundle-airdrop-runtime.ps1` 自动剥离上游 NekoDrop 仅桌面端资源（`nekodrop.exe` / WPF DLL / `.msix` / `quickshare` / `huaweishare` / 本地化卫星 DLL / 遗留证书），注入 `scripts/airdrop/` 下的提权与恢复脚本，生成 `manifest.json`（含 `appleid_variant`: `localbridge-patched` 或 `upstream`）与 `THIRD_PARTY_NOTICES.md`，在 Windows 宿主机运行 `NekoDropService.exe --selftest` 并对 `install-airdrop.ps1`、`uninstall-airdrop.ps1`、`restore.ps1` 执行 `-SelfTest` 后打包为 `dist/localbridge-plugin-airdrop-<RuntimeVersion>-win-x64.zip`（附 `.sha256`）。
> - `release.ps1` 支持从环境变量读取 `LOCALBRIDGE_VERSION`（或 `VERSION`）、`LOCALBRIDGE_AIRDROP_RUNTIME_SOURCE`（或 `AIRDROP_RUNTIME_SOURCE`）、`LOCALBRIDGE_AIRDROP_PLUGIN_ZIP`（或 `AIRDROP_PLUGIN_ZIP`）、`LOCALBRIDGE_AIRDROP_RUNTIME_VERSION`、`LOCALBRIDGE_APPLEID_OVERRIDE_DIR`、`LOCALBRIDGE_RELEASE_BASE_URL`（命令行参数优先）。默认同时构建三类正式产物：**Lite 版**（`localbridge-<Version>.zip` + `.sha256`，仅含主程序与文档）、**独立插件包**（`localbridge-plugin-airdrop-<RuntimeVersion>-win-x64.zip` + `.sha256` + `dist/plugins-manifest.json`）以及 **Full 完整版**（`localbridge-<Version>-full.zip` + `.sha256`，完整包含 `localbridge.exe` 等 Lite 全部文件与当前支持的全部插件运行时 `plugins/airdrop/` 及 `THIRD_PARTY_NOTICES.md`，解压运行即可使用全部功能）；传入 `-LiteOnly` 可仅构建 Lite 版。

> **跨平台构建脚本（`scripts/build.sh`）**：在 POSIX 环境中，当存在 `web/package.json` 且系统可用 `npm` 时自动安装依赖（缺失 `web/node_modules` 时优先 `npm ci`）并执行 `npm run build` 更新 `internal/web/static/`，随后依次执行 `go test ./...`、`go vet ./...` 与 `go build` 输出至 `dist/localbridge`；Windows 下的 `scripts/build.ps1` 存在 `web/package.json` 时要求 `npm` 可用以确保发行产物与前端源码严格一致。

### 3.3 运行时内存控制与部署安全运维要点
1. **默认 `GOMEMLIMIT` 行为**：`cmd/localbridge/main.go` 启动时通过 `applyDefaultGoMemLimit` 检查环境变量 `GOMEMLIMIT`；若未设置或为空白字符串，自动调用 `debug.SetMemoryLimit(64 << 20)`（设为 `64 MiB`）以收紧后台常驻 Go 堆内存占用；若环境显式设置了非空 `GOMEMLIMIT`，则完全尊重外部配置不予覆盖。
2. **防火墙仅放行 Private 配置文件**：
   ```powershell
   New-NetFirewallRule -DisplayName "LocalBridge (Private LAN)" `
     -Direction Inbound -Action Allow -Protocol TCP -LocalPort 38899 -Profile Private
   ```
   严禁为 Public 配置文件放行端口，也不要在路由器映射到公网。
3. **凭据写入示例（Windows DPAPI）**：
   ```powershell
   "long-random-management-token" | .\dist\localbridge.exe -config .\configs\config.yaml -credential-action set -credential-name management
   "local-pairing-code" | .\dist\localbridge.exe -config .\configs\config.yaml -credential-action set -credential-name pairing
   ```
   配置中设置 `bearer_token_ref: management`、`pairing_code_ref: pairing` 并清空内联字段，运行 `-check-config` 确认无误后启动。
4. **排障与回滚**：
   - 使用 `-support-bundle .\support.zip` 收集脱敏诊断包（绝不覆盖同名文件）。
   - 回滚版本只需停止进程、替换为上一版 `localbridge.exe` 并使用同一配置文件重启。
