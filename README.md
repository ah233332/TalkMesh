# TalkMesh

用 Go 写的 TCP 即时通讯学习项目：自定义二进制协议 + 终端客户端 + 浏览器网页端，覆盖注册登录、在线状态、群聊、私聊、心跳和离线消息。

## 功能

- **终端客户端**：注册、登录、在线用户列表、群聊、私聊、心跳保活，输入支持带空格内容，收到私聊后自动回执
- **网页端**：注册、登录、左右分栏聊天页、在线用户列表、消息气泡、消息时间戳、发送无刷新、每 2 秒轮询刷新、群聊/私聊、回执提示、退出
- **服务端**：同时监听 TCP `8899` 和 HTTP `8900`，网页层复用同一套登录、在线表、消息和离线逻辑；密码用 bcrypt 哈希存储，网页 Cookie 设 `HttpOnly`，登录失败与注册尝试按 IP 限流
- **基础可靠性**：包长校验、读写超时、心跳清理、离线队列、身份以服务端连接为准、消息 ID、私聊收到后回执、私聊超时重发、私聊去重

## 截图

聊天页：左侧在线用户列表（点击可填入私聊对象）、群聊/私聊发送，右侧消息气泡、系统提示与时间戳。

![聊天页](docs/chat.png)

登录页与注册页。

![登录页与注册页](docs/screenshot.png)

## 技术栈

| 层 | 技术 |
| --- | --- |
| 语言 | Go 1.27 |
| TCP / HTTP | 标准库 `net`、`net/http`、`embed` |
| 存储 | Redis（redigo 连接池） |
| 前端 | 原生 HTML / CSS / JavaScript（`fetch` 轮询，无框架） |

## 架构

```text
浏览器 ──HTTP──> serve/web（Session + Cookie）
                    │ 自定义 TCP 协议
                    ▼
              serve（8899：登录、在线表、群聊/私聊、离线队列）──> Redis
                    ▲
终端客户端 ──TCP────┘
```

网页层相当于“另一个 IM 客户端”：浏览器不会说自定义协议，由 `serve/web` 在后台维持一条到 8899 的 TCP 连接。

## 项目结构

```text
TalkMesh/
├── client/                 # 终端客户端
│   ├── main/               # 登录/注册菜单
│   ├── model/              # 当前用户
│   └── process/            # 登录、注册、群聊、私聊、心跳
├── common/
│   ├── message/            # 协议结构体
│   └── utils/              # ReadPkg / WritePkg，BuildPkg 统一组包
├── serve/
│   ├── main/               # 启动 TCP 8899 + HTTP 8900、路由
│   ├── process/            # 登录、在线表、群聊/私聊、离线、心跳、登录/注册限流
│   ├── model/              # Redis 用户数据访问
│   └── web/                # 网页层
│       ├── web.go          # 路由、handler、/api/messages
│       ├── session.go      # Session、心跳、读循环、消息上限
│       └── static/         # 登录/注册/聊天页、CSS、JS（embed 打包）
├── loadtest/               # 压测工具：造数、清理、登录+心跳+群聊压测
├── ROADMAP.md
├── go.mod
└── README.md
```

## 快速开始

依赖：Go 1.27+、Redis（`127.0.0.1:6379`）。

准备测试账号：打开网页注册，或用终端客户端注册（密码 6–30 位）。Redis 里存的是 bcrypt 哈希，**不要**再用 `HSET users ...` 手工写明文密码。

启动服务端：

```bash
go run ./serve/main
```

服务端会同时监听：

- `127.0.0.1:8899`：TCP IM 协议
- `127.0.0.1:8900`：网页界面

浏览器打开 `http://127.0.0.1:8900`，注册并登录。登录后左栏发群聊/私聊，右栏每 2 秒自动刷新。

终端客户端：

```bash
go run ./client/main
```

## 配置

服务端所有可调参数都走环境变量，**不设置时使用默认值**，所以本机开发不用配任何东西：

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `TALKMESH_TCP_ADDR` | `127.0.0.1:8899` | TCP 监听地址 |
| `TALKMESH_WEB_ADDR` | `127.0.0.1:8900` | 网页监听地址 |
| `TALKMESH_REDIS_ADDR` | `localhost:6379` | Redis 地址 |
| `TALKMESH_REDIS_MAX_IDLE` | `16` | 连接池最大空闲连接数 |
| `TALKMESH_REDIS_MAX_ACTIVE` | `0` | 连接池最大连接数，`0` 表示不限制 |
| `TALKMESH_REDIS_IDLE_TIMEOUT` | `300` | 空闲连接超时（秒） |

临时换端口（PowerShell）：

```powershell
$env:TALKMESH_TCP_ADDR = '127.0.0.1:9999'
$env:TALKMESH_WEB_ADDR = '127.0.0.1:9998'
go run ./serve/main
```

`$env:` 只对当前终端窗口生效，关掉窗口或执行 `Remove-Item Env:TALKMESH_TCP_ADDR` 就恢复默认。

数值型变量写错（比如 `TALKMESH_REDIS_MAX_IDLE=abc`）不会让服务启动失败，只会打印一行提示并回落到默认值。

## 优雅退出

服务端收到 Ctrl+C（`os.Interrupt`）后按顺序收摊，不再被系统硬杀：

1. **停止接收新连接**——关掉 8899 的监听器，`Accept` 返回 `net.ErrClosed` 后跳出循环；
2. **关闭网页服务**——`http.Server.Shutdown` 关 8900 的监听器并等手上的请求做完，最多等 5 秒；
3. **清理连接**——关闭所有网页会话和已建立的 TCP 连接，让各自的 `processTCP` 协程醒来，执行 `defer` 里的“广播下线 + 从在线表删除”；
4. **等协程收尾**——用 `sync.WaitGroup` 等这些协程结束，同样最多等 5 秒，超时打印“等待超时，强制退出”。

正常退出**不会**打印 `网页服务退出err=`；那行只在 `ListenAndServe` 返回非 `ErrServerClosed` 的错误时出现。

已知取舍：网页会话的心跳、重发协程靠“下一次写失败”才退出（心跳最长 10 秒），它们不参与等待，进程退出时一并结束。

## 测试

```bash
go test ./...                 # 全部
go test ./common/utils -v     # 协议编解码
go test ./serve/process -v    # 登录/注册限流
go test ./serve/model -v      # UserDao（需要本机 Redis）
```

`common/utils` 与 `serve/process` 不依赖 Redis 和真实网络，连接用 `net.Pipe` 在内存里模拟；`serve/model` 需要本机 Redis。

当前覆盖：

- `common/utils`：`BuildPkg` 往返、`ReadPkg` 正常/半包/0 包/超长包、`WritePkg` 正常/空包/超长包、`IPFromAddr`；
- `serve/process`：登录限流 5 次失败拒绝、窗口过期恢复、成功清零、不同 IP 隔离；注册限流 5 次后拒绝、50 个并发只放行 5 个；
- `serve/model`：`GetUserById` 命中/未命中；`Login` 密码正确、密码错误、用户不存在；`Register` 正常注册且能登录、重复注册不覆盖原密码、50 个并发注册同一 id 只成功一个。

`UserDao` 测试连的是 **Redis 15 号库**（生产数据在 0 号库），每个测试开头 `FLUSHDB`，不会碰到真实用户。本机没启动 Redis 时这组测试会自动 `SKIP`，`go test ./...` 仍然是绿的。

## 压测

`loadtest/` 是一个独立小程序，复用 `common` 的协议编解码，模拟 n 个客户端跑完「登录 → 心跳 → 群聊」，输出分位数与自校验。服务端要先跑起来。

```bash
go run ./loadtest -n 100 -seed                            # 造 100 个压测用户（900001 起，密码 123456）
go run ./loadtest -n 100 -runtest -mode gp -interval 1s   # 30 秒群聊压测
go run ./loadtest -n 100 -clean                           # 删除压测用户及其离线消息队列
```

| 参数 | 说明 |
| --- | --- |
| `-n` | 客户端数，**不要超过 120**（原因见「已知限制」） |
| `-seed` / `-clean` | 造数 / 清理，做完即退出 |
| `-runtest` | 跑 30 秒测试 |
| `-mode` | `idle` 只发心跳，`gp` 发群聊 |
| `-interval` | `gp` 模式每条群聊的间隔，默认 `5s` |

报告包含：成功 / 失败数、登录耗时分位数（min / p50 / p95 / p99 / max）、四类消息计数、**群聊验算**（收到 ÷ 发出，理论 ≈ 在线人数）、吞吐、失败原因 Top5。

两处自校验会主动报警：四类消息之和 ≠ 各客户端收到总数，说明收包协程的 `switch` 漏了类型；群聊比值明显偏离在线人数，说明消息被丢、被重复计，或压测器自己在收尾时丢了数据。

> 压测结论（两个瓶颈：124 人设计墙、约 16,000 条/秒性能墙）见 [ROADMAP.md](ROADMAP.md)「压测结论」。

## 协议

每条消息 = **4 字节大端长度 + JSON 消息体**。

外层统一是 `Message`，`Data` 里再放一层业务 JSON：

```go
type Message struct {
    Type string `json:"type"`
    Data string `json:"data"`
}
```

一个登录包：

```json
{"type":"LoginMes","data":"{\"userId\":114514,\"userPwd\":\"qwe\"}"}
```

主要消息类型：

| 类型 | 方向 | 作用 |
| --- | --- | --- |
| `LoginMes` / `LoginResMes` | 双向 | 登录；`LoginMes` 可带 `clientIp`（网页端填浏览器 IP，终端留空用连接 IP）；响应带 `code`（200 / 403 / 429 / 500 / 505）和在线用户列表 `users` |
| `RegisterMes` / `RegisterResMes` | 双向 | 注册；`code` 200 成功 / 400 已存在 / 401 参数不合法 / 429 请求过多 |
| `NotifyUserStatusMes` | 服务端 → 客户端 | 上下线通知，含 `userId` / `userName` / `status` |
| `SmsGPMessage` / `SmsTransferMes` | 双向 | 群聊请求与转发 |
| `SmsToUserMes` / `SmsToUserTransferMes` / `SmsToUserResMes` | 双向 | 私聊请求、转发、结果 |
| `SmsAckMes` / `SmsAckTrsMes` | 双向 | 私聊回执：接收方确认收到，服务端转发给原发送者，带回被确认消息的 `messageId` |
| `PingMes` / `PongMes` | 双向 | 心跳 |

群聊、私聊消息都带 `messageId`（格式 `用户ID-序号`），由发送方生成，服务端原样转发；回执带回这个 ID，用来对应“哪一条消息被收到”。

代码里统一用 `utils.BuildPkg(msgType, payload)` 组装外层 `Message`，返回的字节可以直接交给 `WritePkg`，不需要在每个业务函数里手写两次 `json.Marshal`。

协议细节见 `common/message/message.go`。

## 消息可靠性

1. 发送方为每条私聊生成 `messageId`，**发送前**登记到待确认表；
2. 服务端回 `200`（在线转发成功）或 `201`（已存离线）；
3. 接收方收到私聊后回 `SmsAckMes`，带回原消息的 `messageId`；
4. 发送方收到回执后删除待确认项；3 秒内没收到就重发，最多 3 次；
5. 重发 3 次仍未确认，打印“已放弃”，不再重发。

已知不足：终端与网页端均已按 `messageId` 去重；`201` 的离线消息不重发。

## 登录与注册限流

按 **IP** 计数，用来防暴力猜密码、防批量注册，同时避免攻击者反复触发 bcrypt 消耗 CPU。

### 登录

1. 终端用连接自身的 IP，网页用 `r.RemoteAddr`（经 `clientIp` 字段传给 TCP 服务端）；
2. 固定窗口 **1 分钟**，窗口内最多 **5 次失败**；第 6 次直接返回 `429`，不再查 Redis、不做 bcrypt；
3. 登录成功清零；
4. 只统计凭据失败（`403` 密码错误、`500` 用户不存在）；Redis 故障（`505`）不计入，避免一次服务端抖动把所有 IP 锁死；
5. 后台每分钟清理过期记录，避免 map 无限增长。

### 注册

1. 与登录共用同一套计数器，但 key 加 `register:` 前缀，两者互不影响；
2. **每次尝试都计数，成功也计数、不清零**——注册的“成功”本身就是批量注册要限制的行为；
3. 第 6 次尝试返回 `429`，窗口过期后自动恢复；
4. `tryRegister` 在**同一把锁内**完成“检查 + 占位”，并发下也严格只放行 5 个，不会出现 check-then-act 竞态。

### 两端

网页层把 `429` 翻译成 HTTP `429 Too Many Requests`；终端客户端直接打印服务端返回的错误文案。

已知取舍：NAT 后多人共享一个 IP 会互相影响；登录是“失败才计数”的两段式，并发突发可能在计数写入前短暂突破 5 次（上限为并发数），注册已用原子占位规避。

## 网页接口

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| `GET` | `/` | 登录页 |
| `GET` / `POST` | `/register` | 注册页 / 提交注册 |
| `POST` | `/login` | 登录并写 Cookie |
| `GET` | `/chat` | 聊天页 |
| `GET` | `/api/messages` | 当前会话消息 JSON，供页面轮询 |
| `POST` | `/sendall` / `/sendone` | 发群聊 / 私聊 |
| `GET` | `/logout` | 退出并清理会话 |

`/api/messages` 返回 `me` 和 `messages`，`messages` 里每条带 `type`（`group` / `private` / `notify` / `result`）和 `time`（收到消息的时刻，补发/轮询时不会变化），前端据此渲染气泡或系统提示。

## 已知限制

- 同一个浏览器只能登录一个账号（Cookie 按域名共享）；测试多账号请用无痕窗口或不同浏览器 Profile。
- 同一账号多端登录会互相覆盖在线表，旧连接可能残留到超时或手动退出。
- 密码已用 bcrypt 哈希存储，Redis 中不再保存明文。
- Cookie 已设 `HttpOnly`；本机是 HTTP，`Secure` 未开启，部署到 HTTPS 后应补上。
- 私聊回执已带消息 ID；未收到 ACK 时会每 3 秒重发、最多 3 次。终端与网页端均已按 ID 去重，重发不会重复显示。服务端尚未校验“回执人是否真的收到过该消息”。
- 登录/注册限流按 IP 计数：本机测试时终端和网页都来自 `127.0.0.1`，会共用同一个桶；计数在内存里，重启服务端即清空。
- **在线人数硬上限约 124 人**：登录响应里的 `LoginResMes.Users` 携带全部在线用户，人数越多包越大；128 人时响应 8393B 已超过 `utils.Transfer.Buf` 的 8096B，`WritePkg` 拒绝，服务端关连接，客户端只看到 `t.Conn ioreadfull err=EOF`。
- **群聊是平方级广播**（每人发给所有在线用户）：100 人在线时投递上限约 **60,000 条/秒**（最优点 `-interval 150ms`；把包合并成一次 `Write` 之前是 16,000）。再往上压会「回弯」，吞吐反而下降。剩余瓶颈疑为 `utils.WritePkg` 的全局锁，详见 [ROADMAP.md](ROADMAP.md)「压测结论」。

## 开发计划

见 [ROADMAP.md](ROADMAP.md)。

## 说明

本项目用于学习 Go 网络编程、协议设计、并发与 Web 接入，尚未达到生产级聊天系统的标准。

## 许可证

[MIT](LICENSE)
