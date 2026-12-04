# LocalBridge 详细设计

> 本文档依据当前源码与 [config.example.yaml](../configs/config.example.yaml) 校对整理，覆盖核心模块实现细节、HTTP API 与 CLI 契约、配置 Schema 以及构建/部署/发布流程。

---

## 1. 核心模块详细设计

### 1.1 剪贴板模块（`internal/modules/clipboard`）
- **数据模型**：Phase 1 专注于 UTF-8 文本，单条项目包含 `id`、`type`（`text`）、`mime_type`（`text/plain`）、`content`、`hash`（小写 SHA-256）、`device_id`、`source`（`local`/`remote`）与 `created_at`（RFC 3339 UTC）。最新项目仅驻留内存，不持久化历史文件。
- **去重与防回环**：
  - 远端推送（`POST /api/v1/clipboard`）校验长度上限（默认 `1048576` 字节）与 SHA-256；若与当前 `latest` 一致，返回 `accepted: false` 且不重复写入系统剪贴板。
  - 写入 Windows 剪贴板时将哈希登记至短时抑制表，防止本地 Win32 序列号监听器将刚写入的远端文本误判为本地新复制而触发 `clipboard.changed` 事件回环。
- **Windows 适配器**：通过 `platform_windows.go` 轮询 Win32 剪贴板序列号（默认间隔 `300ms`）；非 Windows 平台编译 `platform_other.go` 空操作适配器以支持跨平台 CI 测试。

### 1.2 文件分享与接收模块（`internal/modules/files`）
- **分享会话（Share Session）**：
  - 一次文件选择/拖拽操作（或 Explorer 单次多选）生成一条逻辑 `Share` 会话，会话拥有独立 `id` 与 256-bit 随机能力 `token`。
  - 通过本地选择器/Explorer 传入的文件路径只保存在私有存储 `storedFile.SourcePath`，接口对外返回的 `File` 仅含 `id`、`name`、`size`、`mime_type`、`sha256`；浏览器上传（`POST /api/v1/files/browser-shares`）则将 multipart 内容写入受控 `files.share_dir` 并标记 `owned: true`，删除或过期清理时同步清理归属文件。
  - 所有接口支持 `Idempotency-Key`（或请求体 `idempotency_key`）以防止重试产生重复会话。
- **公开能力页面与安全下载**：
  - `GET /share/{token}` 渲染移动端友好页面，列出全部文件，为安全栅格图片/视频提供内联预览，同时始终保留不依赖 JS 的普通 HTTP 打开/下载链接；`navigator.share()`/`canShare()` 仅作为渐进增强。
  - `GET /share/{token}/files/{fileID}` 与 `HEAD` 委托 `http.ServeContent` 流式输出，完整支持 `Accept-Ranges: bytes`、非零起始 `Range` 断点下载、非法 Range 拒绝，并附加 `X-Content-SHA256`。
  - **下载完成通知语义**：仅当非条件 `HTTP 200 GET` 完整写出全部已校验字节且无中途取消/短写时，才发布 `file.sent` 事件；`HEAD` 与分片 `Range` 请求不触发重复发送完成通知。
- **移动端上传、审批与断点续传**：
  - 桌面端“接收记录”视图复用同一个活跃接收入口（`POST /api/v1/files/receivers/ensure` 与 `GET /api/v1/files/receivers/active`），结合 `internal/network` 选出的最优局域网地址生成唯一离线 QR PNG 与上传链接。
  - 手机上传通过 `POST /receive/{token}/uploads` 创建上传任务，提交 `{name, size, sha256, session_id}`：
    - 当 `settings.auto_accept` 为 `false` 时，任务进入 `pending` 状态（HTTP `202`）并发布 `file.receive_requested`；手机端轮询 `GET /receive/{token}/uploads/{uploadID}` 等待 Windows 端调用 `/approve` 后才开始分片上传；若被 `/reject`，进入终态 `rejected`。
    - 上传分片使用 `PUT /receive/{token}/uploads/{uploadID}` 配合 `Content-Range: bytes start-end/total`（单片上限 `16 MiB`），服务端校验连续偏移：对已持久化字节范围的相同重试幂等返回成功，跳偏或冲突字节返回 `409`。
    - 为兼容普通局域网 HTTP 非安全上下文（无 `window.crypto.subtle`）及隐私模式禁用 `localStorage` 的浏览器，移动端脚本采用确定性 128-bit 降级恢复键与页面内存状态兜底，服务端通过匹配文件元数据校验幂等重用，大文件最终 SHA-256 由服务端在流式落盘完成后统一计算。
    - 接收完成的文件直接以发送端原始文件名落盘至 `files.receive_dir`（保留普通 Unicode、空格、多点扩展名、无扩展名与点文件；仅对 Windows 非法字符、末尾点/空格及保留设备名进行安全映射），发生重名冲突时自动编号去重（如 `stem (1).ext`），绝不覆盖已有文件，同时兼容读取历史 `<uploadID>-<name>` 文件。
    - 同一次手机多选携带统一 `session_id`，在 Windows 接收历史中按会话聚合展示；Web GUI 通过 `GET /api/v1/files/events` SSE 实时事件流（辅以自适应轮询与窗口焦点刷新）即时同步接收状态，并支持一键清除历史记录（保留本地已接收文件）。

### 1.3 Web GUI 与静态安全（`internal/web` & `internal/server`）
- **内嵌前端**：`internal/web/static/` 内嵌于 Go 二进制，挂载在 `/app/`，包含**文件分享**、**接收记录**、**设置**三大视图，零外部 CDN 依赖。
- **浏览器安全边界（`browser_security.go`）**：
  - 所有响应附加 `X-Content-Type-Options: nosniff`、`Referrer-Policy: no-referrer`、`X-Frame-Options: DENY`、`Cross-Origin-Resource-Policy: same-origin`、`Cache-Control: no-store` 与基础 CSP。
  - 管理接口写操作强制校验同源 `Origin` 与 `Sec-Fetch-Site`（兼容无浏览器的 CLI/iPhone 快捷指令请求）。
  - 公开能力页面使用按响应生成的随机 nonce CSP，严禁内联执行 HTML/SVG 等主动内容。

### 1.4 设置持久化与 Windows 原生集成（`internal/modules/settings` & `internal/native`）
- **设置模型（`Settings` v1）**：包含 `auto_start`、`minimize_to_tray`、`explorer_context_menu`、`auto_accept`、`notification_sound`、`send_sound`、`receive_sound`、`lan_address`；默认仅开启 `notification_sound`、`send_sound`、`receive_sound`。读取接口返回 `SettingsView`，附带 `has_unsaved_changes` 标记以及动态探测的可用局域网网卡候选列表与基准 URL。
- **即时生效与持久化分离**：GUI 中的开关、分享地址与“恢复默认”操作会先通过运行时接口立即生效于当前进程与系统集成（不改写 `data/settings.json`），支持随时“放弃未保存更改”回退；点击“保存设置”才以 `0600` 权限原子替换 `data/settings.json` 供下次启动生效。若存在未保存改动且进程优雅退出，原生模块会自动将 HKCU 注册表恢复为上次保存快照；若遭遇异常退出，下次启动加载 `data/settings.json` 时会重新初始化同步一次。
- **存储韧性**：以 `0600` 权限原子替换 `data/settings.json`；若发现损坏、超大或不支持的未来版本，先将原文件备份至私有诊断文件再原子写入默认值，普通 I/O 错误直接失败。
- **事务性原生同步**：更新或应用设置时，按顺序串行执行 Windows 注册表同步等外部 applier；任一步骤失败时按逆序回滚已应用的原生改动，未提交前绝不改写持久化文件或通知监听器。
- **Windows 桌面能力**：
  - **开机自启与右键菜单**：仅写入当前用户 `HKCU` 注册表（无需管理员权限），右键菜单名称为 `通过 LocalBridge 分享`，命令带引号以支持空格与中文/Unicode 路径。
  - **单实例分享交接**：使用按监听端口隔离的 Windows 命名内核对象实现单实例租约；右键多选触发新进程时，优先通过回环 `POST /api/v1/files/shares`（携带稳定幂等键）把整批文件交给运行中实例，超时或失败再自行接管启动。
  - **WebView2 宿主与托盘**：纯 Go `go-webview2` 窗口仅导航至本地 `/app/` 来源；开启 `minimize_to_tray` 时拦截窗口关闭转为隐藏，通过 Win32 托盘菜单恢复页面或触发唯一一次优雅退出流程。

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

| 方法与路径 | 说明 |
| --- | --- |
| `POST /api/v1/clipboard` | 接收 JSON（`content`/`text`）或 `text/plain` 文本，写入本地剪贴板并返回 `accepted` |
| `GET /api/v1/clipboard/latest` | 获取内存中最新的剪贴板文本条目（为空返回 `404`） |
| `GET /api/v1/clipboard/status` | 返回剪贴板模块启用状态与是否有最新条目 |
| `GET /api/v1/devices` / `GET /api/v1/devices/{id}` | 查询本地设备信息与已配对对端元数据（不含 Token） |
| `GET /api/v1/devices/discovered` | 查询 UDP 局域网发现的临时可达节点（不代表已信任） |
| `POST /api/v1/devices/pair` | 使用 `pairing_code` 显式配对对端，单次返回 Peer Token |
| `POST /api/v1/devices/{id}/token/rotate` | 轮换目标对端 Token，旧 Token 在重叠期内保持有效 |
| `DELETE /api/v1/devices/{id}` | 撤销并删除指定对端 |
| `GET /api/v1/sync/jobs` / `GET /api/v1/sync/jobs/{id}` | 只读查询同步任务列表（`limit` 范围 `1..1000`）与详情 |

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

> **文件管理权限边界**：即使 `security.auth_enabled` 为 `false`，`/api/v1/files/*` 与 `/api/v1/settings*` 仍只允许本机回环请求，拒绝未认证的局域网直接管理调用（返回 `403`）；启用认证后需携带管理 Bearer Token 或已配对 Peer Token（部分仅管理方接口拒绝 Peer Token）。

### 2.4 CLI 参数契约

- `-config <path>`：指定 YAML 配置文件（默认 `configs/config.yaml`，不存在时回退内建默认值）。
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

### 3.2 官方构建、测试与发布工作流

所有官方脚本位于 `scripts/` 目录，不依赖当前工作目录：

```powershell
# 1. 运行全量 Go 测试
powershell -ExecutionPolicy Bypass -File .\scripts\test.ps1

# 2. 静态检查（gofmt + go vet）
powershell -ExecutionPolicy Bypass -File .\scripts\lint.ps1

# 3. 测试 + vet + 构建 Windows 可执行文件（默认输出 dist\localbridge.exe）
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1

# 4. 前台运行并观察日志（自动识别仓库模式或发行包模式）
powershell -ExecutionPolicy Bypass -File .\scripts\run.ps1

# 5. 构建干净发行包（含白名单校验、ZIP 压缩与 .sha256 校验文件）
powershell -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Version v0.2.0
```

### 3.3 部署与安全运维要点
1. **防火墙仅放行 Private 配置文件**：
   ```powershell
   New-NetFirewallRule -DisplayName "LocalBridge (Private LAN)" `
     -Direction Inbound -Action Allow -Protocol TCP -LocalPort 38899 -Profile Private
   ```
   严禁为 Public 配置文件放行端口，也不要在路由器映射到公网。
2. **凭据写入示例（Windows DPAPI）**：
   ```powershell
   "long-random-management-token" | .\dist\localbridge.exe -config .\configs\config.yaml -credential-action set -credential-name management
   "local-pairing-code" | .\dist\localbridge.exe -config .\configs\config.yaml -credential-action set -credential-name pairing
   ```
   配置中设置 `bearer_token_ref: management`、`pairing_code_ref: pairing` 并清空内联字段，运行 `-check-config` 确认无误后启动。
3. **排障与回滚**：
   - 使用 `-support-bundle .\support.zip` 收集脱敏诊断包（绝不覆盖同名文件）。
   - 回滚版本只需停止进程、替换为上一版 `localbridge.exe` 并使用同一配置文件重启。
