# ProcBridge HTTP & SSE API 契约

默认监听地址：`http://127.0.0.1:39200`（仅允许本机回环访问）。

## 认证方式

- 默认启用 Bearer Token 认证，Token 文件位于 `%APPDATA%\<data_dir_name>\api.token`（权限 `0600`）。
- 请求头携带：`Authorization: Bearer <token>`。
- 若需简化第三方工具箱接入，可在配置中设置 `api.disable_auth_on_loopback: true` 关闭回环认证。

## 端点清单

| 方法与路径 | 认证 | 说明 |
| :--- | :--- | :--- |
| `GET /api/v1/health` | 免认证 | 返回品牌信息、版本、运行态、驱动状态、`is_admin`、`auth_required` |
| `GET /api/v1/status` | 需认证 | 返回完整引擎快照（运行时长、中继端口、活跃连接、上下行字节、包计数、驱动状态） |
| `POST /api/v1/engine/start` | 需认证 | 启动代理引擎（WinDivert 模式需管理员权限与驱动就绪） |
| `POST /api/v1/engine/stop` | 需认证 | 停止代理引擎并立即释放 WinDivert 句柄 |
| `POST /api/v1/engine/reload` | 需认证 | 热重载配置与分流规则 |
| `POST /api/v1/engine/elevate` | 需认证 | 非管理员态时通过 UAC 提权重启自身 |
| `POST /api/v1/shutdown` | 需认证 | 停止引擎并优雅退出进程（供非提权宿主如 LocalBridge 调用） |
| `GET /api/v1/config` | 需认证 | 获取完整配置（品牌、API、引擎、自启、上游、规则） |
| `PUT /api/v1/config` | 需认证 | 校验并原子保存配置，自动热重载引擎与同步开机自启 |
| `GET /api/v1/rules` | 需认证 | 列出全部进程规则（空时返回 `[]`） |
| `POST /api/v1/rules` | 需认证 | 新增进程规则并即时热生效 |
| `PUT /api/v1/rules/{id}` | 需认证 | 更新指定规则 |
| `DELETE /api/v1/rules/{id}` | 需认证 | 删除指定规则 |
| `GET /api/v1/upstreams` | 需认证 | 列出全部上游代理出口 |
| `POST /api/v1/upstreams` | 需认证 | 新增上游出口 |
| `PUT /api/v1/upstreams/{id}` | 需认证 | 更新上游出口 |
| `DELETE /api/v1/upstreams/{id}` | 需认证 | 删除上游出口 |
| `POST /api/v1/upstreams/{id}/test` | 需认证 | 实测上游 SOCKS5/HTTP 握手连通性与延迟（ms） |
| `GET /api/v1/processes` | 需认证 | 枚举本机当前运行进程列表（PID、名称、路径） |
| `GET /api/v1/connections` | 需认证 | 获取实时活跃与最近代理连接及流量统计 |
| `GET /api/v1/events` | 需认证（支持 `?token=`） | SSE 事件流，推送 `event: snapshot` 实时状态与连接快照 |
| `POST /api/v1/token/rotate` | 需认证 | 轮换本地 API Token |
