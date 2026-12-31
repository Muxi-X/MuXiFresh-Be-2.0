# Nacos YAML 配置约定

Nacos 中的配置内容统一使用 YAML。所有运行配置自托管在云端 Nacos，仓库内不保存可直接部署的配置模板或运行配置。

各服务及 go-zero 字段的启动配置校验、零值/默认值差异及合成示例见 [CONFIG_CONTRACT.md](CONFIG_CONTRACT.md)。
Nacos 远端错误、快照/failover 及敏感配置处理策略和两代服务端的真实隔离试验见 [SNAPSHOT_POLICY.md](SNAPSHOT_POLICY.md)。

配置分为两类：

- `infra`：共享的 MongoDB、Redis、Etcd、SMTP、对象存储连接信息及账密，以及中间件开关和 RPC 鉴权密钥。
- 服务配置：每个进程独立维护，只包含端口、RPC、JWT 和业务参数等自身配置。

默认情况下，所有配置位于当前 Nacos namespace 的 `PROD` group。

Nacos 自身的地址和账号仍通过环境变量传入，因为应用必须先连接 Nacos，才能读取 `infra`；它不能依赖自己尚未读取到的配置。

## Data ID

| Data ID | 用途 |
| --- | --- |
| `infra` | MongoDB、Redis、Etcd、SMTP、对象存储、中间件开关、RPC 鉴权密钥 |
| `accountCenter` | 账户 RPC |
| `assignment` | 任务 RPC |
| `comment` | 评论 RPC |
| `form-api` | 报名 API |
| `form-rpc` | 报名 RPC |
| `gateway` | BFF 网关（按前缀反代各 API 服务） |
| `intro-api` | 介绍 API |
| `intro-rpc` | 介绍 RPC |
| `review` | 审核 API |
| `schedule-api` | 进度 API |
| `schedule-rpc` | 进度 RPC |
| `submission` | 提交 RPC |
| `task` | 任务 API |
| `user-api` | 用户 API |
| `user-auth` | 认证 API、验证码、邮件投递 |
| `user-rpc` | 用户 RPC |

配置中的密码、JWT 密钥、域名、MongoDB 地址等均按环境填入实际值，直接维护在云端 Nacos。所有验证 JWT 的服务应使用与 `user-auth` 相同的 `JwtAuth.AccessSecret`。

`gateway` 的中间件开关由代码收口：`Middlewares.Timeout` / `Middlewares.Gunzip` 固定为 `false`（透明反向代理要求响应体不被整包缓冲、请求体不被解压改写，即使 Nacos 写入 `true` 也会被覆盖）；`Middlewares.MaxBytes` 随 `MaxBytes` 是否为正自动开关，但仅检查声明的 ContentLength；长度未知（含 chunked 传输）的请求会通过此检查，不是完整请求体大小上限。因此就中间件开关而言，`gateway` 无需在 Nacos 配置这三个字段；服务自身字段（`Name`、`Host`、`Port`、`Timeout`）、`MaxBytes` 与 `Upstreams` 仍需按服务配置填写。

`user-auth` 服务配置的 `EnforceSendCodeCaptcha` 控制发码接口是否强制校验图形验证码，默认 `false` 以兼容尚未适配的前端；前端 #51 上线后在 `user-auth` Data ID 顶层置为 `true`，并**重启所有 `user-auth` 实例**（配置仅在启动时加载），随后确认不带 `image_id` / `verify_code` 的发码请求会被拒绝。

`user-auth` 服务配置必须包含顶层 `TrustedProxyCIDRs`（YAML 数组，按实际 Caddy/gateway 网段填写），限速中间件解析 `X-Forwarded-For` 时只信任这些代理网段；**缺失、为空或含非法 CIDR 时 `user-auth` 启动失败（fail closed）**，该字段写在 `infra` 或其它服务 Data ID 不会被读取。

服务配置只保留自身语义：Etcd `Key`、端口、JWT 和业务参数。以下公共信息只能存在于 `infra`：

- MongoDB URL、数据库名
- Redis Host、类型、密码、TLS
- Etcd Hosts、账号、密码、TLS 证书
- SMTP Host、端口、账号、密码：四项都是 `user-auth` 的启动必需项（缺任一项会直接 panic，与 `EmailCodeExpired` 的 fail-fast 同类），因为投递 worker 在进程启动阶段就开始工作
- 对象存储 AccessKey、SecretKey、Bucket、Domain
- 中间件开关（`Middlewares`，如 `Recover`）
- RPC 鉴权共享密钥（`RpcAuth.Token`）：服务间 RPC 调用鉴权，所有 RPC server/API client 共享；**缺失时使用该 RPC 鉴权的服务启动失败（fail closed，Gateway 不读取该字段）**，上线前必须先配好

## 环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `NACOS_ADDR` | 无 | Nacos 服务地址，端口固定为 `8848` |
| `NACOS_NAMESPACE` | 无 | Nacos namespace ID |
| `NACOS_USERNAME` | 无 | Nacos 用户名 |
| `NACOS_PASSWORD` | 无 | Nacos 密码 |
| `NACOS_GROUP` | `PROD` | 服务配置所在 group |
| `NACOS_INFRA_GROUP` | `NACOS_GROUP` | infra 配置所在 group |
| `NACOS_INFRA_DATA_ID` | `infra` | infra 配置的 Data ID |

## 导入顺序

1. 在 Nacos 上创建 `infra` Data ID，配置格式选择 YAML。
2. 按表格创建各服务 Data ID，填入对应 YAML。
3. 检查服务配置里的 RPC `Etcd.Key` 与调用方完全一致。
4. 启动服务；确认正常后，删除 Nacos 中遗留的旧 JSON 配置。

## 邮件投递配置清理

验证码邮件在 `user-auth` 进程内投递，不再经过 Kafka。`infra` 的 `Kafka` 段与 `user-auth` 的 `KqConf`、`KqConsumerConf` 已经不会被读取，但配置加载用的是 `sigs.k8s.io/yaml`，未知字段会被静默忽略——留着不报错，只会让下一个人误以为它们仍生效。因此部署新版本后请删掉这三处配置。

旧版本的消费者是这个 topic 的唯一读者，切换窗口里没有被消费的消息不会有人投递。切换前先选一种口径：

- **零丢失（有前提，见下）**：
  1. 先在入口层摘掉验证码接口的流量，让进行中的请求写完 Kafka；此时旧实例仍在消费。
  2. 确认消费组各分区 `LAG` 为 0。
  3. `LAG` 为 0 不等于在途投递已经结束：消费者有 8 个并发 processor，后到的消息可能先提交 offset，越过仍在发送中的早先消息；而被中断的发送不会留下失败日志。旧版 `SendWithTLS` 也没有 SMTP 会话超时，单封投递可能静默超过一分钟，发送成功同样不写日志。所以「等 60 秒」只是经验等待，**不构成零丢失保证**：只有能确认在途 handler 已全部结束、且检查过投递失败记录，才可以按零丢失处理。
  4. 无法确认在途状态（例如旧实例 SMTP 已卡死、handler 永远不结束）时，按「可能少量丢失」处理，让用户重发。

  注意生产者与消费者同进程，单纯「先停旧实例」会连消费者一起停掉，反而留下积压。
- **可接受少量丢失**：直接发版，切换瞬间还在 Kafka 里的验证码收不到，用户重发即可（验证码仍在 Redis 里，有效期为 `EmailCodeExpired` 配置的分钟数，当前 30）。

查积压时用旧 `user-auth` 配置里的 `KqConsumerConf.Group` 与 Topic（当前是 `user-auth-email-consumer` / `user-auth-email`），broker 地址取旧集群的 `Brokers`，认证参数取同一份配置——不要假设固定的组名或地址：

```
kafka-consumer-groups.sh --bootstrap-server <旧集群地址> --command-config <含 SASL 凭据的配置文件> \
  --describe --group <KqConsumerConf.Group>
```

`LAG` 为 0 只说明消息被消费，不等于邮件已发出：投递是 best effort，SMTP 失败的邮件同样会被 commit。drain 期间要同时看旧实例日志有没有 `send email ... failed after` / `drop undeliverable email`，有失败就等用户重发，不要直接把这些消息当成已送达。

发版之后：

1. 触发一次验证码接口，确认能收到邮件。
2. 删除配置前，把 `infra` 的 `Kafka` 段与 `user-auth` 的 `KqConf`、`KqConsumerConf` 原值另存一份。回滚到旧镜像时需要这些字段，粘回去比重建更快。

### 进程内投递的排查

发码接口成功只代表验证码已经写入 Redis 且邮件成功入队，不代表 SMTP 或收件箱已经收到。新版本使用结构化日志记录每个独立投递任务的 `job_id`（不是验证码或用户标识）；入队事件带请求上下文，后续 worker 事件按此 ID 关联。日志顺序可能因并发交错。

| 事件 | 关注字段及含义 |
| --- | --- |
| `email_delivery_enqueued` / `email_delivery_queue_full` | `queue_depth`、`queue_capacity`：队列水位快照 |
| `email_delivery_started` | `queue_wait_ms`：入队至 worker 开始处理的时间 |
| `email_delivery_attempt_failed` | `stage` 区分 Redis 检查和 SMTP，均有 `attempt`、`error_type`；仅 `stage=smtp` 有 `smtp_ms`、`smtp_status`（无状态码为 0）、`permanent` |
| `email_delivery_accepted` | `queue_wait_ms`、`smtp_ms`（本次成功尝试）、`elapsed_ms`（含排队、校验、退避和之前尝试）、`attempt` |
| `email_delivery_dropped` / `email_delivery_exhausted` / `email_delivery_panic` | 任务终止；exhausted 事件含 `last_stage`（最后失败环节）；`reason=code_not_current` 表示验证码已过期、被消费或被重发覆盖，不是 SMTP 故障 |

例如在当前 Docker 部署中定位最近的邮件处理事件：

```sh
docker logs --since 30m auth 2>&1 | grep email_delivery_
```

成功事件只表示 SMTP 上游接受 DATA，不代表邮件已经进入收件箱。若队列及 SMTP 耗时均很短而收件仍然延迟，继续检查邮件供应商投递记录和收件服务器信头。新投递日志不记录收件人地址、验证码或可能包含这些信息的 SMTP 响应原文。

worker 在每次发送/重试前通过 Redis 非消费式检查短码和独立代次是否仍为当前有效码，不刷新 TTL；Redis 异常按有限重试处理，不盲发。已进入 SMTP 会话的邮件不能被撤回，重发与 SMTP 投递之间仍存在竞争窗口，注册校验始终以 Redis 中当前码为准。

邮箱验证码及发码配额脚本使用独立 Redis 连接池，不经过 go-zero 会输出命令参数的慢查询 hook；其余 Redis 调用保持原有路径。Redis 检查每次设 2 秒 context deadline，涵盖连接池等待、TCP/TLS 握手、命令读写和 Redis 客户端重试退避；四次均耗尽预算加上 worker 退避约 11 秒（预算估算，不是严格墙钟上限：例如 SDK 集群元数据锁等待、调度及日志开销可能额外耗时）。独立邮箱连接池启动 PING 同样使用 2 秒 context deadline；失败则关闭连接池并拒绝启动。TLS 启用时，与旧 go-zero 连接池不同，邮箱连接池严格校验 TLS 1.2+ 服务端证书及连接主机名（集群节点同样校验，不跳过验证），部署前须确保所有可能连接的 Redis 节点均使用系统信任的 CA 签发的证书；不需要修改配置字段。不使用 TLS 的现有部署不受此变化影响。
