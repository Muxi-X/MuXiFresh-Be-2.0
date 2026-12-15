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
	// 认证 RPC 请求包含密码、学号等敏感字段，禁止 go-zero 在失败/慢调用日志中记录请求与响应体。
	for _, method := range []string{
		pb.AccountCenterClient_Register_FullMethodName,
		pb.AccountCenterClient_Login_FullMethodName,
		pb.AccountCenterClient_SetPassword_FullMethodName,
		pb.AccountCenterClient_CcnuLogin_FullMethodName,
		pb.AccountCenterClient_SetStudentID_FullMethodName,
	} {
		zrpc.DontLogClientContentForMethod(method)
	}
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
