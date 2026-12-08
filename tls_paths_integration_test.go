//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/RedisLabs/pubsub-sub-bench/internal/tlsbench"
	redis "github.com/redis/go-redis/v9"
)

type redisFixture struct {
	port, busPort, ca, cert, key string
	client                       *redis.Client
}

func unusedPort(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
}

func startRedisFixture(t *testing.T, encrypted, cluster bool, identity ...redisFixture) redisFixture {
	t.Helper()
	binary := os.Getenv("REDIS_SERVER")
	if binary == "" {
		t.Skip("set REDIS_SERVER to a TLS-enabled redis-server to run isolated native topology tests")
	}
	dir := t.TempDir()
	var material redisFixture
	if len(identity) > 0 {
		material = identity[0]
	} else {
		material = tlsFixtureIdentity(t)
	}
	ca, cert, key := material.ca, material.cert, material.key
	f := redisFixture{port: unusedPort(t), busPort: unusedPort(t), ca: ca, cert: cert, key: key}
	args := []string{"--bind", "127.0.0.1", "--save", "", "--appendonly", "no", "--dir", dir}
	var cfg *tls.Config
	if encrypted {
		args = append(args, "--port", "0", "--tls-port", f.port, "--tls-cert-file", cert, "--tls-key-file", key, "--tls-ca-cert-file", ca, "--tls-auth-clients", "yes")
		var err error
		cfg, err = buildTLSConfig(true, ca, cert, key, false)
		if err != nil {
			t.Fatal(err)
		}
	} else {
		args = append(args, "--port", f.port)
	}
	if cluster {
		args = append(args, "--cluster-enabled", "yes", "--cluster-config-file", filepath.Join(dir, "nodes.conf"), "--cluster-port", f.busPort, "--cluster-announce-ip", "127.0.0.1")
		if encrypted {
			args = append(args, "--tls-cluster", "yes")
		}
	}
	logPath := filepath.Join(dir, "redis.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, args...)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		logFile.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait(); _ = logFile.Close() })
	f.client = redis.NewClient(&redis.Options{Addr: net.JoinHostPort("127.0.0.1", f.port), TLSConfig: cfg, DialTimeout: time.Second, MaxRetries: -1})
	t.Cleanup(func() { _ = f.client.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for f.client.Ping(ctx).Err() != nil {
		if ctx.Err() != nil {
			data, _ := os.ReadFile(logPath)
			t.Fatalf("Redis startup: %s", data)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cluster {
		if err := f.client.Do(ctx, "CLUSTER", "ADDSLOTSRANGE", 0, 16383).Err(); err != nil {
			t.Fatal(err)
		}
		for {
			info, err := f.client.ClusterInfo(ctx).Result()
			if err == nil && strings.Contains(info, "cluster_state:ok") {
				break
			}
			if ctx.Err() != nil {
				t.Fatalf("cluster readiness: %s %v", info, err)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	return f
}

func configureRedisGroup(t *testing.T, f redisFixture, group string) {
	t.Helper()
	ctx := context.Background()
	settings, err := f.client.ConfigGet(ctx, "tls-groups").Result()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := settings["tls-groups"]; !ok {
		if os.Getenv("REQUIRE_TLS_GROUPS") == "1" {
			t.Fatal("Redis lacks tls-groups; use a compatible Redis/OpenSSL build")
		}
		t.Skip("Redis lacks tls-groups; group matrix requires a compatible build (REQUIRE_TLS_GROUPS=1 makes this fatal)")
	}
	for key, value := range map[string]string{"tls-protocols": "TLSv1.3", "tls-ciphersuites": "TLS_AES_128_GCM_SHA256", "tls-groups": group} {
		if err := f.client.ConfigSet(ctx, key, value).Err(); err != nil {
			t.Fatalf("%s=%s: %v", key, value, err)
		}
	}
	evidence, err := f.client.ConfigGet(ctx, "tls-*").Result()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("single-group server evidence: tls-groups=%s tls-protocols=%s tls-ciphersuites=%s", evidence["tls-groups"], evidence["tls-protocols"], evidence["tls-ciphersuites"])
}

func measuredFixtureClient(t *testing.T, f redisFixture, group string) (*redis.Client, *tlsbench.Recorder) {
	t.Helper()
	cfg, err := buildTLSConfig(true, f.ca, f.cert, f.key, false)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := (tlsbench.Options{Groups: group, Version: "TLSv1.3", ExpectedSuite: "TLS_AES_128_GCM_SHA256", Percentiles: "50,99,99.9"}).Configure(cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(&redis.Options{Addr: f.client.Options().Addr, TLSConfig: cfg, Dialer: measuredTLSDialer(cfg, rec, time.Second), MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	return client, rec
}

func TestTLSNamedGroupConnectionPaths(t *testing.T) {
	identity := tlsFixtureIdentity(t)
	for _, group := range []string{"X25519", "X25519MLKEM768"} {
		for _, cluster := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/cluster=%t", group, cluster), func(t *testing.T) {
				f := startRedisFixture(t, true, cluster, identity)
				configureRedisGroup(t, f, group)
				client, rec := measuredFixtureClient(t, f, group)
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if cluster {
					opt := client.Options()
					cc := redis.NewClusterClient(&redis.ClusterOptions{Addrs: []string{opt.Addr}, TLSConfig: opt.TLSConfig, Dialer: opt.Dialer})
					defer cc.Close()
					cc.ReloadState(ctx)
					count, nodes, _, err := updateSecondarySlicesCluster(cc, ctx)
					if err != nil || count != 1 {
						t.Fatalf("discovery: %d %v", count, err)
					}
					client, err = cc.MasterForKey(ctx, "{tls-path}:1")
					if err != nil {
						t.Fatal(err)
					}
					if nodes[0].Options().Dialer == nil {
						t.Fatal("discovered node lost measured dialer")
					}
				}
				if err := client.Ping(ctx).Err(); err != nil {
					t.Fatal(err)
				}
				beforeExpansion := rec.Snapshot().Full
				var held []*redis.Conn
				existing := int(client.PoolStats().TotalConns)
				for i := 0; i < existing+2; i++ {
					conn := client.Conn()
					held = append(held, conn)
					if err := conn.Ping(ctx).Err(); err != nil {
						t.Fatal(err)
					}
				}
				if rec.Snapshot().Full <= beforeExpansion {
					t.Fatal("pool expansion bypassed measured dialer")
				}
				for _, conn := range held {
					_ = conn.Close()
				}

				for _, sharded := range []bool{false, true} {
					channel := "{tls-path}:1"
					sub := client.Subscribe(ctx, channel)
					if sharded {
						_ = sub.Close()
						sub = client.SSubscribe(ctx, channel)
					}
					if _, err := sub.ReceiveTimeout(ctx, time.Second); err != nil {
						t.Fatal(err)
					}
					var err error
					if sharded {
						err = client.SPublish(ctx, channel, "verified").Err()
					} else {
						err = client.Publish(ctx, channel, "verified").Err()
					}
					if err != nil {
						t.Fatal(err)
					}
					msg, err := sub.ReceiveTimeout(ctx, time.Second)
					if err != nil {
						t.Fatal(err)
					}
					if message, ok := msg.(*redis.Message); !ok || message.Payload != "verified" {
						t.Fatalf("message: %#v", msg)
					}
					before := rec.Snapshot().Full
					_ = sub.Close()
					if sharded {
						sub = client.SSubscribe(ctx, channel)
					} else {
						sub = client.Subscribe(ctx, channel)
					}
					if _, err := sub.ReceiveTimeout(ctx, time.Second); err != nil {
						t.Fatal(err)
					}
					if rec.Snapshot().Full <= before {
						t.Fatal("replacement socket did not perform a measured handshake")
					}
					before = rec.Snapshot().Full
					if err := f.client.ClientKillByFilter(ctx, "TYPE", "pubsub").Err(); err != nil {
						t.Fatal(err)
					}
					if _, err := sub.ReceiveTimeout(ctx, time.Second); err == nil {
						t.Fatal("expected disconnect after CLIENT KILL")
					}
					// go-redis replaces the failed connection inside ReceiveTimeout.
					if _, err := sub.ReceiveTimeout(ctx, time.Second); err != nil {
						t.Fatal(err)
					}
					if rec.Snapshot().Full <= before {
						t.Fatal("automatic reconnect bypassed measured dialer")
					}
					_ = sub.Close()
				}
				snapshot := rec.Snapshot()
				if snapshot.First == nil || snapshot.First.Group != group || snapshot.First.Protocol != "TLS 1.3" || snapshot.First.Suite != "TLS_AES_128_GCM_SHA256" || snapshot.Resumed != 0 || snapshot.Failed != 0 {
					t.Fatalf("TLS report: %+v", snapshot)
				}
				if snapshot.Percentiles["p99.9"] != nil {
					t.Fatal("small sample must not report p99.9")
				}
				if len(snapshot.Seconds) == 0 {
					t.Fatal("missing one-second outcomes")
				}
				other := "X25519MLKEM768"
				if group == other {
					other = "X25519"
				}
				incompatible, badRec := measuredFixtureClient(t, f, other)
				if err := incompatible.Ping(ctx).Err(); err == nil {
					t.Fatal("incompatible named group unexpectedly succeeded")
				}
				if badRec.Snapshot().Failed == 0 {
					t.Fatal("failed handshake was not recorded")
				}
			})
		}
	}
}

func TestTLSBoundedSubscriberReconnect(t *testing.T) {
	f := startRedisFixture(t, true, false)
	configureRedisGroup(t, f, "X25519")
	for _, mode := range []string{"subscribe", "ssubscribe"} {
		for _, channels := range [][]string{{"{reconnect}:1"}, {"{reconnect}:1", "{reconnect}:2"}} {
			t.Run(fmt.Sprintf("%s/%d", mode, len(channels)), func(t *testing.T) {
				client, rec := measuredFixtureClient(t, f, "X25519")
				ctx, cancel := context.WithTimeout(context.Background(), 650*time.Millisecond)
				defer cancel()
				before := atomic.LoadUint64(&totalConnects)
				if err := subscriberRoutine("reconnect-test", mode, channels, false, 100, false, make(chan int64), ctx, client); err != nil {
					t.Fatal(err)
				}
				logical := atomic.LoadUint64(&totalConnects) - before
				if logical < 3 || rec.Snapshot().Full < 3 {
					t.Fatalf("idle reconnects: logical=%d report=%+v", logical, rec.Snapshot())
				}
				if atomic.LoadInt64(&totalSubscribedChannels) != 0 {
					t.Fatal("active subscriptions leaked")
				}
			})
		}
	}
}

func TestTLSCLIReportsFailuresAndPlaintext(t *testing.T) {
	f := startRedisFixture(t, true, false)
	configureRedisGroup(t, f, "X25519")
	bin := buildBinaryForTest(t)
	foreignCA, _, _ := generateTestCA(t, t.TempDir())
	if err := f.client.Do(context.Background(), "ACL", "SETUSER", "tls-denied", "on", ">test-password", "~*", "&*", "+ping", "+hello", "+info").Err(); err != nil {
		t.Fatal(err)
	}
	base := []string{"--tls", "--tls_ca", f.ca, "--tls_cert", f.cert, "--tls_key", f.key, "--host", "127.0.0.1", "--port", f.port, "--tls-version", "TLSv1.3", "--tls-groups", "X25519", "--clients", "1", "--redis-timeout", "1s"}
	for _, test := range []struct {
		name string
		args []string
		want string
	}{
		{"suite", []string{"--tls-ciphersuites", "TLS_AES_256_GCM_SHA384"}, "suite_mismatches"},
		{"redis-auth", []string{"--user", "nonexistent-tls-test-user", "--a", "wrong-password"}, "Error"},
		{"tcp", []string{"--port", unusedPort(t)}, "tcp_failures"},
		{"handshake", []string{"--tls-groups", "X25519MLKEM768"}, "failed"},
		{"untrusted-ca", []string{"--tls_ca", foreignCA}, "failed"},
		{"missing-client-cert", []string{"--tls_cert", "", "--tls_key", ""}, "Error"},
		{"subscriber-command", []string{"--user", "tls-denied", "--a", "test-password", "--clients", "4", "--mode", "subscribe"}, "Error"},
		{"publisher-command", []string{"--user", "tls-denied", "--a", "test-password", "--clients", "4", "--mode", "publish"}, "Error"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "result.json")
			args := append(append([]string{}, base...), test.args...)
			args = append(args, "--json-out-file", path)
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
			if err == nil || ctx.Err() != nil {
				t.Fatalf("expected bounded failure: %v %s", err, out)
			}
			if !strings.Contains(string(out), "TLS handshakes:") {
				t.Fatalf("missing partial stats: %s", out)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var result struct {
				TLS        map[string]any
				Error      string
				RedisError bool
			}
			if err := json.Unmarshal(data, &result); err != nil {
				t.Fatal(err)
			}
			if (test.name == "redis-auth" || strings.HasSuffix(test.name, "-command")) && !result.RedisError {
				t.Fatalf("missing Redis error classification: %s", data)
			}
			if result.Error == "" {
				t.Fatal("missing terminal error")
			}
			if test.want != "Error" {
				if n, ok := result.TLS[test.want].(float64); !ok || n <= 0 {
					t.Fatalf("missing %s: %s", test.want, data)
				}
			}
		})
	}
	plain := startRedisFixture(t, false, false)
	out, err := exec.Command(bin, "--host", "127.0.0.1", "--port", plain.port, "--mode", "publish", "--clients", "1", "--rps", "5", "--test-time", "1").CombinedOutput()
	if err != nil || strings.Contains(string(out), "TLS handshakes:") {
		t.Fatalf("plaintext regression: %v %s", err, out)
	}
}

func TestTLSNamedGroupCLIWorkloads(t *testing.T) {
	identity := tlsFixtureIdentity(t)
	if os.Getenv("REDIS_SERVER") == "" {
		t.Skip("set REDIS_SERVER for isolated named-group CLI workloads")
	}
	bin := buildBinaryForTest(t)
	for _, group := range []string{"X25519", "X25519MLKEM768"} {
		for _, cluster := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/cluster=%t", group, cluster), func(t *testing.T) {
				f := startRedisFixture(t, true, cluster, identity)
				configureRedisGroup(t, f, group)
				extra := []string{"--tls-groups", group, "--tls-version", "TLSv1.3", "--tls-ciphersuites", "TLS_AES_128_GCM_SHA256", "--tls-percentiles", "50,99,99.9", "--min-reconnect-interval", "200", "--max-reconnect-interval", "200", "--measure-rtt-latency"}
				if cluster {
					extra = append(extra, "--oss-cluster-api-distribute-subscribers")
				}
				result := runTLSBinaryEndToEnd(t, "127.0.0.1", f.port, f.ca, f.cert, f.key, bin, extra, cluster)
				data, err := json.Marshal(result.TLS)
				if err != nil {
					t.Fatal(err)
				}
				var snapshot tlsbench.Report
				if err := json.Unmarshal(data, &snapshot); err != nil {
					t.Fatal(err)
				}
				if snapshot.First == nil || snapshot.First.Group != group || snapshot.RequestedGroups != group || snapshot.RequestedVersion != "TLSv1.3" || snapshot.Full < 3 || snapshot.Failed != 0 {
					t.Fatalf("CLI transport report: %+v", snapshot)
				}
				if result.Error != "" || len(result.ServerInfo) == 0 || len(result.Workload) == 0 {
					t.Fatalf("incomplete run report: %+v", result)
				}
			})
		}
	}
}

func TestTLSCLIInvalidSettings(t *testing.T) {
	bin := buildBinaryForTest(t)
	for _, args := range [][]string{
		{"--tls-groups", "X25519"}, {"--tls-version", "TLSv1.3"}, {"--tls-ciphersuites", "TLS_AES_128_GCM_SHA256"}, {"--tls-percentiles", "50"},
		{"--tls", "--tls-groups", "P-256"}, {"--tls", "--tls-groups", "X25519,X25519"}, {"--tls", "--tls-version", "TLSv1.4"},
		{"--tls", "--tls-groups", "X25519", "--tls-version", "TLSv1.2"}, {"--tls", "--tls-ciphersuites", "not-a-suite"},
		{"--tls", "--tls-percentiles", "NaN"}, {"--tls", "--tls-percentiles", "101"}, {"--tls", "--tls-percentiles", "50,50"},
		{"--tls", "--tls-groups", "X25519", "--tls_insecure_skip_verify"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			args = append(args, "--port", "1")
			out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
			if err == nil || ctx.Err() != nil || strings.Contains(string(out), "connection refused") {
				t.Fatalf("invalid settings were not rejected before dial: %v %s", err, out)
			}
		})
	}
}

func tlsFixtureIdentity(t *testing.T) redisFixture {
	t.Helper()
	dir := t.TempDir()
	ca, caCert, caKey := generateTestCA(t, dir)
	cert, key := generateTestLeafCert(t, dir, caCert, caKey)
	return redisFixture{ca: ca, cert: cert, key: key}
}

func TestTLSSubscriberRecoversAndKeepsChannels(t *testing.T) {
	f := startRedisFixture(t, true, false)
	configureRedisGroup(t, f, "X25519")
	for _, mode := range []string{"subscribe", "ssubscribe"} {
		t.Run(mode, func(t *testing.T) {
			client, rec := measuredFixtureClient(t, f, "X25519")
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			done := make(chan error, 1)
			channels := []string{"{recovery}:1", "{recovery}:2"}
			go func() {
				done <- subscriberRoutine("recovery", mode, channels, false, 500, false, make(chan int64), ctx, client)
			}()
			t.Cleanup(func() { cancel(); <-done })
			waitChannels := func() {
				t.Helper()
				for ctx.Err() == nil {
					counts, err := f.client.PubSubNumSub(ctx, channels...).Result()
					if mode == "ssubscribe" {
						counts, err = f.client.PubSubShardNumSub(ctx, channels...).Result()
					}
					if err == nil && counts[channels[0]] > 0 && counts[channels[1]] > 0 {
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
				t.Fatal("subscriber did not restore the full channel set")
			}
			waitChannels()
			before := rec.Snapshot().Full
			if err := f.client.ClientKillByFilter(ctx, "TYPE", "pubsub").Err(); err != nil {
				t.Fatal(err)
			}
			waitChannels()
			if rec.Snapshot().Full <= before {
				t.Fatal("server disconnect did not trigger a measured handshake")
			}
			before = rec.Snapshot().Full
			for rec.Snapshot().Full <= before && ctx.Err() == nil {
				time.Sleep(10 * time.Millisecond)
			}
			waitChannels()
			count := atomic.LoadUint64(&totalMessages)
			for _, channel := range channels {
				var err error
				if mode == "ssubscribe" {
					err = f.client.SPublish(ctx, channel, "after-reconnect").Err()
				} else {
					err = f.client.Publish(ctx, channel, "after-reconnect").Err()
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			for atomic.LoadUint64(&totalMessages) < count+2 && ctx.Err() == nil {
				time.Sleep(10 * time.Millisecond)
			}
			if ctx.Err() != nil {
				t.Fatal("messages did not arrive on both restored channels")
			}
		})
	}
}

func TestTLSDiscoveredMasters(t *testing.T) {
	if os.Getenv("REDIS_SERVER") == "" {
		t.Skip("set REDIS_SERVER for isolated multi-master cluster tests")
	}
	identity := tlsFixtureIdentity(t)
	bin := buildBinaryForTest(t)
	for _, group := range []string{"X25519", "X25519MLKEM768"} {
		t.Run(group, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var nodes []redisFixture
			for i := 0; i < 3; i++ {
				f := startRedisFixture(t, true, true, identity)
				configureRedisGroup(t, f, group)
				if err := f.client.Do(ctx, "CLUSTER", "FLUSHSLOTS").Err(); err != nil {
					t.Fatal(err)
				}
				lo, hi := i*16384/3, (i+1)*16384/3-1
				if err := f.client.Do(ctx, "CLUSTER", "ADDSLOTSRANGE", lo, hi).Err(); err != nil {
					t.Fatal(err)
				}
				nodes = append(nodes, f)
			}
			for _, node := range nodes[1:] {
				if err := nodes[0].client.Do(ctx, "CLUSTER", "MEET", "127.0.0.1", node.port, node.busPort).Err(); err != nil {
					t.Fatal(err)
				}
			}
			for _, node := range nodes {
				for {
					info, err := node.client.ClusterInfo(ctx).Result()
					if err == nil && strings.Contains(info, "cluster_state:ok") && strings.Contains(info, "cluster_known_nodes:3") {
						break
					}
					if ctx.Err() != nil {
						t.Fatalf("cluster did not converge: %s %v", info, err)
					}
					time.Sleep(20 * time.Millisecond)
				}
			}
			seed, rec := measuredFixtureClient(t, nodes[0], group)
			opt := seed.Options()
			cc := redis.NewClusterClient(&redis.ClusterOptions{Addrs: []string{opt.Addr}, TLSConfig: opt.TLSConfig, Dialer: opt.Dialer})
			defer cc.Close()
			count, masters, _, err := updateSecondarySlicesCluster(cc, ctx)
			if err != nil || count != 3 {
				t.Fatalf("master discovery: count=%d err=%v", count, err)
			}
			for _, master := range masters {
				if err := master.Ping(ctx).Err(); err != nil {
					t.Fatal(err)
				}
			}
			visited := make(map[string]bool)
			for i := 0; len(visited) < 3 && i < 100; i++ {
				channel := fmt.Sprintf("{node-%d}:1", i)
				master, err := cc.MasterForKey(ctx, channel)
				if err != nil {
					t.Fatal(err)
				}
				if visited[master.Options().Addr] {
					continue
				}
				visited[master.Options().Addr] = true
				sub := master.SSubscribe(ctx, channel)
				defer sub.Close()
				if _, err := sub.ReceiveTimeout(ctx, time.Second); err != nil {
					t.Fatal(err)
				}
				if err := cc.SPublish(ctx, channel, "discovered-master").Err(); err != nil {
					t.Fatal(err)
				}
				value, err := sub.ReceiveTimeout(ctx, time.Second)
				if err != nil {
					t.Fatal(err)
				}
				if msg, ok := value.(*redis.Message); !ok || msg.Payload != "discovered-master" {
					t.Fatalf("unexpected delivery: %#v", value)
				}
			}
			if len(visited) != 3 || rec.Snapshot().Full < 6 {
				t.Fatalf("discovered paths: nodes=%v report=%+v", visited, rec.Snapshot())
			}
			result := runTLSBinaryEndToEnd(t, "127.0.0.1", nodes[0].port, identity.ca, identity.cert, identity.key, bin, []string{"--tls-groups", group, "--tls-version", "TLSv1.3", "--tls-ciphersuites", "TLS_AES_128_GCM_SHA256", "--oss-cluster-api-distribute-subscribers"}, true)
			if len(result.ServerInfo) != 3 || len(result.Addresses) != 3 {
				t.Fatalf("CLI did not report all discovered masters: %+v", result)
			}
		})
	}
}

func TestTLSIdleSignalReports(t *testing.T) {
	f := startRedisFixture(t, true, false)
	bin := buildBinaryForTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "signal.json")
	cmd := exec.CommandContext(ctx, bin, "--tls", "--tls_ca", f.ca, "--tls_cert", f.cert, "--tls_key", f.key, "--host", "127.0.0.1", "--port", f.port, "--clients", "1", "--channel-minimum", "1", "--channel-maximum", "1", "--subscriber-prefix", "signal:", "--json-out-file", path)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	waited := false
	t.Cleanup(func() {
		cancel()
		if !waited {
			<-done
		}
	})
	waitForSubscriberReady(t, "127.0.0.1", f.port, f.client.Options().TLSConfig, "signal:1", 5*time.Second, false)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	err := <-done
	waited = true
	if err != nil || ctx.Err() != nil {
		t.Fatalf("idle shutdown: %v %s", err, output.String())
	}
	if !strings.Contains(output.String(), "TLS handshakes:") {
		t.Fatalf("missing final TLS report: %s", output.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		TLS   tlsbench.Report
		Error string
	}
	if err := json.Unmarshal(data, &result); err != nil {
		t.Fatal(err)
	}
	if result.Error != "" || result.TLS.Full < 2 || result.TLS.RequestedGroups != "" {
		t.Fatalf("ordinary TLS signal report: %s", data)
	}
}
