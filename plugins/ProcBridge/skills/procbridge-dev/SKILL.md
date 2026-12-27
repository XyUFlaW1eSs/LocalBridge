---
name: procbridge-dev
description: >-
  Development, branding, packaging, and troubleshooting guide for ProcBridge —
  the standalone Windows per-process transparent proxy and LocalBridge plugin.
---

# ProcBridge 开发与运维 Skill

## 目录索引

| 路径 | 职责 |
| :--- | :--- |
| `plugins/ProcBridge/brand.json` | 命名解耦默认配置（外置同名文件可零代码改名） |
| `plugins/ProcBridge/internal/brand/` | 品牌配置加载、编译期 ldflags 与外部 JSON 合并 |
| `plugins/ProcBridge/internal/config/` | 版本化配置模型、校验、`0600` 原子持久化与损坏恢复 |
| `plugins/ProcBridge/internal/engine/` | 规则匹配与防环路、Fake-IP DNS (`198.19.0.0/16`)、SNI/Host 嗅探、SOCKS5 TCP/UDP、WinDivert 2.2 `LazyDLL` |
| `plugins/ProcBridge/internal/autostart/` | Windows HKCU Run 与 `elevated_task` 计划任务开机自启 |
| `plugins/ProcBridge/internal/tray/` | 纯 Go Win32 系统托盘 |
| `plugins/ProcBridge/internal/api/` | 本地回环 REST + SSE API 与 `0600` Token 认证 |
| `plugins/ProcBridge/internal/webui/` | `go:embed` 独立 Apple Liquid Glass 控制台 |
| `plugins/ProcBridge/scripts/` | `fetch-windivert.ps1`, `test.ps1`, `build.ps1`, `package.ps1` |

## 常用命令

在 `E:\Projects\LocalBridge\plugins\ProcBridge` 目录执行：

```powershell
# 单元测试 + go vet + gofmt
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\test.ps1

# 拉取官方 WHQL 签名 WinDivert 2.2 驱动
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\fetch-windivert.ps1

# 打包独立便携版 + LocalBridge 插件 ZIP（附 .sha256）
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\package.ps1 -Version v0.1.0 -CopyToRootDist
```

## 开发约束

- 保持 `CGO_ENABLED=0` 纯 Go 编译（禁止引入需要 GCC 的 CGO 依赖）。
- 不将 `dist/` 与 `driver/` 下的二进制/驱动提交到 Git。
- 任何新增列表响应字段必须初始化为空切片 `[]T{}`。
- 严禁削弱 `internal/engine/matcher.go` 中的防环路不变量。
