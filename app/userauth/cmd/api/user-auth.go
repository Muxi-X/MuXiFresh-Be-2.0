package main

import (
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/code"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/email"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/tube"
	"MuXiFresh-Be-2.0/common/nacos"
	"flag"
	"fmt"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/handler"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/middleware"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/svc"

	"github.com/zeromicro/go-zero/rest"
)

var configFile = flag.String("f", "etc/user-auth.yaml", "the config file")

func main() {
	checkConfig := nacos.CheckConfigFlag()
	flag.Parse()

	var c config.Config
	if !nacos.MustLoadServiceForStart(*checkConfig, "user-auth", &c, &c.Infra) {
		return
	}

	server := rest.MustNewServer(c.RestConf)

	// SMTP 配置必须先于 ServiceContext 就绪：投递 worker 在构造 ServiceContext
	// 时启动，而 server.Start() 之前不会有请求入队。
	email.Load(c)

	ctx := svc.NewServiceContext(c)
	// 先排空投递队列再停 logger：Start() 返回时 wrapUp listener 里的
	// http Shutdown 已完成，此时没有在途请求；而 Stop() 会 logx.Close()，
	// 先关它会让 drain 阶段的日志写不进配置的日志文件。
	defer func() {
		ctx.Mailer.Close()
		code.CloseEmailRedis()
		server.Stop()
	}()
	rateLimiter, err := middleware.NewRateLimiter(ctx.RedisClient, c.TrustedProxyCIDRs...)
	if err != nil {
		panic(err)
	}
	server.Use(rateLimiter.Handle)
	handler.RegisterHandlers(server, ctx)

	//加载captcha redis 和 配置
	code.Load(c, ctx.RedisClient)
	//加载图床配置
	tube.Load(c)

	fmt.Printf("Starting server at %s:%d...\n", c.Host, c.Port)
	server.Start()
}
