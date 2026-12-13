# TalkMesh

用 Go 从零实现的即时通讯系统：自定义 TCP 二进制协议、终端客户端、浏览器网页端，附带一套压测工具。

覆盖注册登录、在线状态、群聊、私聊、心跳保活、离线消息，以及由消息 ID / 回执 / 超时重发 / 去重组成的可靠性链路。除 Redis 外只用标准库，没有 Web 框架，网页前端也是原生 HTML + CSS + JavaScript。

## 特性

**客户端**

- 终端客户端：注册、登录、在线用户列表、群聊、私聊、心跳保活
- 网页客户端：登录注册、左右分栏聊天、消息气泡与时间戳、每 2 秒轮询刷新、发送无刷新

**服务端**

- 单进程同时监听 TCP `8899`（自定义协议）与 HTTP `8900`（网页），共用同一套业务逻辑
- 在线用户表、上下线广播、离线消息队列（每人保留最近 100 条）
- 密码 bcrypt 哈希存储，网页 Cookie 设 `HttpOnly`
- 登录失败与注册尝试按 IP 限流，注册用原子占位避免并发超额
- 结构化日志（`log/slog`），支持级别开关与 text / json 两种格式
- Ctrl+C 优雅退出：停监听 → 关网页 → 清理连接 → 等协程收尾

**协议与可靠性**

- 每包 4 字节大端长度头 + JSON 正文，`io.ReadFull` 精确切分，带包长上限校验
- 私聊消息带唯一 ID（`用户ID-序号`），接收方回 ACK，发送方 3 秒未收到即重发（最多 3 次），两端按 ID 去重
- 应用层心跳检测断线，连接断开自动移出在线表并广播下线

## 截图

左侧在线用户列表与聊天区域：

![聊天页](docs/chat.png)

登录页与注册页：

![登录页与注册页](docs/screenshot.png)

## 快速开始

依赖：Go 1.27+、Redis（默认 `127.0.0.1:6379`）。

```bash
# 1. 启动服务端（同时监听 8899 与 8900）
go run ./serve/main

# 2. 终端客户端
go run ./client/main
```

浏览器打开 `http://127.0.0.1:8900` 即可注册登录。账号请通过客户端或网页注册（Redis 中存的是 bcrypt 哈希，不能手工写入明文密码）。

## 部署（Docker）

一条命令起整套（服务端 + Redis）。服务器上只需要 Docker 和 Docker Compose——不用装 Go，也不用装 Redis。

### 前提条件

- Docker 24+ 与 Compose v2（`docker compose version` 有输出即可）
- 能拉取 `golang:1.27-alpine`、`alpine:3.22`、`redis:7-alpine`。国内网络常在 `docker pull` 卡住，先给 daemon 配镜像加速（`/etc/docker/daemon.json`）：

  ```json
  {
    "registry-mirrors": ["https://docker.m.daocloud.io", "https://docker.1ms.run"]
  }
  ```

  改完 `sudo systemctl restart docker`。
- 宿主机 8899 / 8900 没被占用。被占了就改 `docker-compose.yml` 里 `ports` 的**左边**（宿主侧端口），右边是容器内端口，不动。
- 宿主机是 arm64（比如 Mac M 系列）时，想产出与 amd64 一致的镜像，需要给服务加 `platform: linux/amd64`。

### 快速开始

```bash
git clone https://github.com/ah233332/TalkMesh.git
cd TalkMesh
docker compose up -d --build     # 首次会构建镜像
docker compose ps                # 两个容器都应显示 (healthy)
```

浏览器打开 `http://<服务器IP>:8900`，注册一个账号即可使用。8899 是自定义 TCP 协议端口（终端客户端用），8900 是网页端口。

> 仓库是公开的，`git clone` 不需要账号。国内机器如果 `clone` 卡在 https，可改用 SSH：`git clone git@github.com:ah233332/TalkMesh.git`（需要配一把只读部署密钥）。

### 运维命令

```bash
docker compose ps                 # 状态
docker compose logs -f talkmesh   # 跟日志（Ctrl+C 只退出查看，不停容器）
docker compose restart talkmesh   # 重启
docker compose down               # 停并删除容器；数据在卷里，不会丢
docker compose up -d              # 再起来
```

### 镜像怎么做的（`Dockerfile`）

多阶段构建：

1. **构建阶段**（`golang:1.27-alpine`）：先拷 `go.mod` / `go.sum` 下载依赖，再拷源码，`go build` 出静态二进制。
2. **运行阶段**（`alpine:3.22`）：只把那个二进制拷进来。

最终镜像约 10MB，而 `golang` 镜像本身 380MB 留在构建阶段。运行镜像里没有编译器、没有源码、没有 Go 命令——线上也不可能有人"顺手在容器里编译一下"。

部署时踩出来的几个细节：

- `GOPROXY=https://goproxy.cn,direct`：容器里直连 `proxy.golang.org` 会 `connection refused`。
- alpine 的 apk 源先换成国内镜像，否则 `apk add tzdata` 拉不到索引。
- `ENV TZ=Asia/Shanghai` 必须和 `tzdata` 一起：只设 `TZ` 不装时区数据库，Go 查不到规则会**静默回落到 UTC**，构建和运行都不报错。
- `go.mod` / `go.sum` 单独先 `COPY` 一次，是为了让「下载依赖」这一层被缓存：之后改业务代码，依赖不用重下。

### 容器怎么摆（`docker-compose.yml`）

| 服务 | 说明 |
| --- | --- |
| `redis` | 带健康检查（`redis-cli ping`），数据挂在具名卷 `redis-data` 上 |
| `talkmesh` | 从本目录构建，端口 8899 / 8900，`TALKMESH_REDIS_ADDR=redis:6379` |

- Redis 地址写**服务名** `redis:6379`，由 compose 的内网 DNS 解析，不依赖 IP；Redis 不对宿主机暴露端口。
- `talkmesh` 等 Redis 变成 `service_healthy` 才启动，而不是"容器一起来就起"。
- 容器里的监听地址必须是 `0.0.0.0`（`TALKMESH_TCP_ADDR` / `TALKMESH_WEB_ADDR`）：默认的 `127.0.0.1` 在容器里指容器自己，端口映射进来的连接会被拒。
- `restart: unless-stopped`：崩溃或机器重启后自动拉起，手动 `docker compose stop` 的不会自动复活。
- 日志限制 `max-size: 100m` / `max-file: 3`，避免 json 日志无限增长写满磁盘。

### 已验证的行为

| 场景 | 结果 |
| --- | --- |
| 注册 / 登录 / 聊天 | 浏览器可用 |
| `docker compose down` 后再 `up -d` | 账号数据仍在（具名卷持久化） |
| `docker compose stop` | 日志出现「所有连接已优雅退出」 |
| 容器内杀掉主进程 | 自动重启（`restart` 策略生效） |
| 日志时间 | 东八区（`+08:00`） |

优雅退出的前提是程序同时监听 `SIGINT` 和 `SIGTERM`：`docker stop` 默认发 `SIGTERM`，只监听 `SIGINT` 的程序会被直接杀掉，收尾逻辑一行都不会执行。

## 架构

```text
浏览器 ──HTTP──> serve/web（Session + Cookie）
                    │ 自定义 TCP 协议
                    ▼
              serve（8899：登录、在线表、群聊/私聊、离线队列）──> Redis
                    ▲
终端客户端 ──TCP────┘
```

`serve/web` 相当于另一个 IM 客户端：浏览器不会说自定义协议，因此由它在后台为每个会话维持一条到 8899 的 TCP 连接。

```text
TalkMesh/
├── client/        # 终端客户端：登录注册菜单、在线列表、群聊私聊、心跳
├── common/
│   ├── logger/    # 全局日志：级别 + text/json
│   ├── message/   # 协议结构体
│   └── utils/     # ReadPkg / WritePkg / BuildPkg
├── serve/
│   ├── main/      # 启动 TCP 与 HTTP、路由、优雅退出
│   ├── process/   # 登录注册、在线表、群聊私聊、离线消息、心跳、限流
│   ├── model/     # Redis 用户数据访问
│   └── web/       # 网页层：Session、轮询接口、静态页（embed 打包）
├── loadtest/      # 压测工具：造数、清理、登录 + 心跳 + 群聊压测
└── ROADMAP.md     # 开发计划与完整压测数据
```

## 协议设计

每条消息 = **4 字节大端长度 + JSON 正文**。外层统一是 `Message`，`Data` 中是业务 JSON：

```go
type Message struct {
    Type string `json:"type"`
    Data string `json:"data"`
}
```

| 类型 | 作用 |
| --- | --- |
| `LoginMes` / `LoginResMes` | 登录；响应带状态码与在线名单（50 人/页分页，需读到 `page == allpage`） |
| `RegisterMes` / `RegisterResMes` | 注册 |
| `NotifyUserStatusMes` | 上下线广播 |
| `SmsGPMessage` / `SmsTransferMes` | 群聊请求与转发 |
| `SmsToUserMes` / `SmsToUserTransferMes` / `SmsToUserResMes` | 私聊请求、转发、结果 |
| `SmsAckMes` / `SmsAckTrsMes` | 私聊回执 |
| `PingMes` / `PongMes` | 心跳 |

业务代码统一用 `utils.BuildPkg(msgType, payload)` 组包，不重复手写 `json.Marshal`。

## 性能

`loadtest/` 模拟 n 个客户端跑「登录 → 心跳 → 群聊」，服务端与压测器同机，30 秒窗口、100 人在线：

| 群聊间隔 | 投递（条/秒） | 比值 | Pong |
| --- | --- | --- | --- |
| 150ms | 63,596 | 99.2 | 200 |
| 100ms | 95,371 | 99.1 | 200 |
| 50ms | 187,045 | 98.2 | 200 |
| 25ms | 229,540 | 91.7 | 200 |

> 比值 = 每条消息实际送达人数 ÷ 在线人数；`Pong` 每人 2 次表示读路径未被堵住。

三次经过压测验证的优化：

1. **合并写**：长度头与正文拼进同一块内存、一次 `Write` 发出，单条投递 60µs → 19µs。
2. **删掉全局写锁**：锁原本用于堵「长度头和正文分两次写」之间的缝隙；合并写之后 `net.Conn` 本身允许并发调用，锁已无事可做。100ms 组 5.2 万 → 9.5 万条/秒。
3. **登录响应分页**：`LoginResMes` 原先携带全部在线用户，超过 124 人就会超出 8KB 单包上限；改为 50 人/页后，200 人同时登录零失败。

25ms 组已出现回弯（发送量只有理论值的 66%），同机同测的合成上限约 23 万条/秒。完整曲线与归因见 [ROADMAP.md](ROADMAP.md)。

## 配置

所有参数走环境变量，不设置时使用默认值，本机开发无需配置：

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `TALKMESH_TCP_ADDR` | `127.0.0.1:8899` | TCP 监听地址 |
| `TALKMESH_WEB_ADDR` | `127.0.0.1:8900` | 网页监听地址 |
| `TALKMESH_REDIS_ADDR` | `localhost:6379` | Redis 地址 |
| `TALKMESH_REDIS_MAX_IDLE` | `16` | 连接池最大空闲连接数 |
| `TALKMESH_REDIS_MAX_ACTIVE` | `0` | 连接池最大连接数，`0` 表示不限制 |
| `TALKMESH_REDIS_IDLE_TIMEOUT` | `300` | 空闲连接超时（秒） |
| `TALKMESH_LOG_LEVEL` | `info` | 日志级别：`debug` / `info` / `warn` / `error` |
| `TALKMESH_LOG_FORMAT` | `text` | 日志格式：`text` 或 `json` |

## 测试

```bash
go test ./...
```

覆盖协议编解码（半包、空包、超长包）、登录与注册限流（含 50 并发只放行 5 个）、UserDao 的注册与登录校验。`UserDao` 测试连接 Redis 15 号库，本机没有 Redis 时自动跳过。

## 已知限制

- 同一浏览器只能登录一个账号（Cookie 按域名共享）；测试多账号请使用无痕窗口。
- 同一账号多端登录会互相覆盖在线表，旧连接可能残留到超时。
- 尚未实现断线自动重连与断线期间的消息补拉。
- 回执机制尚未校验「回执人是否真的收到过该消息」。
- 限流按 IP 计数，NAT 后的多个用户会共用同一个桶；计数在内存中，重启即清空。
- 群聊为 O(N²) 广播，人数增长时投递成本平方级上升。
- 部署为单机 Docker Compose，未做反向代理与 HTTPS；`Secure` Cookie 待上 HTTPS 再开启。

## 许可证

[MIT](LICENSE)
