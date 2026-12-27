package svc

import (
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/mailer"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/accountcenterclient"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"
	"MuXiFresh-Be-2.0/common/rpcauth"
	"github.com/zeromicro/go-zero/core/stores/redis"
	"github.com/zeromicro/go-zero/zrpc"
	"google.golang.org/grpc"
)

type ServiceContext struct {
	Config              config.Config
	Mailer              *mailer.Mailer
	RedisClient         *redis.Redis
	AccountCenterClient accountcenterclient.AccountCenterClient
}

func NewServiceContext(c config.Config) *ServiceContext {
	disableSensitiveRPCLogging()
	clientInterceptor, err := rpcauth.UnaryClientInterceptor(c.Infra.RpcAuth.Token)
	if err != nil {
		panic(err)
	}
	rpcOpts := []zrpc.ClientOption{
		zrpc.WithDialOption(grpc.WithChainUnaryInterceptor(clientInterceptor)),
	}

	return &ServiceContext{
		Config:              c,
		Mailer:              mailer.New(),
		RedisClient:         redis.MustNewRedis(c.Infra.Redis),
		AccountCenterClient: accountcenterclient.NewAccountCenterClient(zrpc.MustNewClient(c.AccountCenterConf, rpcOpts...)),
	}
}

// disableSensitiveRPCLogging 禁止 go-zero 在失败/慢调用日志中记录认证请求与响应体。
func disableSensitiveRPCLogging() {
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
		zrpc.DontLogClientContentForMethod(method)
	}
}
