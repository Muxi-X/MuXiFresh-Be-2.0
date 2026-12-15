# Nacos YAML 配置约定

Nacos 中的配置内容统一使用 YAML，不再接受 JSON。所有运行配置自托管在云端 Nacos，仓库内不保存配置模板或运行配置。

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
| `test-api` | 测试 API |
| `test-rpc` | 测试 RPC |
| `user-api` | 用户 API |
| `user-auth` | 认证 API、验证码、邮件投递 |
| `user-rpc` | 用户 RPC |

配置中的密码、JWT 密钥、域名、MongoDB 地址等均按环境填入实际值，直接维护在云端 Nacos。所有验证 JWT 的服务应使用与 `user-auth` 相同的 `JwtAuth.AccessSecret`。

`gateway` 的中间件开关由代码收口：`Middlewares.Timeout` / `Middlewares.Gunzip` 固定为 `false`（透明反向代理要求响应体不被整包缓冲、请求体不被解压改写，即使 Nacos 写入 `true` 也会被覆盖）；`Middlewares.MaxBytes` 随 `MaxBytes` 是否为正自动开关。因此就中间件开关而言，`gateway` 无需在 Nacos 配置这三个字段；服务自身字段（`Name`、`Host`、`Port`、`Timeout`）、`MaxBytes` 与 `Upstreams` 仍需按服务配置填写。

服务配置只保留自身语义：Etcd `Key`、端口、JWT 和业务参数。以下公共信息只能存在于 `infra`：

- MongoDB URL、数据库名
- Redis Host、类型、密码、TLS
- Etcd Hosts、账号、密码、TLS 证书
- SMTP Host、端口、账号、密码：四项都是 `user-auth` 的启动必需项（缺任一项会直接 panic，与 `EmailCodeExpired` 的 fail-fast 同类），因为投递 worker 在进程启动阶段就开始工作
- 对象存储 AccessKey、SecretKey、Bucket、Domain
- 中间件开关（`Middlewares`，如 `Recover`）
- RPC 鉴权共享密钥（`RpcAuth.Token`）：服务间 RPC 调用鉴权，所有 RPC server/API client 共享；**缺失时全部服务启动失败（fail closed）**，上线前必须先配好

## test-api 评分答案配置

`test-api` 的评分答案不再写死在源码中，必须在其 Data ID（`test-api`）中配置 `ExamKey` 段，缺少 `QuestionNumbers`、`Dimensions` 或 `Answers` 时服务启动即失败：

```yaml
ExamKey:
  QuestionNumbers: []   # 题目文本编号顺序
  Dimensions:           # 各维度包含的题目文本编号
    - Type: A
      Numbers: []
  SpecialB: []          # 特殊计分题：{TextNumber, Answer}
  Answers: []           # 常规答案：{TextNumber, Answer}
```

实际答案值只维护在云端 Nacos，不要写入仓库。上线顺序：先把现网答案迁移成上面的 `ExamKey` 写入 `test-api` 配置（保留一份离线备份，仓库历史里的旧答案也应视为已泄露、建议评估是否换题），再合并并部署本改动；否则 `test-api` 会因配置校验失败而启动失败。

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
