前端项目在：
# Centrifugo RawDevice 实时通讯监控与消息调试功能

## 一、项目背景

项目基于 `youyunyouyu/centrifugo` 的 `dev` 分支二次开发。

目前已经实现 RawDevice 基础监控功能，包括：

- RawDevice 连接统计。
- 已认证、认证中、认证失败统计。
- 设备连接列表。
- Device ID、Client ID、连接状态、IP、连接时长。
- 上下行消息统计。

本次需要在现有基础上增加实时通讯监控和消息调试功能。

开发原则：

1. 保留现有 RawDevice 监控功能。
2. 优先复用现有 Admin API。
3. 不修改设备原有 WebSocket 通讯协议。
4. 使用 Centrifugo 官方 JavaScript SDK `centrifuge-js`。
5. 不开发额外的消息转发代理。
6. 不向浏览器暴露 Admin API Key。

---

# 二、设备列表页面改造

## 2.1 搜索栏增加监听按钮

在现有 RawDevice 搜索栏增加「监听」按钮。

行为：

- 输入 Device ID 后，点击监听。
- 打开对应设备的独立通讯监控页面。
- 未输入 Device ID 时提示用户输入。

建议路由：

`/admin/rawdevice/monitor?device_id={device_id}`

## 2.2 设备连接列表增加操作

每条设备连接增加两个操作：

### 监控通讯

- 打开当前设备的通讯监控页面。
- 传递 Device ID 和 Client ID。
- 自动建立 Monitor 连接。
- 默认订阅设备的两个频道。

### 断开连接

调用现有 Centrifugo Admin API 的 disconnect 方法。

要求：

- 二次确认。
- 显示 Device ID、Client ID、Remote IP。
- 精确断开指定 Client ID。
- 不影响同一 Device ID 的其他连接。
- 操作成功后刷新设备连接列表。

---

# 三、Monitor 用户与连接认证

点击监听后创建独立 Monitor 用户。

## 3.1 用户命名

采用随机 UUID：

`monitor-{uuid}`

例如：

`monitor-7f83a9c2-8d21-4e65-a932`

要求：

- 每次打开监控页面创建独立用户。
- 不同管理员之间相互独立。
- 同一设备可以被多个管理员同时监听。

## 3.2 Connection Token

由 Admin 后端生成 Centrifugo 客户端 Connection JWT。

要求：

- 使用当前 Centrifugo 客户端 JWT 签名配置。
- sub 为 Monitor 用户 ID。
- exp 为当前时间加 24 小时。
- info 可以记录监控用途及 Device ID。
- Monitor 用户不开放不必要的客户端发布权限。

注意：这里使用 Connection Token，不使用 Subscription Token。

## 3.3 新增接口

建议：

`POST /admin/rawdevice/monitor/session`

返回：

```json
{
  "user_id": "monitor-7f83a9c2-8d21-4e65-a932",
  "connection_token": "eyJhbGciOiJIUzI1NiJ9...",
  "expires_at": 1797150000,
  "device_id": "394"
}
```

复用现有 Admin 登录认证体系。

不要将 Centrifugo Admin API Key 返回给浏览器。

---

# 四、centrifuge-js 监听连接

使用官方 JavaScript SDK。

连接地址使用现有 Centrifugo WebSocket 地址。

示例：

```typescript
import { Centrifuge } from "centrifuge";

const client = new Centrifuge(
  "wss://你的centrifugo域名/connection/websocket",
  {
    token: connectionToken,
  }
);

client.on("publication", (ctx) => {
  // 接收服务端动态订阅的 Publication
});

client.on("connected", (ctx) => {
  // 保存实际 Client ID
});

client.on("disconnected", (ctx) => {
  // 更新连接状态
});

client.connect();
```

注意：

采用 Server-side Subscription，因此：

- 不调用 `client.newSubscription()`。
- 通过 `client.on("publication")` 接收消息。
- 使用 Admin API 控制订阅。

---

# 五、频道订阅管理

## 5.1 默认订阅

Device ID 为 394 时，默认订阅：

`$device:394:cmd`

`$device:394:event`

等待 Monitor 客户端连接成功，获取实际 Client ID 后，再调用 Admin API 订阅。

## 5.2 Admin API subscribe

使用现有 `/admin/api`。

示例：

```json
{
  "method": "subscribe",
  "params": {
    "user": "monitor-7f83a9c2",
    "client": "monitor_client_id",
    "channel": "$device:394:cmd"
  }
}
```

第二个频道同样执行订阅。

## 5.3 频道管理功能

监控页面左侧显示频道列表。

支持：

- 显示已订阅频道。
- 添加自定义频道。
- 取消订阅。
- 显示订阅状态。
- 订阅失败后重试。
- 防止重复订阅。

取消订阅调用：

```json
{
  "method": "unsubscribe",
  "params": {
    "user": "monitor-7f83a9c2",
    "client": "monitor_client_id",
    "channel": "$device:394:cmd"
  }
}
```

动态添加和取消频道不需要重新生成 Connection Token。

## 5.4 重连恢复

网络恢复后：

- 使用 SDK 的重连机制。
- 获取新的实际 Client ID。
- 重新调用 Admin API subscribe。
- 恢复用户当前启用的全部频道。
- 不要无条件重新订阅用户已经取消的频道。

---

# 六、实时消息展示

监控页面采用三部分布局：

1. 频道管理区域。
2. 实时消息列表。
3. 消息详情区域。

## 6.1 统一消息协议

消息外壳：

```json
{
  "message_type": 1,
  "payload": {
    "type": "PClient/Auth/ping",
    "code": 200,
    "data": "pong222",
    "message": "success"
  },
  "success": true
}
```

Publication 中的 Channel 从 `ctx.channel` 获取，消息内容从 `ctx.data` 获取。

## 6.2 消息展示规则

核心要求：去掉统一外壳，只展示 Payload。

例如实际收到：

```json
{
  "message_type": 1,
  "payload": {
    "type": "PClient/Auth/ping",
    "code": 200,
    "data": "pong222",
    "message": "success"
  },
  "success": true
}
```

界面只展示：

```json
{
  "type": "PClient/Auth/ping",
  "code": 200,
  "data": "pong222",
  "message": "success"
}
```

但保留以下元数据：

- 消息时间。
- Channel。
- message_type。
- success。
- 消息方向。

如果输入中包含额外的 channel/data 包装结构，需要兼容解析。

如果消息结构异常，不允许直接丢弃，应展示原始内容。

## 6.3 JSON 展示

使用 JSON Tree 组件：

- 自动美化。
- Object 和 Array 展开、收缩。
- 默认展开第一层。
- 不同数据类型使用不同颜色。
- 支持复制完整 Payload。
- 支持单条消息展开和收缩。
- 超长内容支持折叠。

## 6.4 消息列表控制

支持：

- 暂停展示。
- 恢复展示。
- 清空消息。
- 自动滚动到底部。
- Channel 筛选。
- 关键字搜索。
- 消息数量统计。
- 消息总大小统计。

默认最多缓存最近 1000 条。

暂停展示不取消频道订阅。

---

# 七、发布消息功能

这是本次新增的重要功能。

## 7.1 发布频道必须可编辑

在消息监控区域增加「发送消息」按钮。

点击后打开发布消息编辑面板。

包含：

1. 发布 Channel 输入框。
2. 消息类型选择。
3. Payload JSON 编辑器。
4. 发布按钮。

### 默认 Channel

根据当前 Device ID 自动生成：

`$device:{device_id}:event`

例如：

`$device:394:event`

注意：

**发布 Channel 必须允许用户编辑。**

用户可以将默认频道修改为：

- `$device:394:event`
- `$device:394:cmd`
- `$device:394:其他自定义频道`

不能将发布频道写死为 cmd，也不能限制只能发布到 event。

建议提供恢复默认频道按钮。

默认频道始终根据当前监控的 Device ID 动态生成。

## 7.2 Payload 编辑

第一版支持 JSON 消息。

用户只需要编辑业务 Payload，不需要手动填写通讯外壳。

示例：

```json
{
  "type": "PClient/Auth/ping",
  "code": 200,
  "data": "ping",
  "message": "test"
}
```

支持 JSON 格式校验。

校验失败时禁止发布，并显示错误位置。

## 7.3 自动封装消息外壳

选择 message_type=1 时，前端自动生成：

```json
{
  "message_type": 1,
  "payload": {
    "type": "PClient/Auth/ping",
    "code": 200,
    "data": "ping",
    "message": "test"
  },
  "success": true
}
```

外壳规则：

- message_type：1 表示 JSON。
- payload：用户编辑的业务 JSON。
- success：默认 true。

## 7.4 调用 Admin API publish

发布时调用现有 Centrifugo Admin API。

示例：

```json
{
  "method": "publish",
  "params": {
    "channel": "$device:394:event",
    "data": {
      "message_type": 1,
      "payload": {
        "type": "PClient/Auth/ping",
        "code": 200,
        "data": "ping",
        "message": "test"
      },
      "success": true
    }
  }
}
```

要求：

- channel 使用用户当前编辑的值。
- data 使用自动封装后的通讯结构。
- Admin API 调用由后端完成。
- 浏览器不持有 Admin API Key。
- 发布前校验频道格式和管理员权限。
- 发布成功显示成功提示。
- 发布失败保留编辑内容。
- 支持重复发送。

## 7.5 发送记录

发布成功后，在消息列表中增加一条本地发送记录。

显示：

- 发送时间。
- 发布 Channel。
- Payload。
- 发送方向标识。

特别注意：

Admin API 返回 publish 成功，只代表 Centrifugo 接受了发布请求，不代表设备已经收到或处理成功。

本地发送记录必须与实际收到的 Publication 区分，不能重复计算成两条真实接收消息。

## 7.6 二进制消息

message_type=2 表示二进制消息。

第一版先完成 JSON 消息发布。

保留二进制消息扩展能力，但必须先检查设备现有协议的二进制编码方式，不允许直接将二进制数据当作普通 JSON 字符串发布。

---

# 八、断开连接与关闭监控

注意区分两种操作。

## 8.1 断开设备

调用 Admin API disconnect。

目标是设备真实 Client ID。

不影响 Monitor 用户。

## 8.2 关闭监控

调用 Admin API disconnect。

目标是 Monitor 用户及其实际 Client ID。

同时：

- 关闭 centrifuge-js 客户端。
- 清理前端消息缓存。
- 清理频道订阅状态。
- 释放页面事件监听。
- 服务端清理异常监控会话。

Token 24 小时有效，但页面关闭时应立即清理，不必等待 Token 过期。

---

# 九、推荐页面布局

桌面端建议：

顶部：
- Device ID。
- Client ID。
- 设备连接状态。
- Monitor 连接状态。
- 监听时间。
- 消息数量。

左侧：
- 已订阅 Channel。
- 添加频道。
- 取消订阅。

右侧：
- 实时消息列表。
- 时间。
- Channel。
- 接收/发送方向。
- JSON Payload。
- 展开、收缩、复制。

消息详情：
- 完整 Payload。
- message_type。
- success。
- 消息大小。

发布面板：
- 可编辑 Channel。
- 默认 `$device:{device_id}:event`。
- 消息类型。
- Payload JSON 编辑器。
- 发布按钮。

---

# 十、代码开发前必须检查的内容

开始修改代码前，先检查当前 dev 分支：

1. RawDevice Monitoring API 的现有实现。
2. `/admin/api` 的实际调用和认证方式。
3. `subscribe`、`unsubscribe`、`disconnect`、`publish` 的现有参数。
4. 当前 Connection JWT 的签名密钥配置。
5. Centrifugo 客户端 Token 生成逻辑。
6. RawDevice 实际发布频道。
7. `$device:{id}:cmd` 和 `$device:{id}:event` 的发布实现。
8. 当前 Admin 前端路由和组件结构。
9. 当前项目使用的前端技术栈及依赖版本。

不要仅根据本需求文档假设接口已经存在。

发现接口或参数不一致时，优先适配现有代码，避免重复实现。

---

# 十一、验收标准

1. 搜索栏监听按钮正常。
2. 设备列表监控通讯正常。
3. 设备断开连接正常。
4. 能创建随机 Monitor 用户。
5. Connection Token 有效期 24 小时。
6. centrifuge-js 独立连接成功。
7. 默认订阅 cmd 和 event。
8. 可以动态添加和取消频道。
9. 网络重连后恢复有效订阅。
10. 能实时接收 Publication。
11. 展示时自动去除通讯外壳，只展示 Payload。
12. JSON 可以展开、收缩、复制。
13. 消息列表支持暂停、清空、搜索。
14. 发布 Channel 可编辑。
15. 默认发布 Channel 为 `$device:{device_id}:event`。
16. 发布消息自动封装统一通讯外壳。
17. 发布消息通过 Admin API publish。
18. 发布成功和设备实际收到消息能够区分。
19. 关闭监控能够清理 Monitor 连接。
20. 多管理员可以同时监听同一设备。
21. 不影响现有 RawDevice 连接和统计功能。

## 十二、开发执行要求

采用分阶段实施：

第一阶段：完成 Monitor 用户、Connection JWT、centrifuge-js 连接和频道订阅。

第二阶段：完成实时消息列表、JSON 展示和消息管理。

第三阶段：完成可编辑发布频道、Payload 编辑器和 Admin API publish。

第四阶段：完成断开连接、会话清理、异常处理和完整测试。

每个阶段完成后运行项目原有测试、Lint 和构建。

优先保证现有功能不回归，不要为了实现监控功能大规模重构 Centrifugo 核心代码。

最终提交代码变更说明、接口说明、测试结果和部署注意事项。