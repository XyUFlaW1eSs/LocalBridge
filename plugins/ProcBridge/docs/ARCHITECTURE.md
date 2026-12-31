# ProcBridge 架构说明

## 1. 数据面工作流

```text
目标进程 (e.g. cursor.exe / python.exe)
  ├─ [UDP/53 DNS 查询] ──► WinDivert 捕获 (仅命中 proxy 进程)
  │                         └─► FakeIPPool (198.19.0.0/16) 返回 A 记录 / 空 AAAA
  ├─ [TCP 出站连接] ─────► WinDivert 同接口 NAT 改写至本机 TCPRelay
  │                         └─► 查 FakeIP 域名映射 / 兜底 TLS SNI & HTTP Host 嗅探
  │                              └─► SOCKS5 CONNECT (ATYP=DOMAIN) ─► Clash (39132 / 39133)
  └─ [UDP 非 53 出站] ───► WinDivert 捕获 ─► UDPRelay ─► SOCKS5 UDP ASSOCIATE ─► Clash

未命中规则进程 (如网游 / 常规直连软件)
  └─► 原包零修改直出物理网卡（关闭引擎时 WinDivertClose 彻底卸载句柄）
```

## 2. 防环路不变量

以下流量在 `internal/engine/matcher.go` 中拥有最高优先级，**永远不会被任何用户规则（包括 `*.exe` 通配符）劫持**：
1. ProcBridge 自身 PID 与进程名；
2. 本地代理内核与宿主：`verge-mihomo.exe`、`verge-mihomo-alpha.exe`、`clash-verge.exe`、`mihomo.exe`、`clash.exe`、`localbridge.exe` 及用户自定义的 `excluded_processes`；
3. 回环地址（`127.0.0.0/8`、`::1`）、多播/广播及所有上游代理目标地址；
4. 开启 `bypass_lan` 时的私有网段（但 `198.19.0.0/16` Fake-IP 段例外，确保虚拟 IP 正常进入代理）。

## 3. 安全与权限边界

- **按需提权**：配置管理、API 浏览、规则编辑均可非提权运行；仅打开 WinDivert 驱动需要管理员权限（支持界面一键 `ShellExecuteExW("runas")` 提权或一次配置 `elevated_task` 计划任务开机无感提权）。
- **API 安全**：仅绑定/放行本机回环；默认在数据目录以 `0600` 权限生成 256-bit `api.token`（`Authorization: Bearer <token>`），支持随时轮换，也支持在设置中显式开启 `disable_auth_on_loopback` 方便第三方工具箱免密对接。
- **优雅退出**：提供 `POST /api/v1/shutdown`，确保非提权宿主（如 LocalBridge）能通知提权后的 ProcBridge 立即释放 WinDivert 句柄并优雅退出。
