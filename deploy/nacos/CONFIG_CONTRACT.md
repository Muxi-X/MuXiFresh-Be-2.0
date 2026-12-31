# Nacos 配置契约与启动校验

本文针对当前仓库代码和 `go.mod` 锁定的 go-zero fork
（`github.com/Muxi-X/go-zero v1.4.5-muxi.9`），不是生产 Nacos 的配置审计，
所有示例均为合成片段，不能直接用于部署。
本文不包含任何生产地址、凭据、配置值或快照内容。

在 #115 清点契约和固化默认值差异之后，#112 在 service/infra 合并及 ApplyInfra 后
添加按服务依赖的启动校验。没有全量填充 go-zero 默认值，没有改变 service/infra 优先级
或显式 false/0；拒绝远端配置失败时的持久快照策略不变。

## 1. 读取、覆盖和注入是三个不同阶段

所有 16 个 API/RPC 进程入口均通过 `nacos.MustLoadServiceForStart` 调用
`nacos.MustLoadService(dataID, &c, &c.Infra)`：

1. 从当前服务 Data ID 读取 YAML 到空的 Go 配置结构体。
2. 读取独立的 infra Data ID 到 `c.Infra`。这是 **overlay（覆盖已提供字段）**，
   不是清空后替换整个结构体。如老服务仍带有内嵌的 `Infra` 字段，
   第二份 YAML 省略的字段仍可能保留旧值，显式的 false/0/空字符串才会覆盖对应标量。
3. 两份配置都成功加载并清理启动临时 Nacos 缓存后调用该服务的 `ApplyInfra()`。
4. 对真正启动的 16 个服务，调用各自 `ValidateStartup`，只校验其实际使用的依赖。
   `MustLoadService` 要求这两个方法，编译期防止新增服务漏接。

连接参数、服务自身字段、中间件开关的合并规则不相同：

| 字段 | 所有者 | 当前行为 |
| --- | --- | --- |
| `Infra.MongoDB`、`Infra.Redis`、`Infra.SMTP`、`Infra.ObjectStorage`、`Infra.RpcAuth` | infra Data ID | 服务上下文直接使用合并后的 `c.Infra`；迁移完后不应在服务 Data ID 重复维护。 |
| 服务顶层 `Etcd.Key`（RPC 服务端）及 `<ClientConf>.Etcd.Key`（API 客户端） | 服务 Data ID | `ApplyInfra` 保留服务注册/发现 key；调用方与被调用方需一致。 |
| Etcd Hosts、User、Pass、TLS 证书路径、InsecureSkipVerify | infra Data ID | `ApplyEtcd` 将整个共享连接设置复制到每个目标，**包括空值和 false**，不保留服务中的旧连接值。 |
| REST/RPC 服务端 `Middlewares` | 服务 Data ID + infra Data ID | `ApplyMiddlewares` 只会把 infra 的 true 注入同名 bool 字段，等价于逐项 OR；infra false 不会关闭服务显式 true，服务 false 也无法否决 infra true。 |
| 各 RPC 客户端 `<ClientConf>.Middlewares` | 服务 Data ID | 当前 API 只向 REST 服务端配置注入中间件、向各客户端注入 Etcd 连接；**客户端中间件不继承 infra**。 |
| Gateway 的 Timeout/Gunzip/MaxBytes 中间件 | Gateway 代码 | 在普通注入之后硬性覆盖，见第 5 节。 |

当前 loader 用 `sigs.k8s.io/yaml.Unmarshal`，只拒绝空配置、空 mapping、非 mapping
或解码失败；未知字段仍可被忽略。非空 mapping 即使仅含未知字段也可能成功解码成
零值配置。解码本身仍不设置默认值；真实服务入口会在 ApplyInfra 后拒绝缺少关键字段的结果。

## 2. 服务 Data ID 与依赖字段

以下按实际入口与 ServiceContext、handler、RPC interceptor 的读取位置清点。
“必填”表示运行或功能所需；下表同时记录原先的下游行为，具体统一启动校验范围见第 7 节。
所有 REST 服务另有 `RestConf` 通用字段，所有 RPC 服务另有 `RpcServerConf` 通用字段，
见第 3 节。

| Data ID | 服务专有字段（服务 Data ID） | 需要的 infra 字段 |
| --- | --- | --- |
| `user-auth` (API) | `AccountCenterConf`、`JwtAuth.AccessSecret/AccessExpire`、`JwtAuthChPass.AccessSecret/AccessExpire`、`CaptchaConf`、`EmailCodeExpired`、`TrustedProxyCIDRs`、`EnforceSendCodeCaptcha` | Etcd（常规发现）、RpcAuth、Redis、SMTP、ObjectStorage |
| `accountCenter` (RPC) | `DefaultUserInfo.Avatar/NickName`、`Etcd.Key` | Etcd、RpcAuth、MongoDB |
| `user-api` (API) | `UserConf`、`JwtAuth.AccessSecret`；结构体兼容保留 `JwtAuth.AccessExpire`，此 API 不签发 token | Etcd、RpcAuth |
| `user-rpc` (RPC) | `Etcd.Key`；结构体兼容保留 `Limit`，未见业务读取 | Etcd、RpcAuth、MongoDB |
| `task` (API) | `AssignmentConf`、`SubmissionConf`、`CommentConf`、`UserConf`、`JwtAuth.AccessSecret`；兼容保留 `JwtAuth.AccessExpire` | Etcd、RpcAuth |
| `assignment` (RPC) | `Etcd.Key` | Etcd、RpcAuth、MongoDB |
| `submission` (RPC) | `Etcd.Key`；兼容保留 `Limit`，未见业务读取 | Etcd、RpcAuth、MongoDB |
| `comment` (RPC) | `Etcd.Key` | Etcd、RpcAuth、MongoDB |
| `review` (API) | `UserConf`、`JwtAuth.AccessSecret`；兼容保留 `JwtAuth.AccessExpire`、`Limit`（该字段未见业务读取，不同于请求的分页 Limit） | Etcd、RpcAuth、MongoDB |
| `schedule-api` (API) | `ScheduleConf`、`JwtAuth.AccessSecret`；兼容保留 `JwtAuth.AccessExpire` | Etcd、RpcAuth、MongoDB |
| `schedule-rpc` (RPC) | `Etcd.Key` | Etcd、RpcAuth、MongoDB |
| `form-api` (API) | `FormConf`、`JwtAuth.AccessSecret`；兼容保留 `JwtAuth.AccessExpire` | Etcd、RpcAuth、MongoDB |
| `form-rpc` (RPC) | `Etcd.Key` | Etcd、RpcAuth、MongoDB |
| `intro-api` (API) | `IntroConf` | Etcd、RpcAuth |
| `intro-rpc` (RPC) | `Etcd.Key` | Etcd、RpcAuth、MongoDB |
| `gateway` (API) | `Upstreams`（路由表所需 6 个上游），`MaxBytes`（正数才启用声明长度过滤） | 当前只使用 shared REST Middlewares，不使用 Etcd、RpcAuth、MongoDB 等连接参数 |

有 RPC client 的 API，常规部署使用 `<ClientConf>.Etcd.Key` + infra 的 Etcd Hosts。
go-zero 也支持直接 `Endpoints` 或自定义 `Target`；不要把这些合法模式误判为
缺少 Etcd（`BuildTarget` 优先级为 Endpoints → Target → Etcd）。

### 业务字段的必填与可省略项

| 字段 | 预期契约 | 当前检查 |
| --- | --- | --- |
| 所有使用 JWT 的 API：`JwtAuth.AccessSecret` | 必填，与 user-auth 签发 secret 一致；切换需要协调所有验签方 | go-zero `rest.WithJwt` 注册路由时拒绝长度小于 8 的 secret；这只是当前最低检查，不是建议密钥强度。 |
| user-auth：`JwtAuth.AccessExpire`、`JwtAuthChPass.AccessExpire` | 正数（秒），省略/0 无有用有效期；密码重置使用独立 secret | 已用于签发，不是 loader 启动校验。 |
| user-auth：`JwtAuthChPass.AccessSecret` | 必填，独立于普通登录 token 的用途 | 对密码重置路由同样有 `WithJwt` 最低长度检查。 |
| user-auth：`EmailCodeExpired` | 必填正数（分钟） | `code.Load` 对 <=0 启动 panic，不应补隐式默认。 |
| user-auth：`TrustedProxyCIDRs` | 必填，至少一个实际可信代理网段或单 IP；可支持 IPv4/IPv6 | `NewRateLimiter` 拒绝空列表、无法解析的地址；不能用宽泛网段充当默认。 |
| user-auth：`EnforceSendCodeCaptcha` | 可省略（false）或显式 false；true 开启发码前图形验证码校验 | 当前兼容开关，不应在全量默认填充时被自动开启。 |
| user-auth：`CaptchaConf.Height/Width/Length/ExpireTime` | 图形验证码生成所需正数；ExpireTime 单位分钟，不能靠零值推断有效期 | 目前在验证码逻辑使用，未见完整的 loader 启动校验。 |
| user-auth：`CaptchaConf.Maxskew/Dotcount` | 图形干扰参数，0 表示无对应干扰；实际部署按安全性与可读性取舍 | 数值未经统一配置校验。 |
| user-auth：`CaptchaConf.DebugExpireTime/TestingKey` | 兼容保留的字段，当前只复制到配置，未见认证绕过逻辑读取 | 不应当作功能开关或有效期默认。 |
| accountCenter：`DefaultUserInfo.Avatar/NickName` | 注册默认头像、昵称前缀，空串目前可解码，是否允许由业务决定 | 无统一启动校验；昵称会追加随机后缀。 |
| review / submission / user-rpc：`Limit` | 兼容字段；当前未见读取，不将 0 当作分页错误 | 不加新校验。 |

## 3. 通用 go-zero 字段：默认值属于哪一层

以下“go-zero loader 默认”来自 fork 中的 `json:",default=..."` 标签或
其 `conf.LoadFromYamlBytes`，并不是 Nacos YAML 解码的默认值。
Nacos 解码 into zero struct 后，省略和显式 false/0 在普通 bool/int 字段不可区分；
因此不能在解码后判断字段为零就统一补默认值。部分运行时函数还另有行为，不能把
结构体零值简单等同于运行时错误。

### REST 服务端

| 字段 | go-zero loader 默认 | 当前 Nacos 省略结果 / 配置契约 |
| --- | --- | --- |
| `Name`、`Port` | 无 | 空/0；部署需明确服务名与实际端口，未绑定到预期端口的 0 不能当作有效部署。 |
| `Host` | 0.0.0.0 | 空字符串；建议显式填写绑定地址。 |
| `MaxConns` | 10000 | 0；`MaxConnsHandler` 对非正数不限制连接数，即使相应开关开启。 |
| `MaxBytes` | 1048576 | 0；非正数不限制 Content-Length。启用且填正数时，只拒绝声明的 ContentLength 超过限制的请求；长度未知（含 chunked 传输）的请求仍会通过，不是完整的请求体大小上限。Gateway 有额外硬性规则。 |
| `Timeout` | 3000（毫秒） | 0；未配置路由自定义超时时，`TimeoutHandler` 对非正数无操作。 |
| `CpuThreshold` | 900（千分比，0–1000） | 0；不创建 CPU 阈值负载保护实例；按服务决定合法 0 与正数。 |
| `Middlewares.Trace/Log/Prometheus/MaxConns/Breaker/Shedding/Timeout/Recover/Metrics/MaxBytes/Gunzip` | 各 true | 各 false；仍受 infra true-only 注入（Gateway 例外）。 |
| `CertFile/KeyFile`、`Verbose`、`TraceIgnorePaths` | 可省略 | 无 TLS 文件时按 HTTP 模式；启用 TLS 配齐证书/密钥文件，Verbose 默认 false。 |
| `Signature.Strict/Expiry/PrivateKeys` | false / 1h / 需配置 | 0 值，不应把可选签名配置当作通用必填；实际启用时按签名协议配置。 |

### RPC 服务端与客户端

| 字段 | go-zero loader 默认 | 当前 Nacos 省略结果 / 配置契约 |
| --- | --- | --- |
| RPC server `Name/ListenOn` | 无 | 空字符串；部署需明确服务名与监听地址端口。 |
| RPC server `Health` | true | false，健康检查注册行为改变；显式 false 仍合法。 |
| RPC server `Timeout` | 2000（毫秒） | 0 表示不装 server 超时 interceptor；显式 0 合法。 |
| RPC server `CpuThreshold` | 900 | 0，不创建该阈值负载保护实例。 |
| RPC server `Middlewares.Trace/Recover/Stat/Prometheus/Breaker` | 各 true | 各 false，再受 shared true-only 注入；不存在的 shared 字段不会被注入。 |
| RPC server `Etcd.Key` | 无 | Etcd 部署需与客户端一致；go-zero `HasEtcd` 要求 Hosts 与 Key 均非空才能注册（不等于 loader 校验）。 |
| RPC server `Auth/Redis/StrictControl` | 可省略 | false/空；本项目的共享 `Infra.RpcAuth.Token` interceptor 是另一套机制。若业务主动启用 go-zero 内置 Auth，需要按其 schema 配置服务顶层 RedisKeyConf，而不是假设 `ApplyEtcd` 把 infra Redis 自动注入；本阶段不建议改变现有认证机制。 |
| RPC client `Etcd.Key/Endpoints/Target` | 可省略 | 对调用目标至少需一种有效模式；常规 Etcd 模式需要共享 Hosts 与 service Key，直接模式不要求 Etcd Key。 |
| RPC client `App/Token/NonBlock` | 可省略 | empty/false；App/Token 仅用于 go-zero 内置 per-RPC credential，不替代本项目共享鉴权。 |
| RPC client `Timeout` | 2000（毫秒） | 0；不传递正值 Timeout 选项；具体 deadline 还受中间件/调用上下文影响。 |
| RPC client `KeepaliveTime` | 20s | 0；不传递正值 KeepaliveTime 选项。 |
| RPC client `Middlewares.Trace/Duration/Prometheus/Breaker/Timeout` | 各 true | 各 false；不受 infra 注入。 |

`KeepaliveTime`、`Signature.Expiry` 是 Go `time.Duration` 字段，而
`Timeout`（REST、RPC）是毫秒整数。当前 Nacos loader 不解析 Go duration 字符串；
例如 RPC client 的 20s 需使用数值 `20000000000`（纳秒），显式 0 仍为 0。
不要直接复制 go-zero duration 字符串默认值到 Nacos。

### ServiceConf 日志与可选观测

REST/RPC server 共享 `ServiceConf`：`Mode` 的 go-zero loader 默认 `pro`，
Nacos 省略后为空；框架运行时只在 dev/test/rt/pre 等特定 mode 下关闭负载/统计。
`MetricsUrl`、`Prometheus`（已标记 deprecated）、`Telemetry`、`DevServer` 等
是可选观测配置，不作通用必填。

`Log` 子字段中 go-zero loader 的默认包括 Mode=console、Encoding=json、Path=logs、
Level=info、Stat=true、StackCooldownMillis=100、Rotation=daily；MaxBackups/MaxSize 默认为 0。
Nacos 缺失时这些 Go 字段仍是零值。运行时 `logx.SetUp` 对空 Mode/Encoding 有
console/json 分支，但 `Stat=false` 会关闭统计；不能以框架 loader 默认来推断现网统计状态。
Name 可为 Log.ServiceName 与 Telemetry.Name 提供运行时回退。
其余 TimeFormat、MaxContentLength、Compress、KeepDays、MaxBackups、MaxSize 可按日志模式与
保留策略设置；0 有实际含义（例如 MaxSize=0 不限制单文件大小），不宜强制替换。

## 4. Shared infra 契约

仅在实际依赖该设施的进程中将业务连接字段视为必填（特别是 Gateway）。
当前 infra Data ID 自身必须是非空 mapping，但不等于每个共享字段都已被校验。

| 字段 | 配置约定 |
| --- | --- |
| `MongoDB.URL/DB` | MongoDB 使用方必填有效连接 URI、数据库名；没有配置默认。模型及索引检查不统一等价于启动 schema 校验。 |
| `Redis.Host/Type` | user-auth 必填，Type 应显式为 `node` 或 `cluster`；go-zero loader 的 Type 默认 node，但 Nacos 省略结果为空，`RedisConf.Validate` 会拒绝空 Host/Type。 |
| `Redis.Pass/Tls` | 按实际 Redis 安全配置。无密码/no TLS 的空值/false 可合法（例如隔离测试）；不能自动启用 TLS 或覆盖显式 false。 |
| `Etcd.Hosts` | Etcd 注册/发现模式必填非空地址列表。 |
| `Etcd.User/Pass` | 无认证时可省略；需认证时成对配置。当前 ApplyEtcd 仅在二者均非空时主动 RegisterAccount。 |
| `Etcd.CertFile/CertKeyFile/CACertFile` | 无 TLS 时可省略；需 TLS 时配齐，`InsecureSkipVerify` 默认 false，不能隐式打开。 |
| `SMTP.Host/Port/UserName/Password` | user-auth 必填四项；Port 为字符串，建议以字符串写入 YAML。邮件投递 worker 启动前会检查 SMTP Ready，缺项失败。 |
| `ObjectStorage.AccessKey/SecretKey/BucketName/DomainName` | user-auth 上传、图床及获取 token 功能所需，当前 `tube.Load` 直接缓存配置，不是统一启动校验。 |
| `RpcAuth.Token` | 所有 RPC server 及有 RPC client 的 API 必填同一份非空共享密钥；server/client interceptor 拒绝空值，Gateway 不读取。 |
| `Middlewares` | 可按环境显式配置，缺失/false 不注入。REST 与 RPC server 都支持的字段会启用；`Duration` 当前不在它们的配置结构体中，所以仅写在 infra 不会启用 RPC 客户端的 Duration。 |

## 5. Gateway 不变量

代码在 shared middleware 注入之后无条件将 `Middlewares.Timeout=false`
（避免对下载等流式响应整包缓冲）与 `Middlewares.Gunzip=false`
（避免在未改写 Content-Encoding 的情况下替换请求体）。`Middlewares.MaxBytes`
由 `MaxBytes > 0` 决定，覆盖 service/infra 两方的开关。该 middleware 只比较请求的
声明长度 `ContentLength`（大于限制时返回 HTTP 413），不会在读取或转发过程中累计
实际字节数。长度未知（包括 chunked 传输）的请求会通过该检查；不要将它当作完整
请求体大小上限，若需限制流式请求，应在适当的入口另行实施可覆盖流式读取的限制策略。

Gateway 的 `Upstreams` 是服务专有的数组，包含 Name、Host、Port。
当前 route.Default 需要 auth、user、task、review、form、schedule 六个上游；
统一启动校验从相同 route.Default 路由表取得所需上游，拒绝空/重复名称、空或不合法 host、越界 port 以及缺少的必需上游。
保留 buildServer 的运行期防御。校验不连接上游，不保证网络可达。

## 6. 仅用于说明字段形状的合成 YAML 片段

以下片段都是测试/说明数据，不是完整配置，也不得直接导入生产 Nacos。
连接参数、密码、秘钥必须从环境管理员管理的实际配置取得。

**infra**（展示共享所有权与可省略项）：

```yaml
MongoDB:
  URL: mongodb://fixture-mongo.invalid:27017
  DB: fixture_db
Redis:
  Host: fixture-redis.invalid:6379
  Type: node
  Tls: false
Etcd:
  Hosts: [fixture-etcd.invalid:2379]
Middlewares:
  Recover: true
  Timeout: false
RpcAuth:
  Token: "<synthetic-placeholder-not-a-deployment-secret>"
```

**task（API）**（展示多个独立注册 key 与客户端中间件）：

```yaml
Name: fixture-task
Host: 127.0.0.1
Port: 18080
Timeout: 0
Middlewares:
  Trace: true
JwtAuth:
  AccessSecret: "<synthetic-placeholder-not-a-deployment-secret>"
AssignmentConf:
  Etcd:
    Key: fixture.assignment.rpc
  Middlewares:
    Timeout: false
SubmissionConf:
  Etcd:
    Key: fixture.submission.rpc
CommentConf:
  Etcd:
    Key: fixture.comment.rpc
UserConf:
  Etcd:
    Key: fixture.user.rpc
```

**assignment（RPC）**（展示匹配 key 与显式 false/0）：

```yaml
Name: fixture-assignment
ListenOn: 127.0.0.1:19090
Etcd:
  Key: fixture.assignment.rpc
Health: false
Timeout: 0
```

**gateway（API）**（展示 Upstream 形状与无隐式默认）：

```yaml
Name: fixture-gateway
Host: 127.0.0.1
Port: 18000
MaxBytes: 0
Upstreams:
  - {Name: auth, Host: fixture-auth.invalid, Port: 18001}
  - {Name: user, Host: fixture-user.invalid, Port: 18002}
  - {Name: task, Host: fixture-task.invalid, Port: 18003}
  - {Name: review, Host: fixture-review.invalid, Port: 18004}
  - {Name: form, Host: fixture-form.invalid, Port: 18005}
  - {Name: schedule, Host: fixture-schedule.invalid, Port: 18006}
```

## 7. 实施的启动校验、兼容性和边界

所有 `MustLoadService` 调用均在构造 REST/RPC server、ServiceContext、数据库模型、
SMTP worker 之前校验有效 Go 配置。配置值不被修改。诊断如：

```text
service "task" startup configuration invalid: data ID "task" field UserConf.Etcd.Key: required for etcd discovery/registration; data ID "infra" field Etcd.Hosts: required for etcd discovery/registration
```

诊断标明 **服务、配置所有者 Data ID、字段路径**；自定义 `NACOS_INFRA_DATA_ID` 的实际值用于 infra 诊断。
因为 infra overlay 仍可能继承旧 service 中的 `Infra` 值，infra 字段诊断指向其应维护的共享 Data ID，
不是推断该值实际来自哪份旧 YAML。校验聚合缺失字段；无效 YAML / 远端错误使用固定安全类别，
仅在确定为已知 Go 结构体字段的类型错误时报告字段路径，不输出配置值、原始 YAML、SDK 回包或凭据。

| 范围 | 现在拒绝的配置 | 明确保留的合法情况 |
| --- | --- | --- |
| 8 个 REST server | Name 为空、Port 不在 1–65535、超范围 CpuThreshold、仅配置一个 TLS 证书/密钥路径 | 空 Host 仍可按框架绑定，MaxConns/MaxBytes/Timeout 非正数、CpuThreshold=0、可选日志/观测配置、显式关闭各中间件 |
| 8 个 RPC server | Name 为空、不合法的 TCP ListenOn、超范围 CpuThreshold、共享 Etcd.Hosts 或 Etcd.Key 存在却未配齐发现字段；启用 go-zero 内置 Auth 却未配服务顶层 Redis.Host/Type/Key | `:port`/标准 IPv6 bind，Health=false、Timeout=0、CpuThreshold=0，完全不配置 Etcd.Hosts/Key 的直接监听；Auth=false 时 RedisKeyConf 可省略 |
| 7 个有 RPC client 的 API | 按实际客户端检查调用目标，Etcd 模式缺失服务 Key 或共享 Hosts；Endpoints 选中却出现空地址；Target 选中却仅空白 | 依据锁定版本 `BuildTarget` 的 Endpoints → Target → Etcd 优先级；直接模式无需 Etcd Key/Hosts；客户端 Timeout/KeepaliveTime=0、App/Token 兼容字段、中间件 false |
| 实际使用 Etcd 的进程 | Hosts 包含空条目、User/Pass 不成对、TLS 证书三项未配齐 | 无认证/无 TLS 空字段、InsecureSkipVerify=false；不读取证书、不连接 Etcd |
| JWT 验签 API | JwtAuth.AccessSecret 少于 8 字节（不改变 go-zero 已有下限） | 非签发 API 的 AccessExpire=0；intro 与 Gateway 不需要 JWT |
| 所有 RPC server 及有 RPC client 的 API | 共享 RpcAuth.Token 为空 | Gateway 不校验此字段；不改变密钥长度和内容策略 |
| 所有 MongoDB 使用方 | 缺失/语法非法 MongoDB.URL 或空 DB | 标准 URI 复用 driver 纯本地连接串解析；SRV URI 不做 DNS 查询，仅检查基本语法；不验证在线连接 |
| user-auth | 两套 JWT secret/正有效期、EmailCodeExpired、CaptchaConf 及正 Height/Width/Length/ExpireTime、无效可信代理列表、Redis Host/Type、SMTP 四项及 sender 地址、ObjectStorage 四项 | EnforceSendCodeCaptcha=false、无干扰 Dotcount/Maxskew=0、Redis 无密码/Tls=false；SMTP 支持合法数字端口及系统可解析的 TCP 服务名，sender 用与发送相同的地址解析器（不改写认证用户名）；不要求 DebugExpireTime/TestingKey |
| Gateway | 路由表必需上游、重复/空名称和无效 Host/Port | 不依赖共享 MongoDB/Redis/RpcAuth/Etcd/SMTP；保持 Timeout/Gunzip=false、MaxBytes>0 才启用的代码优先级 |

MongoDB 使用方为全部 8 个 RPC server，及 `form-api`、`schedule-api`、`review`。仅 user-auth
使用 Redis/SMTP/ObjectStorage。各客户端依赖范围见表 2；`DefaultUserInfo.Avatar/NickName` 空串是否
允许由业务决定，目前仍允许；旧 `Limit` 及兼容字段不新增校验。

### 兼容及上线前清点

本次不修改已有 Nacos 数据，只将原先静默零值/未配依赖导致的异常提前到服务入口。发布前逐项核对上述
必填字段是否已经有效配置，尤其：REST Name/Port、RPC Name/ListenOn/Etcd.Key、共享 Redis.Type
（Nacos 不会自动填 `node`）、JWT 签发有效期、CaptchaConf 维度与过期时间、ObjectStorage、Gateway Upstreams。
含共享 Etcd Hosts 的正常 RPC 部署必须有注册 Key；确实使用无 Etcd 的直接监听时二者都不配置。
如原先有意不使用某项已暴露的功能，而该服务实际入口仍依赖其配置，应先确认产品策略并明确关闭机制，
不能靠缺失字段或隐式默认绕过。无认证的 Redis/Etcd、零阈值/零超时、非签发 API 零 AccessExpire、
Gateway 透明代理不变量无需补默认值。此处校验是静态结构及本地语法检查，在线连接/认证健康仍由实际服务检查。

没有从生产 Nacos 读取凭据或内容，也没有改动生产服务。合成 fixture 和源码契约证明的是配置形状及
运行时绑定兼容，不意味着所有现网字段已确认；实际启动前由部署负责人按上表检查是否需补齐。

### 快照与日志

完整的 SDK v1/v2 与服务端 2.5.2/3.2.0 真实故障矩阵及策略决策见 [SNAPSHOT_POLICY.md](SNAPSHOT_POLICY.md)。
远端失败始终拒绝启动。v2.3.6 的 `DisableUseSnapShot: true` 仍可能优先读取人工 failover 文件，
且成功的远端读取仍写入明文快照。为避免旧配置越过 fail-closed，以及长期遗留明文，每次短生命周期
Nacos 加载使用独立 0700 临时目录，开启 `NotLoadCacheAtStart` 并保留 `DisableUseSnapShot`，
确保运行用户的临时目录可写（默认系统临时目录，遵循 `TMPDIR`）。Data ID/group/namespace 不接受路径分隔符，
避免 SDK 直接拼接缓存文件名逃离私有根目录。关闭 SDK client 后清理，初始化失败亦清理；清理失败会安全报告且成功加载不会继续启动。
进程崩溃/强杀可能留下仅所属账号可访问的临时目录，未来启动不会复用；运维可按主机/容器生命周期清理
废弃的 `muxi-nacos-startup-*` 目录，不要删正在工作的临时文件。标准 SDK logger 在本项目启动进程内改为
固定且去重的警告/错误信号，不记录 SDK 消息（SDK 失败日志可能直接插入配置内容）。应用层另外给出
Data ID 级错误及字段诊断。保留现有鉴权/网络/配置删除时不回退旧快照的策略，不引入动态热更新。

### 回归测试

```sh
go test ./common/nacos ./common/infra ./common/configvalidate/... ./app/...
go test -race ./...
```

覆盖所有实际配置类型、合法 0/false、true-only overlay、RPC direct target、Gateway 例外、缺失字段、
值脱敏及临时缓存清理。另有 `NACOS_INTEGRATION_TEST=1` 的隔离 Nacos 2/3 集成入口（必须使用项目指定的
**一次性本地测试服务器和测试凭据**），通过真实 `LoadService` 验证 service/infra 两份数据、后置校验、
远端空配置/错误和缓存清理。实际故障矩阵独立验证网络故障、鉴权失败、配置删除、冷/暖缓存及
旧版本差异；不得从 mock 推断生产行为。

### 生产旧配置兼容性：仅校验预检（部署负责人执行）

维护者可以在合并/生产替换前使用**候选镜像**验证当前配置形状，不需要输出或拷贝 Nacos 内容。
各二进制支持 `--check-config`：使用相同读取、合并、校验、临时缓存清理路径，成功只输出服务 Data ID
及通过标志，失败只输出上述安全诊断；随后直接退出，不创建 REST/RPC listener、ServiceContext、数据库模型/索引、
Etcd 注册、SMTP worker，也不发布或修改 Nacos 配置。只使用经授权的**只读 Nacos 账号**，
从现有受控 secret/环境配置传入 `NACOS_ADDR/NACOS_NAMESPACE/NACOS_USERNAME/NACOS_PASSWORD`（及 group/data ID override），
不要把凭据写到命令历史、PR、终端输出或日志。临时容器仅需能访问授权 Nacos HTTP/gRPC 端口，
不要连接生产应用的 volume、发布端口、复用运行中容器或调用 `start.sh`。

以 form 镜像的 RPC 预检为例（下列均为占位名称/路径，由部署负责人从既有受控环境选择）：

```sh
docker run --rm --network <仅允许访问Nacos的授权网络> \
  --env-file <受限只读环境文件> --read-only --tmpfs /tmp:rw,nosuid,nodev,mode=1777 \
  --entrypoint /MuxiFresh-Be-2.0/form/form-rpc <候选镜像>@<digest> --check-config
```

| 镜像目录 `/MuxiFresh-Be-2.0/<目录>` | 需分别预检的二进制 |
| --- | --- |
| form | form-api、form-rpc |
| gateway | gateway |
| intro | intro-api、intro-rpc |
| review | review |
| schedule | schedule-api、schedule-rpc |
| task | task、assignment、submission、comment |
| user | user-api、user-rpc |
| userauth | user-auth、accountCenter |

正常分别得到 16 个成功退出，若任一失败，只记录其服务/配置所有者 Data ID/字段及失败类别，
请配置负责人核对/补齐后重试；未确认前不替换现有容器。此模式证明**当前有效配置契约**而非 Mongo/Redis/SMTP/Etcd
在线可用性。本文仅在两版本地一次性 Nacos 上执行候选预检验证，未执行上述生产预检，不宣称已验证所有现网值。
