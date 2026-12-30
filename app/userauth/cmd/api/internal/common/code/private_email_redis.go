package code

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"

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

func newPrivateEmailRedis(client *redis.Redis, useTLS bool) *privateEmailRedis {
	var tlsConfig *tls.Config
	if useTLS {
		// Standard certificate validation, including the configured host.
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	var raw red.UniversalClient
	switch client.Type {
	case redis.NodeType:
		raw = red.NewClient(&red.Options{Addr: client.Addr, Password: client.Pass, MaxRetries: 3, TLSConfig: tlsConfig})
	case redis.ClusterType:
		raw = red.NewClusterClient(&red.ClusterOptions{Addrs: []string{client.Addr}, Password: client.Pass, MaxRetries: 3, TLSConfig: tlsConfig})
	default:
		panic(fmt.Sprintf("unsupported email Redis type: %s", client.Type))
	}
	return &privateEmailRedis{client: raw, brk: breaker.NewBreaker()}
}

func (r *privateEmailRedis) Eval(script string, keys []string, args ...interface{}) (interface{}, error) {
	return r.EvalCtx(context.Background(), script, keys, args...)
}

func (r *privateEmailRedis) EvalCtx(ctx context.Context, script string, keys []string, args ...interface{}) (value interface{}, err error) {
	err = r.brk.DoWithAcceptable(func() error {
		value, err = r.client.Eval(ctx, script, keys, args...).Result()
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
