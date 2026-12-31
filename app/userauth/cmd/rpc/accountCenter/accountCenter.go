package main

import (
	"MuXiFresh-Be-2.0/common/nacos"
	"MuXiFresh-Be-2.0/common/rpcauth"
	"flag"
	"fmt"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/server"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/internal/svc"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"

	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/zrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
)

var configFile = flag.String("f", "etc/accountCenter.yaml", "the config file")

// disableSensitiveRPCServerLogging 禁止 go-zero 服务端统计拦截器记录认证请求体，
// 同时覆盖旧协议 Login 与明文协议 LoginV2。
func disableSensitiveRPCServerLogging() {
	for _, method := range []string{
		pb.AccountCenterClient_Register_FullMethodName,
		pb.AccountCenterClient_RegisterV2_FullMethodName,
		pb.AccountCenterClient_Login_FullMethodName,
		pb.AccountCenterClient_LoginV2_FullMethodName,
		pb.AccountCenterClient_SetPassword_FullMethodName,
		pb.AccountCenterClient_SetPasswordV2_FullMethodName,
		pb.AccountCenterClient_CcnuLogin_FullMethodName,
		pb.AccountCenterClient_SetStudentID_FullMethodName,
		pb.AccountCenterClient_SetEmail_FullMethodName,
	} {
		zrpc.DontLogContentForMethod(method)
	}
}

func main() {
	checkConfig := nacos.CheckConfigFlag()
	flag.Parse()

	var c config.Config
	if !nacos.MustLoadServiceForStart(*checkConfig, "accountCenter", &c, &c.Infra) {
		return
	}
	disableSensitiveRPCServerLogging()
	ctx := svc.NewServiceContext(c)

	s := zrpc.MustNewServer(c.RpcServerConf, func(grpcServer *grpc.Server) {
		pb.RegisterAccountCenterClientServer(grpcServer, server.NewAccountCenterClientServer(ctx))

		if c.Mode == service.DevMode || c.Mode == service.TestMode {
			reflection.Register(grpcServer)
		}
	})
	defer s.Stop()

	if interceptor, err := rpcauth.UnaryServerInterceptor(c.Infra.RpcAuth.Token); err != nil {
		panic(err)
	} else {
		s.AddUnaryInterceptors(interceptor)
	}

	fmt.Printf("Starting rpc server at %s...\n", c.ListenOn)
	s.Start()
}
