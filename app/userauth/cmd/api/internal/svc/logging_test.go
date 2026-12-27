package svc

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/accountcenterclient"
	"MuXiFresh-Be-2.0/app/userauth/cmd/rpc/accountCenter/pb"

	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/zrpc"
	"google.golang.org/grpc"
)

type fakeAccountCenterRPCServer struct {
	pb.UnimplementedAccountCenterClientServer
	loginFn func(*pb.LoginVerifyReq) (*pb.LoginVerifyResp, error)
}

func (f *fakeAccountCenterRPCServer) Login(ctx context.Context, req *pb.LoginVerifyReq) (*pb.LoginVerifyResp, error) {
	return f.loginFn(req)
}

func startFakeAccountCenter(t *testing.T, loginFn func(*pb.LoginVerifyReq) (*pb.LoginVerifyResp, error)) accountcenterclient.AccountCenterClient {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	pb.RegisterAccountCenterClientServer(srv, &fakeAccountCenterRPCServer{loginFn: loginFn})
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	disableSensitiveRPCLogging()
	previousSlow := time.Millisecond * 500
	zrpc.SetClientSlowThreshold(time.Nanosecond)
	t.Cleanup(func() { zrpc.SetClientSlowThreshold(previousSlow) })

	cli, err := zrpc.NewClientWithTarget(lis.Addr().String())
	if err != nil {
		t.Fatalf("create zrpc client: %v", err)
	}
	return accountcenterclient.NewAccountCenterClient(cli)
}

func TestSensitiveRPCFailureLogOmitsPassword(t *testing.T) {
	const marker = "super-secret-marker"
	client := startFakeAccountCenter(t, func(*pb.LoginVerifyReq) (*pb.LoginVerifyResp, error) {
		return nil, errors.New("login failed")
	})

	var buf bytes.Buffer
	logx.SetWriter(logx.NewWriter(&buf))
	t.Cleanup(func() { logx.SetWriter(logx.NewWriter(&bytes.Buffer{})) })

	_, err := client.Login(context.Background(), &accountcenterclient.LoginVerifyReq{
		Email:    "user@example.com",
		Password: marker,
	})
	if err == nil {
		t.Fatal("expected login error")
	}
	logs := buf.String()
	if strings.Contains(logs, marker) {
		t.Fatalf("failure log leaked password: %s", logs)
	}
	if !strings.Contains(logs, "login failed") {
		t.Fatalf("expected failure log to remain useful, got: %s", logs)
	}
}

func TestSensitiveRPCSlowCallLogOmitsPassword(t *testing.T) {
	const marker = "super-secret-marker"
	client := startFakeAccountCenter(t, func(*pb.LoginVerifyReq) (*pb.LoginVerifyResp, error) {
		time.Sleep(5 * time.Millisecond)
		return &pb.LoginVerifyResp{ID: "uid"}, nil
	})

	var buf bytes.Buffer
	logx.SetWriter(logx.NewWriter(&buf))
	t.Cleanup(func() { logx.SetWriter(logx.NewWriter(&bytes.Buffer{})) })

	if _, err := client.Login(context.Background(), &accountcenterclient.LoginVerifyReq{
		Email:    "user@example.com",
		Password: marker,
	}); err != nil {
		t.Fatalf("login failed: %v", err)
	}
	logs := buf.String()
	if strings.Contains(logs, marker) {
		t.Fatalf("slow-call log leaked password: %s", logs)
	}
	if !strings.Contains(logs, "slowcall") {
		t.Fatalf("expected slow-call log to remain, got: %s", logs)
	}
}

func TestAllSensitiveRPCMethodsSuppressContent(t *testing.T) {
	const marker = "sensitive-marker-value"
	client := startFakeAccountCenter(t, func(*pb.LoginVerifyReq) (*pb.LoginVerifyResp, error) {
		return nil, errors.New("login failed")
	})
	var buf bytes.Buffer
	logx.SetWriter(logx.NewWriter(&buf))
	t.Cleanup(func() { logx.SetWriter(logx.NewWriter(&bytes.Buffer{})) })

	ctx := context.Background()
	_, _ = client.Register(ctx, &accountcenterclient.RegisterDataReq{Email: "user@example.com", Password: marker})
	_, _ = client.RegisterV2(ctx, &accountcenterclient.RegisterDataReq{Email: "user@example.com", Password: marker})
	_, _ = client.Login(ctx, &accountcenterclient.LoginVerifyReq{Email: "user@example.com", Password: marker})
	_, _ = client.LoginV2(ctx, &accountcenterclient.LoginVerifyReq{Email: "user@example.com", Password: marker})
	_, _ = client.SetPassword(ctx, &accountcenterclient.SetPasswordReq{Email: "user@example.com", Password: marker})
	_, _ = client.SetPasswordV2(ctx, &accountcenterclient.SetPasswordReq{Email: "user@example.com", Password: marker})
	_, _ = client.CcnuLogin(ctx, &accountcenterclient.CcnuLoginReq{StudentID: marker, Password: marker})
	_, _ = client.SetStudentID(ctx, &accountcenterclient.SetStudentIDReq{UserId: marker, StudentID: marker, Password: marker})
	_, _ = client.SetEmail(ctx, &accountcenterclient.SetEmailReq{Email: marker, UserId: marker})

	if strings.Contains(buf.String(), marker) {
		t.Fatalf("sensitive RPC log leaked request content: %s", buf.String())
	}
}
