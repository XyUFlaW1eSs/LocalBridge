# 更新日志

记录 LocalBridge 的主要版本演进与重要变更。

## [0.5.0] - 2026-12-31

- **品牌解耦与更名（PrismDock）**：
  - 引入 `internal/brand` 与根目录 `brand.json` / 编译期 `ldflags` 品牌解耦机制，默认品牌名升级为 **PrismDock**，全面驱动桌面窗口、托盘、右键菜单、Web GUI、移动端分享/接收页、数据目录及系统服务名。
- **统一 C 盘用户配置路径与平滑迁移**：
  - 引入 `internal/paths`，将设置偏好、文件记录、设备与凭据以及插件配置（含 PrismFlow）统一默认存放在 `%APPDATA%\PrismDock\`（支持 `portable.flag` 便携回退），首次启动自动非破坏性迁移旧目录数据，升级不丢配置。
- **可配置文件保存目录与弹窗另存开关**：
  - 新增可随时通过原生文件夹选择器修改的文件默认保存目录（`receive_dir`）与 `auto_save_receive_dir` 开关；关闭时局域网与 AirDrop 收到文件后自动弹出 Windows 原生「另存为」窗口选择路径，并在接收记录列表支持随时「另存为」。
- **统一系统权限服务（`PrismDockService`，免 UAC）**：
  - 新增纯 Go Windows 系统服务 `prismdock-service.exe` 与 Named Pipe + Token 安全 IPC，支持「开机自动启动」或「跟随应用按需启动」；注册一次后，PrismFlow（WinDivert）及后续需提权扩展与 AirDrop 服务控制均可免 UAC 直接启动。
- **PrismFlow 进程级透明代理插件**：
  - 集成并内置 PrismFlow（ProcBridge）进程代理侧车、流量统计/持久化日志与完整 Liquid Glass 管理视图。
- **纯 Go 图形化 Setup 安装包发布模式**：
  - 新增 `cmd/prismdock-setup` 自包含图形化安装与卸载向导（支持自选安装目录、默认保存目录、自动保存开关、权限服务注册、快捷方式与卸载注册表），`scripts/release.ps1` 同步输出 Lite/Full ZIP 与 Lite/Full Setup `.exe` 安装包。

## [Unreleased]

- **安全与传输基础设施**：
  - 增加 `X-Request-ID` 请求追踪、能力发现、可选 Bearer/Peer Token 认证边界与安全威胁约束。
  - 实现显式配对、256-bit Peer Token 生成与有界重叠期轮换、设备撤销以及不可信提示型 UDP 局域网发现。
  - 增加版本化配置 Schema v1、非破坏性 v0 内存迁移、脱敏配置诊断接口与 `-check-config` 命令。
  - 增加可选 TLS 1.2+（仅 HTTPS 启动，无静默降级）及对端叶证书 SHA-256 指纹精确固定。
  - 增加 Windows 当前用户 DPAPI 凭据存储、引用式密钥配置、安全 CLI 录入以及注册表 v4 原子加密迁移。
  - 增加 `-support-bundle` 脱敏排障压缩包生成，排除所有密钥、身份、本地路径与正文载荷。
- **同步与文件传输**：
  - 引入通用 `Envelope` 与持久化 `syncstore` 任务状态机及只读查询接口。
  - 实现多文件分享会话、256-bit 能力 URL、HTTP `Range` 断点下载、移动端分片断点续传与非 HTTPS 环境兼容兜底。
  - 实现桌面端统一活跃上传入口、确定性局域网网卡选择、`auto_accept` 上传审批流与接收会话分组展示。
- **桌面 GUI 与 Windows 集成**：
  - 交付内嵌 `/app/` 三区 GUI、浏览器安全 multipart 分享上传、本地离线 QR PNG 生成与版本化设置存储（含损坏恢复与事务性回滚）。
  - 交付纯 Go WebView2 原生窗口、关闭最小化到托盘、原生托盘菜单、HKCU 开机自启、Explorer `通过 LocalBridge 分享` 右键多文件单实例交接，以及基于完整 HTTP 200 下载的发送完成通知。
- **工程与文档收敛**：
  - 规范化 `scripts/` 下的测试、构建、运行与发行打包脚本，精简并整合仓库文档至核心架构与详细设计体系。

## [0.1.0] - 2026-08-02

- 发布基于局域网 HTTP 的 Windows / iPhone 文本剪贴板同步 MVP。
- 建立模块化 Go 应用核心、配置加载、结构化日志、EventBus 与健康检查接口。
- 提供 iPhone 快捷指令配置指引。
