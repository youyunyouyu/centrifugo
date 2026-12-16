# 客户端连接 ws://localhost:8000/connection/websocket 链路

> 预览方式：右键本文件 → **Open with Preview Enhanced**（需安装 Markdown Preview Enhanced 扩展）

---

## 主链路

```mermaid
sequenceDiagram
    participant C as Browser 客户端
    participant Mux as centrifugo Mux
    participant MW as Middleware 链
    participant WS as WebsocketHandler (centrifuge 库)
    participant Node as centrifuge Node
    participant H as client.Handler (Centrifugo)

    C->>Mux: HTTP Upgrade /connection/websocket
    Mux->>MW: connChain (ConnLimit → UserHeaderAuth → HeadersToContext → CORS)
    MW->>WS: ServeHTTP
    WS->>WS: upgrade.Upgrade() → websocket.Conn
    WS->>WS: newWebsocketTransport()
    WS->>Node: NewClient(ctx, node, transport)
    loop 读循环 (HTTP/1.1 独立 goroutine)
        WS->>WS: conn.NextReader()
        WS->>Node: HandleReadFrame → HandleCommand
        Node->>Node: dispatchCommand (Connect 命令)
        Node->>H: OnConnecting(ctx, ConnectEvent)
        H->>H: OnClientConnecting (JWT 校验 / Proxy / 自动订阅)
        H-->>Node: ConnectReply
        Node-->>C: Connect Reply JSON
        opt 后续命令
            C->>Node: Subscribe / Publish / RPC ...
            Node->>H: OnSubscribe / OnPublish / OnRPC ...
        end
    end
```

---

## 主链路（文字版）

- [main.main](../main.go#L23) — 进程入口，构建 cobra 根命令
  - [app.Centrifugo](../internal/app/cmd.go#L9) — 注册 `Run` 作为默认子命令的 Run 函数
- [app.Run](../internal/app/run.go#L27) — 启动 runner，加载 config + 构建 App
  - [runner.runApp](../internal/app/run.go#L153) — 一轮 App 的 New → Start → Wait → Shutdown → Close
    - [app.New](../internal/app/app.go#L218) — 8 个 phase 顺序执行
      - [setupNode](../internal/app/app.go#L441) — 创建 centrifuge.Node
      - [setupHandlers](../internal/app/app.go#L478) — [handler.Setup](../internal/client/handler.go#L131) 注册 OnConnecting/OnConnect
- [app.Start](../internal/app/lifecycle.go#L259) — 绑定 listener、node.Run、serve
  - [buildHTTPServers](../internal/app/mux.go#L512) — 为外部地址构建 HTTP handler flags
    - [App.Mux](../internal/app/mux.go#L110) — 注册所有路由
      - WebSocket handler 注册 [mux.go#L186-L197](../internal/app/mux.go#L186)：`/connection/websocket` → `connChain → centrifuge.NewWebsocketHandler`
        - [websocketHandlerConfig](../internal/app/mux.go#L444) — 组装 `centrifuge.WebsocketConfig`
        - connChain 中间件：ConnLimit → UserHeaderAuth → HeadersToContext → CORS
  - [serveHTTP](../internal/app/mux.go#L830) — goroutine 中 `hs.server.Serve(hs.ln)`
- **客户端 HTTP Upgrade 到达**
  - → **ConnLimit 中间件** [connlimit.go#L29](../internal/middleware/connlimit.go#L29) — 连接数和速率检查
  - → **CORS 中间件** — Origin 检查
  - → **centrifuge.WebsocketHandler.ServeHTTP** [handler_websocket.go#L186](https://github.com/centrifugal/centrifuge/blob/main/handler_websocket.go#L186)
    - [NewWebsocketHandler](https://github.com/centrifugal/centrifuge/blob/main/handler_websocket.go#L147) — 构造 upgrader（Subprotocols: centrifuge-json / centrifuge-protobuf）
    - `upgrade.Upgrade(rw, r)` — HTTP/1.1 Upgrade → websocket.Conn
    - HTTP/1.1 时 `go handleConn()` 独立 goroutine；HTTP/2 直接执行
    - `newWebsocketTransport()` — transport 适配层
    - [NewClient](https://github.com/centrifugal/centrifuge/blob/main/client.go#L371) — 创建 Client（UUID uid、status=connecting）
    - **读循环** `for { conn.NextReader() → HandleReadFrame }`
      - [HandleReadFrame](https://github.com/centrifugal/centrifuge/blob/main/handler_websocket.go#L405) — 解出所有 command，逐个 `c.HandleCommand`
        - [HandleCommand](https://github.com/centrifugal/centrifuge/blob/main/client.go#L1965) → [dispatchCommand](https://github.com/centrifugal/centrifuge/blob/main/client.go#L2048)
          - [handleConnect](https://github.com/centrifugal/centrifuge/blob/main/client.go#L2305) — 处理 Connect 命令
            - `c.connectCmd()` — 内部调用 node 的 ConnectingHandler
              - **Centrifugo 侧** [handler.Setup#L146](../internal/client/handler.go#L146) 注册 `node.OnConnecting`
                - → [OnClientConnecting](../internal/client/handler.go#L398) — JWT 校验 / Connect Proxy / 自动订阅 personal channel
            - `c.triggerConnect()` — 设置 status=connected，触发 node 的 ConnectHandler
              - **Centrifugo 侧** [handler.Setup#L237](../internal/client/handler.go#L237) 注册 `node.OnConnect` — 给 client 挂 OnRefresh/OnSubscribe/OnPublish 等回调
- **连接建立**：后续 Subscribe/Publish/RPC 等命令复用同一个 Client，直接走 HandleCommand → dispatchCommand

---

## 阶段 / Phase 展开

### Phase 1: 配置加载与路由注册 {#phase-config-route}

- [main.main](../main.go#L23) — 构建 cobra 根命令，挂上 rawdevice Extension
- [app.Centrifugo](../internal/app/cmd.go#L9) — Run 函数内调用 `app.Run(cmd, configFile, opts)`
- [runner.runApp](../internal/app/run.go#L153) — New → Start → Wait → Shutdown → Close 循环
- [app.New](../internal/app/app.go#L218) — 8 phase 顺序执行，任意阶段失败则 cleanup 后返回 error
- [setupConfigAndLogging](../internal/app/app.go#L292) — config.GetConfig → config.Validate → config.NewContainer
- [buildHTTPServers](../internal/app/mux.go#L512) — 根据 `cfg.WebSocket.Disabled` 决定是否在外部地址注册 HandlerWebsocket
  - 默认端口 8000，默认 HandlerPrefix `/connection/websocket`（见 [configtypes/types.go#L92](../internal/configtypes/types.go#L92)）
  - [App.Mux](../internal/app/mux.go#L110) — 为每个 (地址, flags) 组合构建 ServeMux
    - WebSocket 注册点：[mux.go#L186-L197](../internal/app/mux.go#L186)
    - 中间件链：ConnLimit（限连接数 + 限速率）→ UserHeaderAuth（可选）→ HeadersToContext（可选）→ CORS（Origin 检查）
    - [websocketHandlerConfig](../internal/app/mux.go#L444) — 组装压缩、ping/pong、缓冲区大小、消息大小限制

### Phase 2: centrifuge 库建连 {#phase-transport}

```
Browser
  │ HTTP/1.1 Upgrade: Connection/Upgrade: websocket, Sec-WebSocket-*, Origin
  ▼
net/http ServeMux
  │ path = /connection/websocket
  ▼
ConnLimit Middleware ─── 超限 → 429
  │
  ▼
CORS Middleware ─── Origin 不符 → 403
  │
  ▼
centrifuge.WebsocketHandler.ServeHTTP
  │
  ├── websocket.Upgrader.Upgrade()  ─── 协议协商 (centrifuge-json / centrifuge-protobuf)
  │
  ├── 设置 conn 读上限 (message_size_limit / decompressed_message_size_limit)
  │
  ├── newWebsocketTransport(conn)  ── 适配 centrifuge Transport 接口
  │
  ├── goroutine: handleConn() (HTTP/1.1 独立 goroutine)
  │     │
  │     ├── NewClient(ctx, node, transport) ── uuid uid, status=connecting
  │     │
  │     └── for { conn.NextReader() → HandleReadFrame(c, r) }
  │            │
  │            ├── protocol.StreamCommandDecoder.Decode()
  │            │     │
  │            │     └── 对每个 command: c.HandleCommand(cmd)
  │            │           │
  │            │           ├── dispatchCommand → handleConnect (第一个命令必定是 Connect)
  │            │           └── 后续命令走 Subscribe / Publish / RPC / Refresh ...
  │            │
  │            └── io.EOF → 退出读循环 → drainUntilClose → close(graceCh)
```

外部库实现（centrifuge v0.40.2）：
- [NewWebsocketHandler](https://github.com/centrifugal/centrifuge/blob/main/handler_websocket.go#L147) — 构造 upgrader，Subprotocols 包括 centrifuge-json / centrifuge-protobuf
- [WebsocketHandler.ServeHTTP](https://github.com/centrifugal/centrifuge/blob/main/handler_websocket.go#L186) — 握手、建 transport、NewClient、进入读循环
- [newWebsocketTransport](https://github.com/centrifugal/centrifuge/blob/main/handler_websocket.go#L502) — transport 适配层（实现 centrifuge.Transport 接口）
- [NewClient](https://github.com/centrifugal/centrifuge/blob/main/client.go#L371) — 分配 UUID uid，status=connecting，可选 staleCloseDelay timer
- [HandleReadFrame](https://github.com/centrifugal/centrifuge/blob/main/handler_websocket.go#L405) — 一帧可能含多个 command（protocol 批量编码）
- [HandleCommand](https://github.com/centrifugal/centrifuge/blob/main/client.go#L1965) → [dispatchCommand](https://github.com/centrifugal/centrifuge/blob/main/client.go#L2048) — 命令分发中心

### Phase 3: Connect 命令处理 {#phase-connect}

客户端建立 TCP 连接并 WebSocket 握手后，**第一个发出的 command 必定是 Connect**。链路：

1. `HandleCommand → dispatchCommand → cmd.Connect != nil → handleConnect`
   - 外部库 [handleConnect](https://github.com/centrifugal/centrifuge/blob/main/client.go#L2305)：
     - 调 `c.connectCmd(req, ...)` — 内部调 node 的 ConnectingHandler
     - 成功后 `c.triggerConnect()` — 内部调 node 的 ConnectHandler，标记 status=connected
     - `c.scheduleOnConnectTimers()` — 启动 presence/refresh/ping 定时器

2. **Centrifugo 侧的 ConnectingHandler**：
   - 注册点 [handler.Setup#L146](../internal/client/handler.go#L146)：`h.node.OnConnecting(func(ctx, e) → OnClientConnecting(...))`
   - 实现 [OnClientConnecting](../internal/client/handler.go#L398)：
     - Token 不为空 → `tokenVerifier.VerifyConnectToken` 校验 JWT（签名/过期/匿名）
     - Token 为空且配了 Connect Proxy → 走 proxy HTTP 调用
     - 否则 Anonymous 或 Insecure 模式 → 空 UserID Credentials
     - SingleConnection 检查 → PresenceStats + 踢掉同一 personal channel 上的旧连接
     - 自动订阅 Personal Channel（`$user:<userID>`）
     - 处理 `e.Channels` — 客户端在 connect 时请求的服务端订阅

3. **Centrifugo 侧的 ConnectHandler**：
   - 注册点 [handler.Setup#L237](../internal/client/handler.go#L237)：`h.node.OnConnect(func(client *centrifuge.Client) { ... })`
   - 为该 Client 挂事件回调：OnRefresh / OnSubscribe / OnPublish / OnRPC / OnMapPublish / OnPresence / OnHistory / OnUnsubscribe
   - concurrency > 1 时用 semaphore 控制每个客户端命令处理并发

---

## 关闭 / 清理链路 {#shutdown}

服务端关闭 WebSocket 连接的路径（centrifuge 库内部）：

| 触发场景 | 入口 | 代码位置 |
|---|---|---|
| 客户端关闭（TCP RST / Close Frame） | `conn.NextReader()` 返回错误 | [handler_websocket.go#L319](https://github.com/centrifugal/centrifuge/blob/main/handler_websocket.go#L319) |
| 服务端业务逻辑 disconnect | `Client.Disconnect(DisconnectXxx)` | 内部调 `transport.Close(disconnect)` |
| Node.Shutdown | `node.NotifyShutdown()` 在 handleConn 启动前检查 | [handler_websocket.go#L283](https://github.com/centrifugal/centrifuge/blob/main/handler_websocket.go#L283) |
| Write 超时/失败 | `websocketTransport.ping()` → 关闭 | [handler_websocket.go#L773](https://github.com/centrifugal/centrifuge/blob/main/handler_websocket.go#L773) |
| 协议违规（Connect 前发非 Pong 命令） | `dispatchCommand` 返回 DisconnectBadRequest | [client.go#L2056](https://github.com/centrifugal/centrifuge/blob/main/client.go#L2056) |

---

## 辅助表格

### 关闭原因 {#reasons}

| 分类 | 触发条件 | 系统处理 | 位置 |
|---|---|---|---|
| 限流 | ConnLimit 中间件超限 | 429 + 不建立 TCP 握手后的 Upgrade | [connlimit.go#L29](../internal/middleware/connlimit.go#L29) |
| Token 过期 | JWT exp 已过 | Disconnect 1101 Expired | [handler.go#L419](../internal/client/handler.go#L419) |
| Token 无效 | 签名/格式错误 | Disconnect 1010 InvalidToken | [handler.go#L422](../internal/client/handler.go#L422) |
| 匿名禁止 | DisallowAnonymousConnectionTokens + 空 userID | Disconnect PermissionDenied | [handler.go#L430](../internal/client/handler.go#L430) |
| 单连接限制 | Same personal channel 已有 1 个 | Disconnect 1008 ConnectionLimit（踢旧的） | [handler.go#L483](../internal/client/handler.go#L483) |
| Node Shutdown | SIGTERM / config reload | transport.Close(DisconnectShutdown) | [handler_websocket.go#L284](https://github.com/centrifugal/centrifuge/blob/main/handler_websocket.go#L284) |

### 中间件链 {#middleware-chain}

WebSocket 路由的 `connChain` 按以下顺序执行（[mux.go#L164-L184](../internal/app/mux.go#L164)）：

| 顺序 | 中间件 | 条件 | 行为 |
|---|---|---|---|
| 1 | middleware.LogRequest | zerolog Debug 级启用 | 记录请求 |
| 2 | middleware.HTTPServerInstrumentation | Prometheus.InstrumentHTTPHandlers | OpenTelemetry metric |
| 3 | **ConnLimit** | ConnectionLimit > 0 ∨ ConnectionRateLimit > 0 | 总连接数 + 速率限制 |
| 4 | **UserHeaderAuth** | UserIDHTTPHeader 配置了 | 从 HTTP Header 提取 UserID |
| 5 | **HeadersToContext** | keepHeadersInContext=true | 透传 Header 到 context |
| 6 | **CORS** | 始终 | Origin 检查（同源 or allowed_origins） |

---

## 关键跳转索引 {#quick-index}

| 目的 | 点击（直接跳行） |
|---|---|
| 改 WebSocket 路径前缀 | [WebSocket.HandlerPrefix 默认值](../internal/configtypes/types.go#L92) |
| 改端口 | [HTTP.Port 配置](../internal/config/config.go) |
| 禁用 WebSocket | [cfg.WebSocket.Disabled 判断](../internal/app/mux.go#L556) |
| 加新中间件 | [connChain 组装点](../internal/app/mux.go#L164) |
| 改连接数限制 | [ConnLimit 中间件](../internal/middleware/connlimit.go#L29) |
| 改 JWT 校验逻辑 | [OnClientConnecting](../internal/client/handler.go#L398) |
| 改 Connect Proxy | [Setup 中 connectProxyHandler 构建](../internal/client/handler.go#L132) |
| 改连接前的自动订阅 | [personal channel 自动订阅](../internal/client/handler.go#L504) |
| 改 Transport 实现 | [NewWebsocketHandler（centrifuge 库）](https://github.com/centrifugal/centrifuge/blob/main/handler_websocket.go#L147) |
| 改 Node 级 Connect 处理 | [Node.OnConnect 注册](../internal/client/handler.go#L237) |
| 改 Ping/Pong 配置 | [getPingPongConfig](../internal/app/mux.go#L429) |
| 改压缩配置 | [websocketHandlerConfig](../internal/app/mux.go#L444) |
| 改最大消息大小 | [MessageSizeLimit 默认 65536](../internal/configtypes/types.go#L100) |
| 加新路由 | [App.Mux 路由注册](../internal/app/mux.go#L110) |
| 看 HTTP Server 启动 | [serveHTTP](../internal/app/mux.go#L830) |
| 看 App 构建 8 phase | [app.New phase 列表](../internal/app/app.go#L228) |
| 看 App 启动 | [app.Start](../internal/app/lifecycle.go#L259) |
| 看 Node.Run | [centrifuge.Node.Run](https://github.com/centrifugal/centrifuge/blob/main/node.go#L335) |
| 看完整连接读循环 | [WebsocketHandler.ServeHTTP](https://github.com/centrifugal/centrifuge/blob/main/handler_websocket.go#L186) |
| 看 Connect 命令分发 | [handleConnect](https://github.com/centrifugal/centrifuge/blob/main/client.go#L2305) |

---

## 链路图（HTTP Upgrade → Connect Reply）

```
客户端 goroutine
  │
  │  ① HTTP GET /connection/websocket  (Upgrade: websocket)
  ▼
net/http.Server (TLS 握手后)
  │
  │  ② ServeMux.Hit("/connection/websocket")
  ▼
connChain:  ConnLimit ── 超限 → 429
            │
            ▼
           CORS ── Origin 不符 → 403
            │
            ▼
   WebsocketHandler.ServeHTTP
            │
            │  ③ websocket.Upgrader.Upgrade()
            │     ↓ 101 Switching Protocols
            │     ↓ websocket.Conn 建立
            ▼
   goroutine: handleConn()  (HTTP/1.1 独立 goroutine)
            │
            │  ④ newWebsocketTransport(conn)
            │     NewClient(ctx, node, transport)
            │     status = connecting
            │
            │  ⑤ conn.NextReader() → 读首帧
            │     → HandleReadFrame(c, r)
            │       → decoder.Decode() = Connect Command
            │         → c.HandleCommand(cmd)
            │           → dispatchCommand
            │             → handleConnect()
            │
            │  ⑥ connectCmd()
            │     → node.clientEvents.connectingHandler(c, ConnectEvent)
            │        → Centrifugo OnClientConnecting
            │           ├─ VerifyConnectToken  (JWT)
            │           ├─ or Connect Proxy
            │           ├─ or Anonymous/Insecure
            │           ├─ SingleConnection check
            │           └─ Auto-subscribe personal channel
            │     → 写回 Connect Reply (含 client sid, 服务端订阅列表)
            │
            │  ⑦ triggerConnect()
            │     → node.clientEvents.connectHandler(c)
            │        → Centrifugo OnConnect
            │           └─ 给 client 挂 OnRefresh/OnSubscribe/...
            │     → status = connected
            │
            │  ⑧ 后续帧: NextReader → HandleCommand (Subscribe/Publish/RPC/Refresh...)
```
