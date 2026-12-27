# ProcBridge（可配置命名的 Windows 进程级透明代理）

ProcBridge 是一个极轻量化（纯 Go、`CGO_ENABLED=0`、默认 48 MiB 内存上限）、可独立运行且可深度集成进 LocalBridge 或任意第三方工具箱的 Windows 进程级透明代理工具。

## 核心特性

- **无需开启 Clash TUN 模式**：让网游与常规软件 100% 走 Windows 物理网卡直连，仅将自定义进程列表的 TCP/UDP 流量透明转发至 Clash Verge（或其他 SOCKS5/HTTP 代理）。
- **防 DNS 污染 + 双重域名识别**：仅对命中 `proxy` 的进程启用轻量虚拟 IP DNS（`198.19.0.0/16`，不与 Clash `198.18.0.0/15` 冲突）+ TLS SNI / HTTP Host 嗅探 + IPv6 防泄漏，未命中进程零干扰。
- **双端口多机场联动**：默认预置 `clash_rule`（`127.0.0.1:39132` 走 Clash 规则分流）与 `clash_airport_b`（`127.0.0.1:39133` 强制走机场 B 三级容灾链）。
- **命名完全解耦**：软件名、展示名、开机自启注册表/任务名、数据目录名均由 `brand.json` 或 `config.json` 的 `brand` 字段驱动，无需改代码即可换名。
- **独立运行 + 工具箱集成**：自带系统托盘、Apple Liquid Glass Web 控制台、开机自启（支持 HKCU Run 与无感提权计划任务）及完整本地 HTTP REST + SSE API。

## 快速开始

1. 拉取官方 WHQL 签名 WinDivert 2.2 驱动：
   ```powershell
   powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\fetch-windivert.ps1
   ```
2. 编译并打包独立可运行目录与 LocalBridge 插件 ZIP：
   ```powershell
   powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\package.ps1 -Version v0.1.0
   ```
3. 运行 `dist\ProcBridge\procbridge.exe`，双击托盘图标或浏览器打开 `http://127.0.0.1:39200/` 进行配置。

## 如何修改软件名称（命名解耦）

- **运行时改名**：直接编辑程序同级 `brand.json` 或控制台「设置与品牌」中的 `app_name` / `display_name_zh` / `display_name_en`。
- **编译期改名**：构建时传入 `-AppName "MyProxy"`：
  ```powershell
  powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\build.ps1 -AppName "MyProxy" -HideConsole
  ```
- **便携模式**：在 `procbridge.exe` 同级创建一个空文件 `portable.flag`，配置与 Token 将保存在同级 `data\` 目录而非 `%APPDATA%\<data_dir_name>\`。
