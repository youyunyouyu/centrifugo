# RawDevice 实时通讯监控与消息调试 实施计划

## Repository Research 结论

### 后端（Go）
- **Admin Handler 结构**：`internal/admin/handlers.go` 中的 `Handler` 持有 `*centrifuge.Node`、`configtypes.Admin`、`monitorProvider`，但**不持有** `*api.Executor` 和 `*config.Container`。
- **API Executor**：`internal/api/api.go` 中的 `Executor` 持有 `cfgContainer *config.Container`（可访问 `cfgContainer.Config().Client.Token` 拿到 HMACSecretKey 等）。
- **Admin API 代理入口**：`POST /admin/api` 已接入，使用 `command(method, params)` 模式（前端已有 `useAdminApi().command` hook）。
- **JWT 生成参考**：`internal/cli/gentoken.go` 中 `generateTokenWithChannels` 已实现基于 `jwtverify.VerifierConfig` 的 Connection JWT 生成（HMAC HS256 签名），但目前是未导出函数。
- **Subscribe/Publish/Disconnect API 参数**：
  - SubscribeRequest: `channel`, `user`, `client`, `expire_at`, `info`, `data`
  - PublishRequest: `channel`, `data`, `skip_history`
  - DisconnectRequest: `user`, `client`, `whitelist`, `all_users`
- **Admin API 调用模式**：前端 `useAdminApi().command('subscribe', {channel, user, client})` 直接调 `/admin/api`，后端 `handlers.go` 第 75 行把 `api.NewHandler(n, apiExecutor, ...)` 挂在 `/admin/api` 上，**Admin API Key 的 HTTP API 端点不会被暴露给浏览器**——关键是 Centrifugo Admin API 的订阅/发布是 Server-side 命令，不需要设备授权 token，Admin API Key 由后端持有。

### 前端（React + MUI + TS + Vite）
- **技术栈**：React 19, MUI 7, TypeScript 5.9, Vite 8, react-router-dom v6, HashRouter
- **现有 RawDevice 页面**：`web/src/pages/RawDevice/RawDevice.tsx` 只有统计和列表，无监听/断开操作
- **HTTP 调用方式**：`useAdminApi({authorization, signinSilent})` 返回 `{requestJson, command, handleError}`
- **路由**：`web/src/config/routes.ts` 是枚举，`App.tsx` 集中配置路由
- **Shell 上下文**：`ShellContext.showAlert()` 用于全局错误提示
- **centrifuge-js**：尚未安装，需要添加依赖

---

## Files and Modules

### 后端修改
1. **`internal/admin/handlers.go`**
   - Handler 结构体新增 `apiExecutor *api.Executor` 和 `cfgContainer *config.Container` 字段
   - `NewHandler` 签名增加这两个参数
   - 新增方法用于生成 Monitor Connection JWT（内部调用 confighelpers + jwtverify）
   
2. **`internal/admin/rawdevice.go`**
   - 新增 `registerMonitorRoutes` 注册 Monitor 相关端点
   - 新增后端 handler：
     - `POST /admin/rawdevice/monitor/session` — 生成 Monitor 用户 + Connection JWT
     - `POST /admin/rawdevice/monitor/subscribe` — 代理 Admin API subscribe
     - `POST /admin/rawdevice/monitor/unsubscribe` — 代理 Admin API unsubscribe
     - `POST /admin/rawdevice/monitor/publish` — 代理 Admin API publish（不暴露 Admin API Key）
     - `POST /admin/rawdevice/monitor/disconnect` — 断开设备或 Monitor 连接
   
3. **`internal/app/mux.go`**
   - 调用 `admin.NewHandler` 处传入 `apiExecutor` 和 `cfgContainer`
   
4. **`internal/confighelpers/jwt.go`** (或新文件)
   - 导出可复用的 Connection JWT 生成函数（接受 cfgContainer + userID + ttl + channels + info）

### 前端修改
5. **`web/package.json`**
   - 新增 `centrifuge-js` 依赖
   
6. **`web/src/config/routes.ts`**
   - 新增 `RAW_DEVICE_MONITOR = '/rawdevice/monitor'`
   
7. **`web/src/pages/RawDevice/RawDevice.tsx`**
   - 搜索栏增加"监听"按钮（输入 Device ID 后打开监控页面）
   - 每行连接增加"监控通讯"和"断开"操作按钮
   
8. **`web/src/pages/RawDevice/api.ts`**
   - 新增 Monitor session 相关 API 类型定义
   
9. **`web/src/pages/RawDevice/Monitor.tsx`**（新建）
   - 三栏布局：频道列表 | 消息列表 | 消息详情
   - centrifuge-js 连接管理（Server-side Subscription 模式，只用 `client.on('publication')`）
   - 订阅管理（默认 `$device:{id}:cmd` + `$device:{id}:event`，支持动态添加/取消）
   - 实时消息列表 + JSON Tree 展示（**显示时自动剥离外壳只展示 payload**）
   - 发布消息面板（**Channel 可编辑，默认 `$device:{id}:event`，自动封装 message_type+payload+success**）
   - 重连恢复（SDK 重连后重新订阅用户启用中的频道）
   
10. **`web/src/pages/RawDevice/index.ts`**
    - 导出 Monitor 组件
    
11. **`web/src/App.tsx`**
    - 增加 Monitor 路由

---

## Implementation Steps（依赖顺序）

### 第一阶段：后端 Monitor API + Connection JWT 生成
1. 在 `confighelpers/jwt.go`（或新文件 `internal/confighelpers/token.go`）添加**导出的** Connection JWT 生成函数：接受 `configtypes.ClientToken` 配置 + userID + ttl + channels + info，使用 HMAC HS256 签名
2. 修改 `admin.Handler`：增加 `apiExecutor` 和 `cfgContainer` 字段；更新 `NewHandler` 签名
3. 更新 `app/mux.go` 调用处传入新参数
4. 实现 5 个后端 handler：session / subscribe / unsubscribe / publish / disconnect
5. 编写单元测试验证 JWT 生成和各端点的行为

### 第二阶段：前端 Monitor 基础设施
6. 安装 centrifuge-js：`npm.cmd install centrifuge`（在 `web/` 下）
7. 后端添加 WebSocket 连接地址暴露（在 monitor session 响应中附带 ws_url，避免前端硬编码）
8. 前端实现 `MonitorConnection` 类/useHook：封装 centrifuge-js 生命周期、publication 回调、重连恢复
9. 实现频道状态管理（Set + 启用/禁用状态）

### 第三阶段：消息展示 + 发布功能
10. 实现消息展示组件（JSON Tree + 外壳剥离逻辑）
11. 实现消息列表控制（暂停/恢复/清空/搜索/Channel 筛选/自动滚动/上限 1000）
12. 实现发布面板（可编辑 Channel + JSON Editor + 自动封装外壳 + 本地发送记录）
13. 实现连接详情 + 关闭清理逻辑

### 第四阶段：RawDevice 列表集成 + 完整测试
14. RawDevice 列表增加"监听"按钮和"断开"按钮
15. App.tsx 注册 Monitor 路由
16. 集成测试：启动 Centrifugo，模拟 RawDevice 连接，用真实 centrifuge-js 验证订阅、消息收发、重连
17. 原有测试 + Lint + 构建通过

---

## Dependencies and Considerations

### Centrifugo 核心机制
- **Server-side Subscription**：Monitor 用户不调用 `newSubscription()`，直接用 `client.on('publication')` 接收，订阅由 Admin API 控制。这要求 centrifuge-js 连接成功后立即拿到实际 Client ID，才能调 Admin API subscribe。
- **Admin API Key 不会暴露给浏览器**：所有 subscribe/unsubscribe/publish/disconnect 调用必须走后端代理。Admin Handler 已经持有 admin API Key（通过 `api.Executor`）。
- **Connection JWT 的 channels 字段可选**：如果不在 JWT 里指定 channels，Monitor 用户默认没有订阅权限，必须用 Admin API subscribe 动态添加。这样更灵活且最小权限。
- **Monitor Token 24h 有效**：exp = now + 86400。info 字段可写入 `{"monitor_for": "device_id_xxx"}` 作为审计用途。

### 前端 centrifuge-js
- 包名：`centrifuge`（不是 `centrifuge-js`）
- 连接构造：`new Centrifuge(url, {token: connectionToken})`
- 关键事件：`connected(ctx)` 拿到 `ctx.client`（Client 对象，含 client.ID）、`publication(ctx)`、`disconnected(ctx)`
- SDK 内置自动重连，重连后会重新连接并拿到**新的 Client ID**，因此后端需要记录"上次的 Client ID"并在重连后重新订阅
- **注意 WebSocket URL**：必须与 Centrifugo 主服务器一致。Admin 后端可以在 `/admin/init` 或新的 monitor/session 响应里附带 `ws_url`

### 安全
- Monitor JWT 的 `client_token_required`（或 namespace 配置）检查：如果 Centrifugo 默认 namespace 要求 Subscription Token，Monitor 用户会被拒绝订阅。需要确认是否需要给 Monitor 用户的频道配置绕过，或用 Connection JWT 的 `channels` 字段预授权。
- **更安全的做法**：在 Connection JWT 的 `channels` 字段预写入默认要监听的频道（`$device:{id}:cmd` 和 `$device:{id}:event`），这样即使 namespace 要求 Subscription Token，Monitor 也能直接订阅。对于动态添加的频道，需要确认订阅权限。
- 另外一种做法：Centrifugo Admin API 的 `subscribe` 是**服务端强令订阅**，不检查客户端 token 权限，所以**不需要**在 Connection JWT 里预写 channels。需要验证这一点（看 Centrifugo 的 Subscribe 实现是否对 client 做 token 校验）。

### centrifuge-js 的 Server-side 模式验证
- Centrifugo 官方支持 Server-side Subscription：客户端只需要一个有效的 Connection JWT，服务端通过 Admin API 让客户端订阅频道。
- 这种模式下 `client.on('publication')` 会正常收到消息。
- Monitor 用户不需要发布权限（message 发送走后端 Admin API publish），所以 Connection JWT 里不需要写 pub channels。

### 现有 RawDevice 断开机制
- RawDevice 连接**不是 Centrifugo 标准 client**，而是 raw websocket 连接。断开 RawDevice 应该用 rawdevice manager 自己的 disconnect，而非 Centrifugo Admin API disconnect（后者只会断开 Centrifugo node 内注册的 client）。
- 需要看 `monitorprovider.DisconnectProvider` 接口（`api.go` line 37-40），rawdevice 可能已经注册了。

---

## Validation

1. **后端单元测试**
   - JWT 生成函数：验证 sub/exp/info 字段正确
   - `/monitor/session`：验证返回字段、token 可被 Centrifugo 验证
   - `/monitor/publish`：验证 Admin API publish 被正确代理、外壳封装正确
   - subscribe/unsubscribe/disconnect 代理端点

2. **后端集成测试**（`internal/admin/rawdevice_test.go` 或新建）
   - 启动 Centrifugo node
   - 用 HTTP 客户端调 monitor/session，拿到 JWT
   - 用 centrifuge-js 连接 + Server-side Subscription
   - 验证 publication 收到、channel 过滤、publish 成功

3. **前端 E2E**
   - `npm.cmd run build` 通过
   - TypeScript 类型检查通过
   - 在测试环境启动 Centrifugo + 模拟 RawDevice 客户端，验证完整流程

4. **回归**
   - 现有 `internal/admin/rawdevice_test.go` 全部通过
   - `internal/admin/handlers_test.go` 全部通过
   - `web/` 的 vitest tests 通过
   - 不影响现有 RawDevice 统计/列表功能

---

## Risks

### 风险 1：Centrifugo Server-side Subscription 不生效
- **处理**：验证 Centrifugo 的 `Subscribe` Admin API 是否对非活跃 client 报错；检查 SubscribeRequest 需要的 `client` 字段——必须用 centrifuge-js 连接成功后拿到的实际 Client ID。如果 Admin API subscribe 报 "client not found"，说明 Monitor 用户连接到了另一个 node，需要调查多节点路由。

### 风险 2：Monitor JWT 的 namespace 权限阻止订阅
- **处理**：Connection JWT 的 `channels` 字段可以预授权频道。如果动态添加的频道被 namespace 的 `allow_subscribe_for_client_token = true` 阻止，有两种解法：
  a) 在 `/monitor/subscribe` 后端代理里，把新频道追加到一个内存 map，重新为 Monitor 用户生成带所有已订阅频道的 JWT，用 Admin API refresh 或让前端重连
  b) 给 Monitor 专用的 namespace（前缀如 `$monitor:`）关闭 token 检查
  
  **初步选择 a**，但先验证 Admin API subscribe 是否绕过了客户端 token 检查（大概率是的，因为 Admin API 本身就是特权操作）。

### 风险 3：RawDevice 断开走不通 Admin API
- **处理**：RawDevice 不是标准 client，需要走 rawdevice manager 自己的断开接口。在 admin 后端 handler 里直接调用 `monitorProvider.DisconnectRawDevice(clientID)` 或类似方法。

### 风险 4：centrifuge-js 版本兼容性
- **处理**：选择与当前 Centrifugo v6 兼容的 centrifuge 包版本。centrifuge-js v6.x 对应 Centrifugo v6。

### 风险 5：Admin Handler 签名变更可能影响其他调用
- **处理**：全仓库搜索 `admin.NewHandler` 的调用点（目前应该只有 `internal/app/mux.go` 一处），确保同步更新。
