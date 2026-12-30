package code

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"math/big"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	miniserver "github.com/alicebob/miniredis/v2/server"
	red "github.com/go-redis/redis/v8"
	"github.com/zeromicro/go-zero/core/breaker"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

func TestPrivateEmailRedisPingsNodeAndCluster(t *testing.T) {
	server := miniredis.RunT(t)
	server.RequireAuth("password")
	for _, typ := range []string{redis.NodeType, redis.ClusterType} {
		t.Run(typ, func(t *testing.T) {
			r, err := newPrivateEmailRedis(&redis.Redis{Addr: server.Addr(), Type: typ, Pass: "password"}, false)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = r.client.Close() })
			if val, err := r.Eval("return 1", []string{"key"}); err != nil || val != int64(1) {
				t.Fatalf("eval: %v %v", val, err)
			}
			bad, err := newPrivateEmailRedis(&redis.Redis{Addr: server.Addr(), Type: typ, Pass: "wrong"}, false)
			if err == nil || bad != nil {
				t.Fatal("invalid credentials did not fail startup")
			}
		})
	}
}

func redisTLSCertificate(t *testing.T) (*tls.Config, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(certificate)
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}, pool
}

func TestPrivateEmailRedisRejectsUntrustedTLSAtStartup(t *testing.T) {
	serverConfig, roots := redisTLSCertificate(t)
	server, err := miniredis.RunTLS(serverConfig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	for _, typ := range []string{redis.NodeType, redis.ClusterType} {
		r, err := newPrivateEmailRedis(&redis.Redis{Addr: server.Addr(), Type: typ}, true)
		if err == nil || r != nil || !strings.Contains(err.Error(), "startup PING failed") {
			t.Fatalf("%s startup must reject untrusted certificate, got %v", typ, err)
		}
	}
	// Positive control: the same endpoint is reachable with a trusted CA.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	conn, err := privateRedisDialer(&tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12})(ctx, "tcp", server.Addr())
	if err != nil {
		t.Fatalf("trusted TLS endpoint rejected: %v", err)
	}
	_ = conn.Close()
	_, err = privateRedisDialer(&tls.Config{RootCAs: roots, ServerName: "wrong.example", MinVersion: tls.VersionTLS12})(ctx, "tcp", server.Addr())
	if err == nil {
		t.Fatal("wrong hostname must be rejected")
	}
}

func TestPrivateRedisTLSHandshakeHonorsContextDeadline(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		if conn, err := listener.Accept(); err == nil {
			accepted <- conn
		}
	}()
	// The peer accepts TCP but never responds to ClientHello.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	conn, err := privateRedisDialer(&tls.Config{MinVersion: tls.VersionTLS12})(ctx, "tcp", listener.Addr().String())
	if conn != nil {
		_ = conn.Close()
	}
	select {
	case peer := <-accepted:
		_ = peer.Close()
	case <-time.After(time.Second):
		t.Fatal("TCP dial did not reach stalled peer")
	}
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("dial did not honor short request deadline: %v (%v)", err, time.Since(start))
	}
}

func TestPrivateEmailRedisRedactsBreakerErrorHistory(t *testing.T) {
	// go-zero throttles breaker alerts process-wide for five minutes. A fresh
	// process avoids interfering with other tests or repeated test runs.
	const isolated = "MUXIFRESH_TEST_BREAKER_HISTORY"
	if os.Getenv(isolated) != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestPrivateEmailRedisRedactsBreakerErrorHistory$")
		cmd.Env = append(os.Environ(), isolated+"=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("isolated breaker history check: %v\n%s", err, output)
		}
		return
	}
	server := withMiniredis(t)
	var output bytes.Buffer
	previous := logx.Reset()
	logx.SetWriter(logx.NewWriter(&output))
	t.Cleanup(func() {
		logx.Reset()
		if previous != nil {
			logx.SetWriter(previous)
		}
	})
	const mailbox, secret = "redact@example.com", "SECRET-ERROR"
	server.SetError("ERR " + mailbox + " " + secret)
	// Repeated server errors trigger the real breaker (including its history report).
	var opened bool
	for i := 0; i < 200; i++ {
		_, err := emailRedisClient.Eval("return 1", []string{mailbox}, secret)
		if err == nil {
			t.Fatal("expected Redis error")
		}
		if strings.Contains(err.Error(), mailbox) || strings.Contains(err.Error(), secret) {
			t.Fatal("returned error leaked raw Redis response")
		}
		if errors.Is(err, breaker.ErrServiceUnavailable) {
			opened = true
			break
		}
	}
	if !opened {
		t.Fatal("breaker did not open")
	}
	if !strings.Contains(output.String(), "breaker is open") {
		t.Fatal("breaker error history was not logged")
	}
	if strings.Contains(output.String(), mailbox) || strings.Contains(output.String(), secret) {
		t.Fatal("breaker logs leaked sensitive Redis response")
	}
}

func TestPrivateEmailRedisStartupPingDeadline(t *testing.T) {
	for _, typ := range []string{redis.NodeType, redis.ClusterType} {
		t.Run(typ, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				// Stall the handshake until the test stops.
				var buf [1]byte
				for {
					if _, err := conn.Read(buf[:]); err != nil {
						return
					}
				}
			}()
			defer func() {
				_ = listener.Close()
				<-done
			}()
			start := time.Now()
			r, err := newPrivateEmailRedis(&redis.Redis{Addr: listener.Addr().String(), Type: typ}, true)
			if r != nil || err == nil {
				t.Fatal("startup succeeded without a TLS handshake")
			}
			if elapsed := time.Since(start); elapsed > privateRedisPingTimeout+time.Second {
				t.Fatalf("startup timeout exceeded deadline: %s", elapsed)
			}
		})
	}
}

func TestPrivateEmailRedisPoolAndCommandHonorContextDeadline(t *testing.T) {
	server := miniredis.RunT(t)
	raw := red.NewClient(&red.Options{Addr: server.Addr(), Dialer: privateRedisDialer(nil), PoolSize: 1, MaxRetries: 3})
	t.Cleanup(func() { _ = raw.Close() })
	r := &privateEmailRedis{client: raw, brk: breaker.NewBreaker()}
	started := make(chan struct{})
	release := make(chan struct{})
	var notifyOnce, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	server.Server().SetPreHook(func(peer *miniserver.Peer, cmd string, args ...string) bool {
		if strings.EqualFold(cmd, "eval") {
			notifyOnce.Do(func() { close(started) })
			<-release
		}
		return false
	})
	const deadline = 300 * time.Millisecond
	slowDone := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	start := time.Now()
	go func() {
		_, err := r.EvalCtx(ctx, "return 1", []string{"key"})
		slowDone <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first command did not reach Redis")
	}

	// The first command occupies the only connection. The second must observe
	// its own shorter deadline instead of waiting for the pool's 4s default.
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer waitCancel()
	waitStart := time.Now()
	if _, err := r.EvalCtx(waitCtx, "return 1", []string{"key"}); err == nil || time.Since(waitStart) > deadline {
		t.Fatalf("pool wait exceeded request deadline: %v (%v)", err, time.Since(waitStart))
	}
	select {
	case err := <-slowDone:
		if err == nil || time.Since(start) > deadline+time.Second {
			t.Fatalf("slow command exceeded deadline: %v (%v)", err, time.Since(start))
		}
	case <-time.After(time.Second):
		t.Fatal("read/retry did not stop at caller deadline")
	}
	unblock()
}
