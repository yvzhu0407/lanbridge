# 连接维持方案

本文说明 LANBridge 从「进房」到「离开」期间，连接是靠什么维持的、各层频率是多少，
以及为什么是这些数字。

> 状态：已实施。L1 频率为实测数据，L2/L3 为当前代码的实际行为。

---

## 1. 连接由三层独立的心跳维持

它们是三条互不依赖的通道，混在一起看容易得出错误结论。

| 层 | 维持什么 | 谁在发 | 周期 | 可调 |
|---|---|---|---|---|
| **L1 planet 层** | 本机 ZeroTier 与 planet 根节点、与其他节点的可达性 | `zerotier-one` 内核 | **10 秒** | 否（内核常量） |
| **L2 房间业务层** | 房间还活着、我还在里面、我的授权有效 | 客户端页面 → 房间服务器 | 现状 3.5 秒 | 是 |
| **L3 数据面** | 成员之间能否直连（聊天、游戏流量） | 浏览器 → 成员虚拟 IP | 1.5 秒 | 是 |

**L1 断了，L2/L3 全部无效**；反之 L2 断了（服务器不可达），已建立的 ZeroTier 隧道仍能继续工作，
只是没法再感知房间状态。这个分离是刻意的，见 [ARCHITECTURE.md](ARCHITECTURE.md)。

---

## 2. 现状：各层实际频率

### 2.1 UDP 首选，TCP relay 兜底

LANBridge 的 ZeroTier 数据面仍优先使用 UDP 直连。对于屏蔽或限制 UDP 的网络，可以给客户端配置一个 TCP relay：

```json
{
  "server": "http://你的服务器:8800",
  "tcp_fallback_relay": "relay.example.com/443",
  "force_tcp_relay": false
}
```

也可以使用环境变量 `LANBRIDGE_TCP_FALLBACK_RELAY` 和 `LANBRIDGE_FORCE_TCP_RELAY`。客户端启动时会把配置写入 `local.conf`，并显式打开 `allowTcpFallbackRelay`。`force_tcp_relay` 只用于排障或明确受限的网络；正常部署应保持 `false`，让 ZeroTier 自动选择 UDP 直连或 TCP relay。

TCP relay 需要与当前 planet/ZeroTier 网络配套部署，不能把普通 HTTP 服务器地址直接填进去。配置变更需要重启 LANBridge 客户端后才会被 ZeroTier 实例读取。

使用项目内置服务器地址时，客户端会默认使用项目服务器的 `172.252.125.40/443` relay；自托管服务器必须在配置中填写自己的 relay，或通过 `LANBRIDGE_TCP_FALLBACK_RELAY` 覆盖。

### L1：planet 心跳（实测）

本机实例（端口 9995，连 `172.252.125.40:9993`）连续采样 `listpeers` 的
`preferred` 路径 `lastSend` 时间戳：

```
1793758264146
1793758272326   +8.18s
1793758282399  +10.07s
1793758292462  +10.06s
1793758302527  +10.07s
1793758312603  +10.08s
1793758324220  +11.62s
```

**稳定 10 秒**。这是 ZeroTier 内核的 HELLO 周期，任何外层代码都改不了，
`local.conf` 里也没有对应开关（我们只写 `primaryPort` 一项）。

实测 planet 单程延迟 200–260 ms（公网到自建根）。

### L2：房间业务层

| 定时器 | 周期 | 请求 | 服务端动作 |
|---|---|---|---|
| `pollRoomStatus`（未授权） | **2 s** | `GET /api/join/status` | 只在前几次调用控制器补授权 |
| `pollRoomStatus`（已授权） | **30 s** | `GET /api/join/status` | 只读库 + 每 30s 一次只读复核控制器（见 §5.1） |
| `loadMembersAndPing` | 4.5 s | `GET /api/room/members` | 只读查询，逐成员 ping |
| 业务心跳 | **60 s** | `POST /api/room/heartbeat` | 服务端节流后写库 |
| `syncZT` | 8 s | 本地 `zt-node -j listnetworks` | 本地进程调用，不经过服务器 |

关键：**授权成功后不再高频 PUT**，只在 30 秒节流下做一次只读复核（见 §5.1），
状态轮询降频到 30 秒同时用于感知房间销毁/被踢。

### L3：数据面

| 通道 | 周期 | 说明 |
|---|---|---|
| 聊天轮询 | 1.5 s | 浏览器直接 `GET http://<成员IP>:8890/chat/messages` |
| 成员延迟 | 随成员列表 | `GET /api/ping`，走本地 `ping` 命令或 peers 匹配 |

L3 只在房间视图打开且已拿到虚拟 IP 时才跑，离开房间立刻停止。

---

## 3. 为什么原来要 3.5 秒

改造前 `GET /api/join/status` 同时承担了三件事：查状态、保活、补授权。
其中补授权是**无条件**的——每次调用都 `PUT` + `GET` 控制器一遍。
所以「状态查询」实际是「每 3.5 秒把控制器重写一遍」，这才让高频成为必须。

---

## 4. 改造前的问题（已修复）

### 4.1 授权没有记忆（主因）

`server/main.go` 的 `handleJoinStatus` **每次被调用都无条件执行授权**：

```go
s.touchRoom(int64(roomID))
err = s.zt.AuthorizeMember(nwid, ztNodeID, ip)   // 每次都是 PUT + GET
```

`AuthorizeMember` 是一次 `PUT` 加一次确认 `GET`。也就是说这个"状态查询"接口，
实际上是"每 3.5 秒把控制器重写一遍"。

单用户稳态成本（1 vCPU 服务器实测：控制器 PUT+GET 13 ms，SQLite fsync 6.1 ms）：

| 项目 | 每次 | 频率 | 每秒 |
|---|---|---|---|
| 控制器 PUT + GET | 13 ms | 每 3.5 s | 3.7 ms |
| 保活写库 | ~6 ms | 每 3.5 s + 每 4.5 s | ~3.1 ms |
| **合计** | | | **~6.8 ms/s** |

即把一台 1 vCPU 机器的 CPU/DB 预算吃满约需 **110 个同时在房用户**。

### 4.2 保活和查询耦合

`touchRoom` 被挂在 `handleJoinStatus`、`handleRoomMembers` 等多处，
导致"谁被查询谁就写库"。查询本身是只读操作，不应该有写副作用。

### 4.3 高频轮询换来的收益极小

授权成功后，3.5 秒一次的轮询唯一能提前发现的是「房间被销毁 / 被踢」。这个信息
30 秒内得知完全够用——游戏本身还在跑，用户不会因为晚 26 秒看到提示而失败。

---

## 5. 已实施的方案

原则：**授权做一次，状态降频，保活独立并节流**。

### 5.1 授权只做一次

`members` 表加一列：

```sql
ALTER TABLE members ADD COLUMN authorized INTEGER DEFAULT 0;
```

沿用现有迁移方式（先 `PRAGMA table_info` 检查再 `ALTER TABLE`，见 `migrate()`）。

`handleJoinStatus` 改为：

```
查库 → 若 authorized=0：
          调 AuthorizeMember
          成功 → UPDATE members SET authorized=1，返回 authorized=true
          失败 → 保持 0，返回 authorized=false（客户端继续快轮询）
       若 authorized=1：
          直接返回 authorized=true（不碰控制器）
```

`leaveCurrent` 把成员删掉后，该行随之消失，重新进房会重新走一次授权。

> 注意：上面「若 authorized=1 就不碰控制器」的前提是**服务端账本与控制器实时状态永久一致**，
> 而这无法保证。账本一旦与控制器背离（成因不定：成员被删、网络重建等），DB 仍是 1，
> 客户端就会永远卡在 `REQUESTING_CONFIGURATION` 且无法自愈。已证实的缺陷是**从不复核**，
> 而非某种特定的"丢失"成因。现已改为「已授权成员按 30s 节流做一次**只读复核**
> （`CheckMember`，能区分成员缺失 / 网络缺失 / 暂时性故障）」：成员缺失则自动补授权，
> 网络缺失则只报告不盲补。完整复盘见 [`CONNECTIVITY-INCIDENT.md`](CONNECTIVITY-INCIDENT.md)。

### 5.2 状态轮询分两档

| 客户端状态 | 周期 | 目的 |
|---|---|---|
| 已进房、未授权 | **2 s** | 尽快完成授权闭环 |
| 已授权、已连接 | **30 s** | 感知房间销毁 / 被踢 |
| 不在房间 | 停止 | — |

实现上不是起两个定时器，而是让 `pollRoomStatus` 在 `finally` 里按当前状态
决定下一次的 `setTimeout` 间隔（单链自调度，避免重叠）。

### 5.3 保活独立并节流

新增 `POST /api/room/heartbeat`，只做保活，不碰控制器：

- 请求体：`{ping_ms, peers_ok}`（可选，仅用于诊断展示）；
- 服务端：**只在距上次写入超过 60 秒时才 `UPDATE`**；
- 客户端：**60 秒**一次。

`touchRoom` 从 `handleJoinStatus` / `handleRoomMembers` 中移除，只保留在
心跳路径和写操作（建/加/退房）里。

节流实现放服务端而不是客户端——客户端节流挡不住多端或多标签页。

### 5.4 GC 阈值保持不变，但要重新核对

现有两条规则（`runGC`，每 30 秒巡检一次）：

| 规则 | 条件 | 动作 |
|---|---|---|
| 1 | 房间 **0 人** 且 `last_active_at` 距今 ≥ 60 s | 销毁 |
| 2 | 任意房间 `last_active_at` 距今 ≥ 600 s | 销毁 |

改成 60 秒心跳后：

- 规则 1 不受影响（0 人房间本来就没人发心跳，判据是它创建/最后活动的时刻）；
- 规则 2 的最大空闲约为「心跳抖动 + 节流窗口」≈ 120 s，仍远低于 600 s，安全。

但要注意：**如果客户端关闭页面而没有走 `leave`**，成员行不会消失，房间会在
10 分钟后被规则 2 销毁。这与现状一致，不是新引入的行为。

---

## 6. 连接状态机

```
          ┌─────────┐
          │  idle   │  不在任何房间
          └────┬────┘
               │ POST /api/room/join  →  zt join <nwid>
               ▼
        ┌─────────────┐
        │ authorizing │  joined=true, authorized=false
        │  每 2 s 轮询 │  服务端每次尝试 PUT+GET 直到成功
        └──────┬──────┘
               │ 控制器确认 + 本地网络 status=OK + 拿到 IP
               ▼
        ┌─────────────┐
        │  connected  │  authorized=true
        │ 每 30 s 轮询 │  每 60 s 业务心跳
        └──────┬──────┘
               │ joined=false / 网络失效 / 主动离开
               ▼
          ┌─────────┐
          │  idle   │
          └─────────┘
```

关键点：**「已进房」和「已连接」是两个状态**。成员列表、聊天面板在
`authorizing` 阶段就已经渲染（只是输入禁用），否则 Windows 首次进房时
会出现「进房间后什么都没有」。

---

## 7. 频率总表

| 通道 | 改造前 | 现在 | 是否可调 |
|---|---|---|---|
| planet HELLO（L1） | 10 s | 10 s | 否，ZeroTier 内核 |
| 授权前状态轮询 | 3.5 s | 2 s | 是 |
| 授权后状态轮询 | 3.5 s | 30 s | 是 |
| 房间保活写入 | 随查询触发，3.5/4.5 s | 独立，60 s 且服务端节流 | 是 |
| 成员列表 | 4.5 s | 4.5 s | 是 |
| 聊天轮询（L3） | 1.5 s | 1.5 s | 是 |
| 本机 ZT 状态 | 8 s | 8 s | 是 |
| 服务端 GC 巡检 | 30 s | 30 s | 是 |

单用户稳态开销（估算）：

| 项目 | 改造前 | 现在 |
|---|---|---|
| 控制器请求 | 2 次 / 3.5 s | 2 次 / 进房一次 |
| SQLite 写 | ~2 次 / 3.5 s | ~1 次 / 60 s |
| 折合 | ~6.8 ms/s | ~0.2 ms/s |

同机并发上限从 ~110 提升到**受带宽和 ZeroTier 中继能力限制**，不再受 CPU/DB 限制。

---

## 8. 改动清单

| 文件 | 改动 |
|---|---|
| `server/main.go` | `migrate()` 加 `members.authorized`、`rooms.last_touch_at`；`handleJoinStatus` 增加授权记忆；`touchRoom` 移出查询路径并加 60 s 节流；新增 `handleRoomHeartbeat` 并注册 `POST /api/room/heartbeat` |
| `client/main.go` | 代理 `POST /api/room/heartbeat` 到远端 |
| `client/static/index.html` | `pollRoomStatus` 改为按状态自调度；新增 60 s 业务心跳；面板显示与 `joined` 解耦（见 §6） |

**不改**：ZeroTier 配置、GC 阈值、聊天协议、成员 ping 逻辑。

---

## 9. 验收

1. 进房到可用的耗时不变（授权前仍是 2 s 级轮询）；
2. 授权成功后，服务端日志中不再出现周期性的 `authorize room …` 报错/调用；
3. 停留 10 分钟后房间不被误销毁（规则 2 不触发）；
4. 关闭客户端页面不点「离开」，10 分钟后房间按规则 2 回收；
5. 单机模拟 50 个并发成员，服务器 CPU 占用与改造前对比（预期下降一个量级）。

---

## 10. 已知限制

- planet 心跳 10 秒不可调；如果公网抖动导致 HELLO 丢失，恢复靠 ZeroTier 自身的退避重连。
- 业务心跳依赖页面存活；WebView 被系统挂起时心跳会停，此时房间只能靠 10 分钟 GC 兜底。
- 本方案不解决「客户端崩溃后成员行残留」的问题，那是 `leave` 语义的一部分，需要单独的
  服务端超时清理策略。
