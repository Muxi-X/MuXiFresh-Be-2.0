package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"

	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/service"
	"github.com/zeromicro/go-zero/zrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fakeSensitiveServer struct {
	pb.UnimplementedAccountCenterClientServer
}

func (f *fakeSensitiveServer) LoginV2(context.Context, *pb.LoginVerifyReq) (*pb.LoginVerifyResp, error) {
	return nil, errors.New("login failed")
}

func (f *fakeSensitiveServer) RegisterV2(context.Context, *pb.RegisterDataReq) (*pb.RegisterDataResp, error) {
	return nil, errors.New("register failed")
}

func (f *fakeSensitiveServer) SetPasswordV2(context.Context, *pb.SetPasswordReq) (*pb.SetPasswordResp, error) {
	return nil, errors.New("set password failed")
}

func freeTCPAddr(t *testing.T) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := lis.Addr().String()
	_ = lis.Close()
	return addr
}

func TestServerStatLogOmitsSensitiveContent(t *testing.T) {
	addr := freeTCPAddr(t)
	disableSensitiveRPCServerLogging()

	srv, err := zrpc.NewServer(zrpc.RpcServerConf{
		ServiceConf: service.ServiceConf{
			Name: "accountCenterTest",
			Mode: service.TestMode,
			Log:  logx.LogConf{ServiceName: "accountCenterTest", Mode: "console"},
		},
		ListenOn:     addr,
		Timeout:      0,
		CpuThreshold: 0,
		Health:       false,
		Middlewares:  zrpc.ServerMiddlewaresConf{Stat: true},
	}, func(gs *grpc.Server) {
		pb.RegisterAccountCenterClientServer(gs, &fakeSensitiveServer{})
	})
	if err != nil {
		t.Fatalf("create zrpc server: %v", err)
	}
	go srv.Start()

	previousSlow := time.Millisecond * 500
	zrpc.SetServerSlowThreshold(time.Nanosecond)
	t.Cleanup(func() { zrpc.SetServerSlowThreshold(previousSlow) })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := grpc.DialContext(ctx, addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithBlock(),
	)
	if err != nil {
		t.Fatalf("dial server: %v", err)
	}
	defer conn.Close()

	var buf lockedBuffer
	previousWriter := logx.Reset()
	logx.SetWriter(logx.NewWriter(&buf))
	t.Cleanup(func() { logx.SetWriter(previousWriter) })

	const marker = "super-secret-server-marker"
	client := pb.NewAccountCenterClientClient(conn)
	_, _ = client.LoginV2(ctx, &pb.LoginVerifyReq{Email: "user@example.com", Password: marker})
	_, _ = client.RegisterV2(ctx, &pb.RegisterDataReq{Email: "user@example.com", Password: marker})
	_, _ = client.SetPasswordV2(ctx, &pb.SetPasswordReq{Email: "user@example.com", Password: marker})
	logs := buf.String()
	if strings.Contains(logs, marker) {
		t.Fatalf("server stat log leaked password: %s", logs)
	}
	for _, method := range []string{"LoginV2", "RegisterV2", "SetPasswordV2"} {
		if !strings.Contains(logs, method) {
			t.Fatalf("expected server log to keep method name %s, got: %s", method, logs)
		}
	}
}
