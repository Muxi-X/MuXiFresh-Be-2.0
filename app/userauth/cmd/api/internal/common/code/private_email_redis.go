package code

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"time"

	red "github.com/go-redis/redis/v8"
	"github.com/zeromicro/go-zero/core/breaker"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// The go-zero Redis slow-call hook logs every command argument. Email code
// scripts contain the mailbox and plaintext code, so use a separate pool
// without that hook, while retaining the circuit-breaker and retry semantics.
type privateEmailRedis struct {
	client red.UniversalClient
	brk    breaker.Breaker
}

var emailRedisClient *privateEmailRedis

const (
	privateRedisDialTimeout = 5 * time.Second
	privateRedisPingTimeout = 2 * time.Second
)

// Use the request context for TCP dial and TLS handshake. go-redis v8's
// default TLS dialer uses tls.DialWithDialer, which ignores the request context.
// tls.Dialer.DialContext also derives the certificate server name from each
// destination, including individually discovered Redis cluster nodes.
func privateRedisDialer(tlsConfig *tls.Config) func(context.Context, string, string) (net.Conn, error) {
	netDialer := &net.Dialer{Timeout: privateRedisDialTimeout, KeepAlive: 5 * time.Minute}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, privateRedisDialTimeout)
		defer cancel()
		if tlsConfig == nil {
			return netDialer.DialContext(ctx, network, addr)
		}
		dialer := tls.Dialer{NetDialer: netDialer, Config: tlsConfig}
		return dialer.DialContext(ctx, network, addr)
	}
}

func newPrivateEmailRedis(client *redis.Redis, useTLS bool) (*privateEmailRedis, error) {
	var tlsConfig *tls.Config
	if useTLS {
		// Standard certificate validation, including the configured host.
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	dialer := privateRedisDialer(tlsConfig)
	var raw red.UniversalClient
	switch client.Type {
	case redis.NodeType:
		raw = red.NewClient(&red.Options{Addr: client.Addr, Password: client.Pass, MaxRetries: 3, Dialer: dialer, TLSConfig: tlsConfig})
	case redis.ClusterType:
		raw = red.NewClusterClient(&red.ClusterOptions{Addrs: []string{client.Addr}, Password: client.Pass, MaxRetries: 3, Dialer: dialer, TLSConfig: tlsConfig})
	default:
		return nil, fmt.Errorf("unsupported email Redis type: %s", client.Type)
	}

	// Check the actual private pool, not just the go-zero pool (which uses
	// different TLS verification). Fail before serving requests, and close the
	// new pool on failure. The cluster client also needs the context on its
	// clone because v8 uses the client's context for command metadata lookup.
	ctx, cancel := context.WithTimeout(context.Background(), privateRedisPingTimeout)
	defer cancel()
	pong, err := privateRedisWithContext(raw, ctx).Ping(ctx).Result()
	if err != nil || pong != "PONG" {
		_ = raw.Close()
		if err == nil {
			err = errors.New("unexpected PING reply")
		}
		return nil, fmt.Errorf("email Redis startup PING failed (TLS=%t; check Redis connectivity, authentication and trusted certificates): %w", useTLS, privateRedisError{cause: err})
	}
	return &privateEmailRedis{client: raw, brk: breaker.NewBreaker()}, nil
}

func privateRedisWithContext(client red.UniversalClient, ctx context.Context) red.UniversalClient {
	if cluster, ok := client.(*red.ClusterClient); ok {
		return cluster.WithContext(ctx)
	}
	return client
}

func (r *privateEmailRedis) Eval(script string, keys []string, args ...interface{}) (interface{}, error) {
	return r.EvalCtx(context.Background(), script, keys, args...)
}

func (r *privateEmailRedis) EvalCtx(ctx context.Context, script string, keys []string, args ...interface{}) (value interface{}, err error) {
	err = r.brk.DoWithAcceptable(func() error {
		value, err = privateRedisWithContext(r.client, ctx).Eval(ctx, script, keys, args...).Result()
		// The breaker records recent error messages. Preserve errors.Is but
		// do not pass potentially sensitive Redis response text to it.
		if err != nil && !errors.Is(err, red.Nil) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			return privateRedisError{cause: err}
		}
		return err
	}, func(e error) bool { return e == nil || errors.Is(e, red.Nil) || errors.Is(e, context.Canceled) })
	return
}

// CloseEmailRedis is called after draining the mailer on shutdown.
func CloseEmailRedis() {
	if emailRedisClient != nil {
		_ = emailRedisClient.client.Close()
	}
}

// Avoid rendering arbitrary server-provided response text in error logs.
type privateRedisError struct{ cause error }

func (e privateRedisError) Error() string {
	return fmt.Sprintf("email Redis command failed (%T)", e.cause)
}
func (e privateRedisError) Unwrap() error { return e.cause }
