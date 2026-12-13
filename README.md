# TalkMesh

用 Go 实现的即时通讯系统：自定义 TCP 二进制协议、终端客户端、浏览器网页端，附带压测工具与 Docker 部署方案。

除 Redis 客户端（`gomodule/redigo`）与 bcrypt（`golang.org/x/crypto`）外只使用标准库：没有 Web 框架，网页前端为原生 HTML + CSS + JavaScript。

## 功能

**服务端**

- 单进程同时监听 TCP `8899`（自定义协议）与 HTTP `8900`（网页），共用同一套业务逻辑
- 在线用户表、上下线广播、离线消息队列（每人保留最近 100 条）
- 密码 bcrypt 哈希存储；网页会话使用 `HttpOnly` Cookie
- 登录失败与注册尝试按 IP 限流（1 分钟 5 次），超限返回 `429`
- 结构化日志（`log/slog`），支持级别与 text / json 格式切换
- 收到 `SIGINT` / `SIGTERM` 时优雅退出：停止监听 → 关闭网页服务 → 清理连接 → 等待协程收尾

**终端客户端**

- 注册、登录、在线用户列表、群聊、私聊、心跳保活

**网页客户端**

- 登录注册、左右分栏聊天、消息气泡与时间戳、在线用户列表
- 每 2 秒轮询拉取消息，发送不刷新页面

**消息可靠性**

- 每条私聊消息带唯一 ID（`用户ID-序号`）
- 接收方回 ACK；发送方 3 秒未收到即重发，最多 3 次
- 两端按消息 ID 去重（各保留最近 1000 条）
- 私聊对象不在线时写入 Redis 队列，登录后按顺序补发

## 架构

```text
浏览器 ──HTTP──> serve/web（Session + Cookie）
                    │ 自定义 TCP 协议
                    ▼
              serve（8899：登录、在线表、群聊/私聊、离线队列）──> Redis
                    ▲
终端客户端 ──TCP────┘
```

`serve/web` 相当于另一个 IM 客户端：浏览器无法直接使用自定义协议，因此由它在后台为每个网页会话维持一条到 `8899` 的 TCP 连接。

## 快速开始（本地开发）

依赖：Go 1.27+、Redis（默认 `127.0.0.1:6379`）。

```bash
# 启动服务端（同时监听 8899 与 8900）
go run ./serve/main

# 另开终端，启动终端客户端
go run ./client/main
```

浏览器打开 `http://127.0.0.1:8900` 即可注册登录。账号请通过客户端或网页注册——Redis 中存储的是 bcrypt 哈希，无法手工写入明文密码。

## 部署（Docker）

服务端与 Redis 均以容器运行。服务器上只需 Docker 与 Docker Compose，无需安装 Go 或 Redis。

### 前提条件

- Docker 24+ 与 Compose v2（`docker compose version` 有输出即可）
- 可拉取 `golang:1.27-alpine`、`alpine:3.22`、`redis:7-alpine`。国内网络常在 `docker pull` 阶段卡住，可先为 daemon 配置镜像加速（`/etc/docker/daemon.json`）：

  ```json
  {
    "registry-mirrors": ["https://docker.m.daocloud.io", "https://docker.1ms.run"]
  }
  ```

  修改后执行 `sudo systemctl restart docker`。
- 宿主机 `8899` / `8900` 未被占用。若被占用，修改 `docker-compose.yml` 中 `ports` 的宿主侧端口（冒号左侧），容器侧端口保持不变。
- 宿主机为 arm64（例如 Apple Silicon）时，如需与 amd64 产物一致，为服务添加 `platform: linux/amd64`。

### 部署步骤

```bash
git clone https://github.com/ah233332/TalkMesh.git
cd TalkMesh
docker compose up -d --build     # 首次运行会构建镜像
docker compose ps                # 两个容器均应显示 (healthy)
```

浏览器访问 `http://<服务器IP>:8900`，注册账号后即可使用。

> 仓库为公开状态，`git clone` 无需认证。若所在网络无法访问 GitHub 的 HTTPS 端口，可改用 SSH：`git clone git@github.com:ah233332/TalkMesh.git`（需在仓库中添加只读 Deploy key）。

### 运维命令

```bash
docker compose ps                 # 容器状态
docker compose logs -f talkmesh   # 查看日志（Ctrl+C 仅退出查看，不停止容器）
docker compose restart talkmesh   # 重启服务
docker compose down               # 停止并删除容器；数据保存在卷中，不会丢失
docker compose up -d              # 重新启动
```

### 镜像设计（`Dockerfile`）

采用多阶段构建：

1. **构建阶段**（`golang:1.27-alpine`）：先复制 `go.mod` / `go.sum` 下载依赖，再复制源码，编译出静态二进制。
2. **运行阶段**（`alpine:3.22`）：仅复制编译产物。

最终镜像内容体积约 10 MB，构建阶段使用的 `golang` 镜像约 76 MB。运行镜像中不包含编译器、源码或 Go 命令。

实现中的几点注意：

- 设置 `GOPROXY=https://goproxy.cn,direct`：容器内直连 `proxy.golang.org` 会失败。
- alpine 的 apk 源先替换为国内镜像，否则 `apk add tzdata` 无法拉取索引。
- `ENV TZ` 必须与时区数据库 `tzdata` 一同配置：只设置 `TZ` 而不安装 `tzdata`，程序查不到时区规则会静默回退为 UTC。
- `go.mod` / `go.sum` 单独先复制一次，使依赖下载层可被缓存，后续修改业务代码无需重新下载依赖。

### 容器编排（`docker-compose.yml`）

| 服务 | 说明 |
| --- | --- |
| `redis` | 配置健康检查（`redis-cli ping`），数据挂载到具名卷 `redis-data` |
| `talkmesh` | 由当前目录构建，映射 `8899` / `8900`，`TALKMESH_REDIS_ADDR=redis:6379` |

- Redis 地址使用服务名 `redis:6379`，由 Compose 内网 DNS 解析，不依赖固定 IP；Redis 不对宿主机暴露端口。
- `talkmesh` 在 `redis` 通过健康检查后再启动（`depends_on.condition: service_healthy`）。
- 容器内监听地址必须为 `0.0.0.0`（`TALKMESH_TCP_ADDR` / `TALKMESH_WEB_ADDR`）。默认的 `127.0.0.1` 在容器内指向容器自身，端口映射进来的连接会被拒绝。
- `restart: unless-stopped`：进程崩溃或宿主机重启后自动恢复；手动 `docker compose stop` 的容器不会被自动拉起。
- 日志通过 `max-size: 100m` 与 `max-file: 3` 限制大小，避免 json 日志无限增长占满磁盘。

### 已验证行为

| 场景 | 结果 |
| --- | --- |
| 注册 / 登录 / 聊天 | 浏览器端正常 |
| `docker compose down` 后重新 `up -d` | 账号数据保留（具名卷持久化） |
| `docker compose stop` | 日志输出「所有连接已优雅退出」 |
| 容器内终止主进程 | 容器按 `restart` 策略自动重启 |
| 日志时间 | 东八区（`+08:00`） |

优雅退出的前提是程序同时监听 `SIGINT` 与 `SIGTERM`：`docker stop` 默认发送 `SIGTERM`，仅监听 `SIGINT` 的程序会被直接终止，收尾逻辑不会执行。

## 配置

所有参数通过环境变量设置，未设置时使用默认值，本地开发无需额外配置。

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

## 协议

每条消息由 **4 字节大端长度头 + JSON 正文** 组成，单包上限 8096 字节。外层统一为 `Message`，`Data` 字段承载业务 JSON：

```go
type Message struct {
    Type string `json:"type"`
    Data string `json:"data"`
}
```

| 类型 | 作用 |
| --- | --- |
| `LoginMes` / `LoginResMes` | 登录；响应携带状态码与在线名单（50 人/页，需读到 `page == allpage`） |
| `RegisterMes` / `RegisterResMes` | 注册 |
| `NotifyUserStatusMes` | 上下线广播 |
| `SmsGPMessage` / `SmsTransferMes` | 群聊请求与转发 |
| `SmsToUserMes` / `SmsToUserTransferMes` / `SmsToUserResMes` | 私聊请求、转发、结果 |
| `SmsAckMes` / `SmsAckTrsMes` | 私聊回执 |
| `PingMes` / `PongMes` | 心跳 |

业务代码统一通过 `utils.BuildPkg(msgType, payload)` 组包。

## 性能

`loadtest/` 可模拟 n 个客户端执行「登录 → 心跳 → 群聊」。以下数据为服务端与压测器同机、30 秒窗口、100 人在线条件下测得：

| 群聊间隔 | 投递（条/秒） | 比值 | Pong |
| --- | --- | --- | --- |
| 150ms | 63,596 | 99.2% | 200 |
| 100ms | 95,371 | 99.1% | 200 |
| 50ms | 187,045 | 98.2% | 200 |
| 25ms | 229,540 | 91.7% | 200 |

比值 = 每条消息实际送达人数 ÷ 在线人数；`Pong` 每人 2 次表示读路径未被阻塞。

经压测验证的三次优化：

1. **合并写**：长度头与正文拼接后一次 `Write` 发出，单条约 60µs → 19µs。
2. **移除全局写锁**：合并写之后锁已无实际作用，100ms 组由 5.2 万条/秒提升至 9.5 万条/秒。
3. **登录响应分页**：`LoginResMes` 原本携带全部在线用户，超过 124 人即超出 8KB 单包上限；改为 50 人/页后，200 人并发登录零失败。

25ms 组已出现吞吐回落（发送量仅为理论值的 66%），同机压测的合成上限约 23 万条/秒。完整曲线与归因见 [ROADMAP.md](ROADMAP.md)。

## 测试

```bash
go test ./...
```

覆盖协议编解码（半包、空包、超长包）、登录与注册限流（含 50 并发仅放行 5 个）、`UserDao` 的注册与登录校验。`UserDao` 测试连接 Redis 15 号库，本机无 Redis 时自动跳过。

## 目录结构

```text
TalkMesh/
├── client/              # 终端客户端：登录注册菜单、在线列表、群聊私聊、心跳
├── common/
│   ├── logger/          # 全局日志：级别 + text/json
│   ├── message/         # 协议结构体
│   └── utils/           # ReadPkg / WritePkg / BuildPkg
├── serve/
│   ├── main/            # 启动 TCP 与 HTTP、配置加载、优雅退出
│   ├── process/         # 登录注册、在线表、群聊私聊、离线消息、心跳、限流
│   ├── model/           # Redis 用户数据访问
│   └── web/             # 网页层：Session、轮询接口、静态页（embed 打包）
├── loadtest/            # 压测工具：造数、清理、登录 + 心跳 + 群聊
├── docs/                # 截图
├── Dockerfile           # 多阶段构建
├── docker-compose.yml   # Redis + 服务端编排
├── .dockerignore
└── ROADMAP.md           # 开发计划与完整压测数据
```

## 截图

聊天页：左侧在线用户列表，右侧消息气泡与时间戳。

![聊天页](docs/chat.png)

登录页与注册页：

![登录页与注册页](docs/screenshot.png)

## 已知限制

- 同一浏览器只能登录一个账号（Cookie 按域名共享）；测试多账号请使用无痕窗口。
- 同一账号多端登录会互相覆盖在线表，旧连接可能残留到超时。
- 尚未实现断线自动重连与断线期间的消息补拉。
- 回执机制未校验「回执人是否确实收到过该消息」。
- 限流按 IP 计数，NAT 后的多个用户会共用同一个桶；计数保存在内存中，重启即清空。
- 群聊为 O(N²) 广播，人数增长时投递成本呈平方级上升。
- 部署为单机 Docker Compose，未配置反向代理与 HTTPS；`Secure` Cookie 需在启用 HTTPS 后再开启。
- 终端客户端的服务端地址目前固定为 `127.0.0.1:8899`，尚未改为可配置。

## 许可证

[MIT](LICENSE)
