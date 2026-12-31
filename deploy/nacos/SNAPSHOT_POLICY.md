# Nacos snapshot/failover 策略（#112）

## 明确决策

Fresh 的 service/infra 配置包含数据库、Redis、邮件、令牌等敏感或
影响访问控制的配置。启动阶段只接受 Nacos 远端当前有效配置；**不允许
使用旧快照启动（允许时效为 0）**。网络不可达、鉴权/授权失败、配置
不存在或空配置、YAML/启动契约校验失败时，拒绝启动。运行中的实例
没有开启配置监听，不因一次启动读取失败而直接修改现有实例。

这不是因为所有项目都应该禁用回退；Fresh 的配置包含安全边界，
且旧快照没有来源、版本或撤销状态的可靠验证。若将来确实需要
断网启动，应单独设计带明确授权、版本、最大年龄、撤销检查、
审计及加密/受限存储的回退契约，不能把 SDK 默认快照当作上述机制。

### SDK 与本地敏感文件

* v1.1.6 的 `getConfigInner` 对 HTTP 403 直接拒绝，404 返回空并
  覆盖缓存，其余远端错误可能读取快照。
* v2.3.6 的 `getConfigInner` 中 `DisableUseSnapShot: true` 仅阻断
  远端错误后的 snapshot fallback；此前仍会读取本地 manual
  failover 文件（`*_failover`）。`NotLoadCacheAtStart` 针对启动
  加载服务发现缓存，不是配置快照故障回退的开关。
* v2.3.6 的 `config_proxy.go:queryConfig` 即使关闭 fallback，
  成功读取配置仍调用 `cache.WriteConfigToFile`；不存在的配置
  清除旧内容。SDK `clients/cache/disk_cache.go:writeConfigToFile`
  使用 `os.WriteFile(..., 0666)`，通常 umask 下得到 0644。
  写入失败的错误日志可能包含完整配置内容；不能仅靠
  `LogLevel: warn` 避免泄露。
* 因此本项目的 `common/nacos` 启动加载使用独立、随机、0700 的临时缓存根目录，
  `DisableUseSnapShot: true`，不继承任何历史或人工 failover
  文件，关闭 client 后清理；不允许 Data ID/group/namespace 含路径分隔符。SDK logger 是进程全局、首次初始化
  生效，不应将其可持久化文件输出指向配置目录；应用只输出
  控制后的服务、data ID、字段及失败类别，不输出原始 SDK
  错误、配置内容或凭据。正常成功/错误均清理；SIGKILL/主机
  故障仍可能留下临时私有目录，不能承诺无痕擦除。

生产仅检查了八个容器的镜像工作目录、Docker mount 覆盖情况和
默认 SDK cache/config 目录权限（没有读取任何真实 Nacos 数据、
配置文件内容或环境变量）：均有 cache/config 目录（0755），
但默认 cache/log 路径均不在 bind mount 或 volume 内。
同一容器 restart 会保留 writable layer，而 recreate 不会。
因此容器本地 snapshot 既可能留存一段时间，也不能保证跨部署
可用；不应将它作为恢复依据。迁移不需要读取、搬运或重新启用
旧快照。

## 真实隔离实验与可重复回归

运行环境必须是**本地非生产 Docker**，预先已有
`nacos/nacos-server:v2.5.2`、`nacos/nacos-server:v3.2.0`，
且 loopback 8848/9848 未被占用。脚本不下载 Docker 镜像、不使用
环境中现有 Nacos 连接信息，生成一次性认证配置和容器名，使用独立
临时目录、独立嵌套 Go module 固定两版 SDK（生产模块不引入 v1）。
每次查询启动新进程（固定 fixture 子进程 umask 022，临时根目录仍为 0700），
warm 缓存来自真实读或明确标注的合成 seed，
通过修改测试快照文件 mtime 模拟 48 小时旧内容；网络故障通过
停止专属本地容器复现。Docker 认证值仅通过子进程环境传递，不在 argv 或超时异常中打印。
只打印固定分类，不打印配置、密码或 token
（所有实验配置本身也是 synthetic）。脚本退出时仅清理专属资源。

```bash
python3 deploy/nacos/snapshot-probe/run.py --run
# 可选：同时运行 checkout 的真实 LoadService/ApplyInfra 集成测试
python3 deploy/nacos/snapshot-probe/run.py --run --app-root "$PWD"
# 单一版本快速复现
python3 deploy/nacos/snapshot-probe/run.py --run --version v3.2.0
```

SDK 版本与 server 版本独立固定；探针的嵌套模块独立选择依赖版本，
因此应用入口测试也应运行。真实 Nacos API 只在 disposable fixture
上调用（见 [Nacos auth 文档](https://nacos.io/en/docs/v3.2/manual/admin/auth/)）。

### 实测结果（两个真实 Server，鉴权启用）

以下 cold/warm 都是独立新 SDK 客户端实例。上一次远端成功返回的
synthetic 值记为 OLD；empty 表示 SDK 返回空且无错误，
应用层必须拒绝。两版 server 上均额外创建无角色测试用户并独立
证明其认证成功，然后测试同一个数据 ID 的授权拒绝。

| 场景 | v1.1.6 / 2.5.2 | v2.3.6，允许 fallback / 两版 | v2.3.6，禁用 fallback / 两版 |
| --- | --- | --- | --- |
| 正常读 | OLD，写 0644 快照 | OLD，写 0644 快照 | OLD，仍写 0644 快照 |
| 错误密码（cold / warm） | forbidden / forbidden | error / **OLD** | error / error |
| 有效但无权限身份（cold / warm） | forbidden / forbidden | error / **OLD** | error / error |
| 从未存在 / 暖缓存后远端删除 | empty / empty，旧内容清除 | empty / empty，旧内容清除 | empty / empty，旧内容清除 |
| 网络故障（cold / warm 48h） | error / **OLD** | error / **OLD** | error / error |
| 已观察删除，再发生网络故障 | empty（不是 OLD） | empty（不是 OLD） | error |
| 手工 failover 文件与在线配置冲突 | 不适用 | 非本次决策目标 | **failover 文件覆盖远端** |
| 新建私有缓存目录、外部遗留 failover | 不适用 | 不适用 | 正常读远端 OLD，错误密码和断网拒绝，正常结束清理私有目录 |

另测 v1.1.6 / 3.2.0：旧登录 HTTP API 可认证（200），但旧 config API
返回 404，包括已由 v2 实际发布的配置。SDK 把 404 当作配置不存在，
返回 empty 并清除旧快照内容；不能把这一表现误作有效业务配置、
鉴权成功或 v1/v2 完整协议兼容。为验证断网行为，本组合显式写入
合成 v1 格式的 48h 暖缓存（不是声称 v1 已从 3.2.0 成功读取）；
断网时仍返回 OLD。两个 server 上 v2 的行为一致。

另一个仅含 synthetic 配置的真实实验：故意用目录占据预期 snapshot
文件路径，造成 EISDIR。即使禁止 fallback，SDK 成功远端读取后仍返回
OLD，但写入错误日志包含 fixture 配置值。这不是推测，也不能通过
“仅对日志做 warn 级别过滤”解决。私有缓存用 0700 目录限制 SDK
文件本身的 0644 mode，禁止 SDK 原始日志持久化/输出；HTTP/gRPC/YAML
错误也不能原样透出。

本矩阵实际用 Nacos 2.5.2、3.2.0 的 Docker 镜像完成，并在相同
disposable server 上执行了应用真实 `TestNacosIntegration`，
两次均通过（service/infra 独立目标和 ApplyInfra、生效的启动校验、
空/错误配置及临时缓存清理）。全部测试资源退出后清理，未对生产
Nacos 发起读写。单元/集成测试验证启动时的处理，不证明任意长期
故障或 SIGKILL 后文件一定清除。
