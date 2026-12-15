package main

import (
	"MuXiFresh-Be-2.0/common/nacos"
	"flag"
	"fmt"

	"MuXiFresh-Be-2.0/app/test/api/internal/config"
	"MuXiFresh-Be-2.0/app/test/api/internal/handler"
	"MuXiFresh-Be-2.0/app/test/api/internal/svc"

	"github.com/zeromicro/go-zero/rest"
)

//var configFile = flag.String("f", "etc/test-api.yaml", "the config file")

func main() {
	flag.Parse()

	var c config.Config
	nacos.MustLoadService("test-api", &c, &c.Infra)
	if err := c.ExamKey.Validate(); err != nil {
		panic("test-api exam key config: " + err.Error())
	}

	server := rest.MustNewServer(c.RestConf)
	defer server.Stop()

	ctx := svc.NewServiceContext(c)
	handler.RegisterHandlers(server, ctx)

	fmt.Printf("Starting server at %s:%d...\n", c.Host, c.Port)
	server.Start()
}
