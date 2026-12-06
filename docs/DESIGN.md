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
  - 通过 `src/registry.ts` 中的懒加载 `ToolModule` 插件注册表与精简 `ToolViewProps`（配合 `App.tsx` 薄壳引导）按需加载三大自治业务模块：
    - **文件传输**（`FileTransferView`，`file-transfer`）：聚合**文件分享**（`#shares`）与**接收记录**（`#receives`）两个子视图，自行管理分享/接收/SSE 状态并同步待审批数量角标；
    - **剪贴板**（`ClipboardView`，`clipboard`）：仅通过 `GET /api/v1/clipboard/status` 只读查询模块状态，并展示当前局域网基准地址与 iPhone 快捷指令 Push/Pull 端点，绝不请求或展示剪贴板正文；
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
- **设置模型（`Settings` v1）**：包含 `auto_start`、`minimize_to_tray`、`tray_memory_mode`、`explorer_context_menu`、`auto_accept`、`notification_sound`、`send_sound`、`receive_sound`、`lan_address`；默认 `tray_memory_mode` 为 `"delayed_release"` 并开启 `notification_sound`、`send_sound`、`receive_sound`。读取接口返回 `SettingsView`，附带 `has_unsaved_changes` 标记以及动态探测的可用局域网网卡候选列表与基准 URL。
  - **`tray_memory_mode` 契约与校验**：合法枚举值为 `"hide"`（仅隐藏窗口，常驻内存）、`"delayed_release"`（默认，隐藏 60 秒后释放 WebView2）与 `"immediate_release"`（隐藏时立即释放）。为兼容历史 `settings.json` 与省略该字段的 JSON 请求，加载或解码时缺失/空字符串会自动归一化为 `"delayed_release"`（`NormalizeTrayMemoryMode`）；若请求体传入非空非法值，HTTP 接口（`PUT /api/v1/settings`、`PUT /api/v1/settings/runtime`）返回 `400 Bad Request`，磁盘文件含非法值时触发损坏恢复并备份原文件；该字段全程支持 `Set`、`Apply`、`ApplyDefaults`、`Discard` 与 `Reset` 事务生命周期。
- **即时生效与持久化分离**：GUI 中的开关、托盘内存模式、分享地址与“恢复默认”操作会先通过运行时接口立即生效于当前进程与系统集成（不改写 `data/settings.json`），支持随时“放弃未保存更改”回退；点击“保存设置”才以 `0600` 权限原子替换 `data/settings.json` 供下次启动生效。若存在未保存改动且进程优雅退出，原生模块会自动将 HKCU 注册表恢复为上次保存快照；若遭遇异常退出，下次启动加载 `data/settings.json` 时会重新初始化同步一次。
- **存储韧性**：以 `0600` 权限原子替换 `data/settings.json`；若发现损坏、超大或不支持的未来版本，先将原文件备份至私有诊断文件再原子写入默认值，普通 I/O 错误直接失败。
- **事务性原生同步**：更新或应用设置时，按顺序串行执行 Windows 注册表同步与托盘内存策略同步（`trayMemoryManager.SetMode`）等外部 applier；任一步骤失败时按逆序回滚已应用的原生改动，未提交前绝不改写持久化文件或通知监听器。
- **Windows 桌面能力**：
  - **开机自启与右键菜单**：仅写入当前用户 `HKCU` 注册表（无需管理员权限），右键菜单名称为 `通过 LocalBridge 分享`，命令带引号以支持空格与中文/Unicode 路径。
  - **单实例分享交接**：使用按监听端口隔离的 Windows 命名内核对象实现单实例租约；右键多选触发新进程时，优先通过回环 `POST /api/v1/files/shares`（携带稳定幂等键）把整批文件交给运行中实例，超时或失败再自行接管启动。
  - **WebView2 无边框宿主、托盘内存回收与图标**：纯 Go `go-webview2` 窗口仅导航至本地 `/app/` 来源；通过 `WM_NCCALCSIZE`、`WM_NCHITTEST`、Windows 11 `DWMWA_WINDOW_CORNER_PREFERENCE` 与 `DwmExtendFrameIntoClientArea` 移除系统原生标题栏并保留圆角、DWM 阴影、Aero Snap 与四边/四角缩放；通过 `Bind`/`Init`/`Eval` 仅暴露窗口最小化、最大化/还原、关闭、拖拽、顶边缩放与最大化状态同步（不暴露任何文件或凭据能力）；开启 `minimize_to_tray` 时关闭按钮与系统关闭消息统一拦截隐藏至托盘并记录 `windowBounds`（位置、尺寸与最大化状态），由 `trayMemoryManager` 按 `tray_memory_mode` 决定常驻、延迟 60s 释放或立即释放 WebView2（`windowsHost.Release()` 释放渲染实例时屏蔽 `onClosed`/`OnExit`，不退出服务与托盘；延迟期间或释放后再次从托盘打开时取消定时器或重建 WebView2，并恢复原 URL 与窗口几何/最大化状态）。`cmd/localbridge/rsrc_windows_{amd64,arm64,386}.syso` 在 `CGO_ENABLED=0` 下内嵌 `RT_GROUP_ICON`（ID `1`，含 16/24/32/48/64/128/256px 帧），同时驱动 `.exe` 图标、窗口/任务栏大/小图标（`IconId: 1` + `WM_SETICON`）及系统托盘图标（`LoadImageW` 配合 `IDI_APPLICATION` 回退）。

### 1.5 设备配对、传输与同步引擎（`internal/modules/device` / `transport` / `syncstore`）
- **设备配对与 Token 生命周期**：`POST /api/v1/devices/pair` 校验配置中的 `pairing_code`，发放 256-bit Peer Token；支持 `POST /api/v1/devices/{id}/token/rotate` 在 `token_overlap_ttl` 内平滑轮换，过期或被 `DELETE` 的对端立即失效。
- **注册表 v4 与 DPAPI**：Windows `auto`/`required` 模式下，`data/devices.json`（v4）仅保存 DPAPI 加密后的 `token_ciphertext` 与 `previous_token_ciphertext`。
- **同步任务（`syncstore`）**：为剪贴板出站投递记录 `Envelope` 与状态机（`pending -> delivering -> delivered / failed / canceled / expired`），受 `max_jobs`（默认 `1000`）与 `job_retention`（默认 `168h`）约束，通过 `/api/v1/sync/jobs` 提供只读查询。

---

## 2. HTTP API 与 CLI 契约

默认监听地址：`http://<windows-ip>:38899`（启用 `server.tls_enabled: true` 时仅监听 `https://<windows-ip>:38899`）。

### 2.1 系统与管理接口

| 方法与路径 | 说明 | 认证边界 |
| --- | --- | --- |
| `GET /api/v1/system/health` | 返回服务状态、UTC 时间与 `request_id` | 免认证（便于本地探活） |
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

> **本机回环与文件管理权限边界**：
> - 即使 `security.auth_enabled` 为 `false`，`/api/v1/files/*` 与 `/api/v1/settings*` 仍只允许本机回环请求，拒绝未认证的局域网直接管理调用（返回 `403`）；启用认证后非回环访问需携带管理 Bearer Token 或已配对 Peer Token（部分仅管理方接口拒绝 Peer Token）。
> - 当 `security.auth_enabled` 为 `true` 时，服务认证层（`isLocalManagementPath`）仅对本机回环请求放行 `/`、`/favicon.ico`、`/app`、`/app/*`、`/api/v1/files/*`、`/api/v1/settings*` 与只读 `GET /api/v1/clipboard/status`；`GET /api/v1/clipboard/latest` 与 `POST /api/v1/clipboard`（以及任意非回环对 `/api/v1/clipboard/status` 的访问）仍严格要求有效 Bearer/Peer Token（缺失或无效返回 `401`）。

### 2.4 CLI 参数契约

- `-config <path>`：指定 YAML 配置文件（未显式传参时依次探测 `<exe同目录>/config.yaml` → `./config.yaml` → `configs/config.yaml`，均不存在时回退内建默认值）。
- `-version`：打印版本号并退出。
- `-check-config`：严格校验配置并输出脱敏后的生效配置 JSON 后退出，不启动服务或 GUI。
- `-credential-action set|delete|status -credential-name <name>`：通过隐藏终端输入或 stdin 写入/管理 DPAPI 保护的秘密（绝不通过命令行参数传密钥），操作完成后退出。
- `-support-bundle <dest.zip>`：生成不覆盖已有文件的只读排障支持包（仅含脱敏配置、运行时与状态元数据）并退出。
- `-share <file> [file...]`：Explorer 右键多文件分享入口，校验普通非符号链接文件后优先交由已运行实例创建分享。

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

# 6. 构建干净发行包（自动以 -HideConsole 无终端模式构建，打包 configs/config.release.yaml 为 config.yaml，含白名单校验、ZIP 压缩与 .sha256 校验文件）
powershell -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Version v0.2.0

# 7. 可选：从 assets/icons/localbridge-512.png 重新生成多尺寸 ICO、Web Favicon 与多架构 .syso 图标资源
go run .\scripts\gen_icons.go
```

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
