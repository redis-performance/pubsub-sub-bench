package main

import (
	"context"
	"crypto/tls"
	"net"
	"time"

	"github.com/RedisLabs/pubsub-sub-bench/internal/tlsbench"
)

func measuredTLSDialer(cfg *tls.Config, recorder *tlsbench.Recorder, timeout time.Duration) func(context.Context, string, string) (net.Conn, error) {
	if cfg == nil {
		return nil
	}
	// Match go-redis v9.0.5's default dialer; a custom Dialer replaces its TLS wrapper.
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 5 * time.Minute}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		return recorder.Dial(ctx, network, address, dialer, cfg)
	}
}
