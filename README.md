
[![license](https://img.shields.io/github/license/redis-performance/pubsub-sub-bench.svg)](https://github.com/redis-performance/pubsub-sub-bench)
[![GitHub issues](https://img.shields.io/github/release/redis-performance/pubsub-sub-bench.svg)](https://github.com/redis-performance/pubsub-sub-bench/releases/latest)
[![codecov](https://codecov.io/github/redis-performance/pubsub-sub-bench/branch/main/graph/badge.svg?token=B6ISQSDK3Y)](https://codecov.io/github/redis-performance/pubsub-sub-bench)
[![Unit Tests](https://github.com/redis-performance/pubsub-sub-bench/workflows/Unit%20Tests/badge.svg)](https://github.com/redis-performance/pubsub-sub-bench/actions/workflows/unit-tests.yml)
[![Docker Build](https://github.com/redis-performance/pubsub-sub-bench/workflows/Docker%20Build%20-%20PR%20Validation/badge.svg)](https://github.com/redis-performance/pubsub-sub-bench/actions/workflows/docker-build-pr.yml)
[![Docker Hub](https://img.shields.io/docker/pulls/redis/pubsub-sub-bench)](https://hub.docker.com/r/redis/pubsub-sub-bench)


## Overview

When benchmarking a Pub/Sub Systems, we specifically require two distinct roles ( publishers and subscribers ) as benchmark participants - this repo contains code to mimic the subscriber workload on Redis Pub/Sub.

Several aspects can dictate the overall system performance, like the:
- Payload size (controlled on publisher)
- Number of Pub/Sub channels (controlled on publisher)
- Total message traffic per channel (controlled on publisher)
- Number of subscribers per channel (controlled on subscriber)
- Subscriber distribution per shard and channel (controlled on subscriber)

## Installation

### Docker (Recommended)

The easiest way to run pubsub-sub-bench is using Docker:

```bash
# Pull the latest image

# Run with help

# Example: Subscribe to channels
  -host localhost -port 6379 -mode subscribe \
  -clients 10 -test-time 30

# Example: With JSON output (mount current directory)
  -json-out-file results.json -host localhost -mode subscribe
```

For detailed Docker usage, see [DOCKER_SETUP.md](DOCKER_SETUP.md).

### Download Standalone binaries ( no Golang needed )

If you don't have go on your machine and just want to use the produced binaries you can download the following prebuilt bins:

https://github.com/redis-performance/pubsub-sub-bench/releases/latest

| OS | Arch | Link |
| :---         |     :---:      |          ---: |
| Linux   | amd64  (64-bit X86)     | [pubsub-sub-bench-linux-amd64](https://github.com/redis-performance/pubsub-sub-bench/releases/latest/download/pubsub-sub-bench-linux-amd64.tar.gz)    |
| Linux   | arm64 (64-bit ARM)     | [pubsub-sub-bench-linux-arm64](https://github.com/redis-performance/pubsub-sub-bench/releases/latest/download/pubsub-sub-bench-linux-arm64.tar.gz)    |
| Darwin   | amd64  (64-bit X86)     | [pubsub-sub-bench-darwin-amd64](https://github.com/redis-performance/pubsub-sub-bench/releases/latest/download/pubsub-sub-bench-darwin-amd64.tar.gz)    |
| Darwin   | arm64 (64-bit ARM)     | [pubsub-sub-bench-darwin-arm64](https://github.com/redis-performance/pubsub-sub-bench/releases/latest/download/pubsub-sub-bench-darwin-arm64.tar.gz)    |

Here's how bash script to download and try it:

```bash
wget -c https://github.com/redis-performance/pubsub-sub-bench/releases/latest/download/pubsub-sub-bench-$(uname -mrs | awk '{ print tolower($1) }')-$(dpkg --print-architecture).tar.gz -O - | tar -xz

# give it a try
./pubsub-sub-bench --help
```


### Installation in a Golang env

Go 1.25 or later is required (including for the Docker build and release binaries).

To install the benchmark utility with a Go Env do as follow:

`go get` and then `go install`:
```bash
# Fetch this repo
go get github.com/redis-performance/pubsub-sub-bench
cd $GOPATH/src/github.com/redis-performance/pubsub-sub-bench
make
```

## Usage of pubsub-sub-bench

```
Usage of ./pubsub-sub-bench:
  -a string
    	Password for Redis Auth.
  -channel-maximum int
    	channel ID maximum value ( each channel has a dedicated thread ). (default 100)
  -channel-minimum int
    	channel ID minimum value ( each channel has a dedicated thread ). (default 1)
  -client-output-buffer-limit-pubsub string
    	Specify client output buffer limits for clients subscribed to at least one pubsub channel or pattern. If the value specified is different that the one present on the DB, this setting will apply.
  -client-update-tick int
    	client update tick in seconds. (default 1)
  -clients int
    	Number of parallel connections. (default 50)
  -cpuprofile string
    	write cpu profile to file
  -data-size int
    	Payload size in bytes. In RTT mode, timestamp (13 bytes) + space + padding to reach this size. (default 128)
  -host string
    	redis host. (default "127.0.0.1")
  -json-out-file string
    	Name of json output file, if not set, will not print to json.
  -max-number-channels-per-subscriber int
    	max number of channels to subscribe to, per connection. (default 1)
  -max-reconnect-interval int
    	max reconnect interval in milliseconds. if 0 disable (s)unsubscribe/(s)ubscribe.
  -measure-rtt-latency
    	Enable RTT latency measurement. Publisher sends timestamp in message, subscriber measures round-trip time.
  -messages int
    	Number of total messages per subscriber per channel. Mutually exclusive with --test-time.
  -min-number-channels-per-subscriber int
    	min number of channels to subscribe to, per connection. (default 1)
  -min-reconnect-interval int
    	min reconnect interval in milliseconds. if 0 disable (s)unsubscribe/(s)ubscribe.
  -mode string
    	Mode: 'subscribe', 'ssubscribe', 'publish', or 'spublish'. (default "subscribe")
  -oss-cluster-api-distribute-subscribers
    	read cluster slots and distribute subscribers among them (Redis OSS Cluster mode).
  -pool_size int
    	Maximum number of socket connections per node.
  -port string
    	redis port. (default "6379")
  -print-messages
    	print messages.
  -rand-seed int
    	Random deterministic seed. (default 12345)
  -redis-timeout duration
    	determines the timeout to pass to redis connection setup. It adjust the connection, read, and write timeouts. (default 30s)
  -resp int
    	redis command response protocol (2 - RESP 2, 3 - RESP 3) (default 2)
  -rps int
    	Max rps for publisher mode. If 0 no limit is applied and the DB is stressed up to maximum.
  -rps-burst int
    	Max rps burst for publisher mode. If 0 the allowed burst will be the amount of clients.
  -subscriber-prefix string
    	prefix for subscribing to channel, used in conjunction with channel-minimum and channel-maximum. (default "channel-")
  -subscribers-per-channel int
    	number of subscribers per channel. (default 1)
  -subscribers-placement-per-channel string
    	(dense,sparse) dense - Place all subscribers to channel in a specific shard. sparse- spread the subscribers across as many shards possible, in a round-robin manner. (default "dense")
  -test-time int
    	Number of seconds to run the test, after receiving the first message. Mutually exclusive with --messages.
  -tls
    	Enable TLS when connecting to Redis.
  -tls-groups string
        Comma-separated named groups: X25519, X25519MLKEM768 (requires verified TLS).
  -tls-version string
        Exact TLS version: TLSv1.3 or TLSv1.2. Groups/suite require TLSv1.3.
  -tls-ciphersuites string
        One expected TLS 1.3 suite, checked after negotiation.
  -tls-percentiles string
        Handshake latency percentiles (default 50,99,99.9); insufficient samples report N/A.
  -tls_ca string
    	CA cert file to verify the Redis server certificate, used in conjunction with --tls.
  -tls_cert string
    	Client cert file for mutual TLS, used in conjunction with --tls and --tls_key.
  -tls_insecure_skip_verify
    	Skip TLS certificate verification (insecure), used in conjunction with --tls.
  -tls_key string
    	Client key file for mutual TLS, used in conjunction with --tls and --tls_cert.
  -user string
    	Used to send ACL style 'AUTH username pass'. Needs -a.
  -verbose
    	verbose print.
  -version
    	print version and exit.
```

## Examples

### Example 1: Create 10 subscribers that will subscribe to 2000 channels

Subscriber

```bash
./pubsub-sub-bench --clients 10 --channel-maximum 2000 --channel-minimum 1 \
  --min-number-channels-per-subscriber 2000 --max-number-channels-per-subscriber 2000
```

Publisher (using memtier_benchmark)

```bash
memtier_benchmark --key-prefix "channel-" --key-maximum 2000 --key-minimum 1 \
  --command "PUBLISH __key__ __data__" --test-time 60 --pipeline 10
```

### Example 2: Built-in publisher mode with rate limiting

Publisher (using pubsub-sub-bench)

```bash
./pubsub-sub-bench --mode publish --clients 5 --channel-maximum 100 --channel-minimum 1 \
  --min-number-channels-per-subscriber 10 --max-number-channels-per-subscriber 10 \
  --rps 10000 --data-size 256 --test-time 60
```

Subscriber

```bash
./pubsub-sub-bench --mode subscribe --clients 10 --channel-maximum 100 --channel-minimum 1 \
  --subscribers-per-channel 1 --test-time 60
```

### Example 3: RTT latency measurement with configurable payload size

Publisher with RTT measurement

```bash
./pubsub-sub-bench --mode publish --clients 5 --channel-maximum 50 --channel-minimum 1 \
  --measure-rtt-latency --data-size 512 --rps 5000 --test-time 30
```

Subscriber with RTT measurement

```bash
./pubsub-sub-bench --mode subscribe --clients 10 --channel-maximum 50 --channel-minimum 1 \
  --measure-rtt-latency --test-time 30
```

The RTT mode will display average round-trip latency in milliseconds. The `--data-size` parameter ensures messages are 512 bytes (timestamp + padding).

### Example 4: Sharded Pub/Sub (SSUBSCRIBE/SPUBLISH)

Publisher using sharded pub/sub

```bash
./pubsub-sub-bench --mode spublish --clients 5 --channel-maximum 100 --channel-minimum 1 \
  --data-size 128 --test-time 60
```

Subscriber using sharded pub/sub

```bash
./pubsub-sub-bench --mode ssubscribe --clients 10 --channel-maximum 100 --channel-minimum 1 \
  --subscribers-per-channel 2 --test-time 60
```

### Example 5: Redis OSS Cluster with distributed subscribers

```bash
./pubsub-sub-bench --mode subscribe --host cluster-node-1 --port 6379 \
  --oss-cluster-api-distribute-subscribers \
  --clients 50 --channel-maximum 1000 --channel-minimum 1 \
  --subscribers-placement-per-channel sparse --test-time 120
```

This will distribute subscribers across cluster nodes in a round-robin manner.

### Example 6: Connecting to a TLS-enabled Redis

```bash
./pubsub-sub-bench --mode subscribe --host redis-tls-host --port 6390 \
  --tls --tls_ca /path/to/ca.crt \
  --clients 10 --channel-maximum 100 --channel-minimum 1 --test-time 30
```

For mutual TLS (client certificate required by the server), also pass `--tls_cert`/`--tls_key`:

```bash
./pubsub-sub-bench --mode publish --host redis-tls-host --port 6390 \
  --tls --tls_ca /path/to/ca.crt --tls_cert /path/to/client.crt --tls_key /path/to/client.key \
  --clients 5 --channel-maximum 100 --channel-minimum 1 --rps 1000 --test-time 30
```

Use `--tls_insecure_skip_verify` to skip server certificate verification (not recommended outside of local testing).

### TLS 1.3 classical versus hybrid benchmarks (Go client)

These options apply to the **Go executable only**. The `js/node-redis` and
`js/ioredis` clients do not implement these flags or handshake reports.
`--tls-groups X25519` selects classical key exchange;
`--tls-groups X25519MLKEM768` selects hybrid key exchange. A singleton list cannot
fall back to the other group. A comma-separated list intentionally permits any
listed group and is unsuitable for an isolated classical/hybrid comparison.
Explicit groups or suites imply exact TLS 1.3 unless an incompatible version is
specified, which fails. `--tls-version TLSv1.3` sets both version bounds.
Unsupported names, duplicate groups/percentiles and TLS flags without `--tls`
fail before dialing. Named-group/suite benchmarks reject
`--tls_insecure_skip_verify`; ordinary TLS retains that existing option.

Use an **existing server** configured with a verified classical certificate,
TLS 1.3, both groups enabled, and exactly `TLS_AES_128_GCM_SHA256` as its TLS 1.3
suite. Verify the actual Redis build supports `tls-groups`; a TLS-capable Redis
or OpenSSL version number alone is not evidence. The server administrator can
provide `CONFIG GET tls-groups tls-protocols tls-ciphersuites` output. For
independent negotiation evidence, run each arm against a single-group endpoint
or retain server instrumentation/handshake captures. Keep certificate, suite,
server build, topology and workload fixed between arms. Go cannot set TLS 1.3
cipher suites: `--tls-ciphersuites` **checks the negotiated suite** and closes
mismatched connections before issuing Redis commands. It accepts one of
`TLS_AES_128_GCM_SHA256`, `TLS_AES_256_GCM_SHA384`, or
`TLS_CHACHA20_POLY1305_SHA256`.

The following Bash commands run matched subscribers and publishers against that
server. Set paths and endpoint once; use the same files for both arms. Omit the
client cert/key pair only if the server does not require mTLS.

```bash
HOST=redis.example.test
PORT=6380
CA=/path/to/ca.crt
CERT=/path/to/client.crt
KEY=/path/to/client.key

transport=(--host "$HOST" --port "$PORT" --tls --tls_ca "$CA"
  --tls_cert "$CERT" --tls_key "$KEY" --tls-version TLSv1.3
  --tls-ciphersuites TLS_AES_128_GCM_SHA256 --tls-percentiles 50,99,99.9)
workload=(--channel-minimum 1 --channel-maximum 1
  --min-number-channels-per-subscriber 1 --max-number-channels-per-subscriber 1
  --subscriber-prefix 'tlsbench:{matched}:' --rand-seed 12345 --pool_size 16
  --data-size 128 --measure-rtt-latency)

for group in X25519 X25519MLKEM768; do
  ./pubsub-sub-bench "${transport[@]}" "${workload[@]}" \
    --tls-groups "$group" --mode subscribe --clients 16 --test-time 30 \
    --min-reconnect-interval 0 --max-reconnect-interval 0 \
    --json-out-file "steady-$group-subscriber.json" &
  subscriber_pid=$!
  ./pubsub-sub-bench "${transport[@]}" "${workload[@]}" \
    --tls-groups "$group" --mode publish --clients 4 --rps 1000 --rps-burst 4 \
    --test-time 40 --json-out-file "steady-$group-publisher.json"
  wait "$subscriber_pid"
done
```

Publishers run longer because subscriber `--test-time` starts after the first
message. Startup messages can be lost before subscription acknowledgement;
Pub/Sub does not queue them. Existing per-message timing is retained, with
publisher millisecond timestamps converted to microseconds before subtraction.
The flag calls this RTT, but it measures publisher-to-subscriber delivery delay
and requires synchronized clocks when processes run on different machines.

For **bounded subscriber churn**, repeat the same pair with subscriber
`--min-reconnect-interval 1000 --max-reconnect-interval 1000` and separate
`churn-$group-*.json` files. Every scheduled reconnect closes the old Pub/Sub
socket and subscribes the new socket to the complete channel set, including
single-channel subscriptions. Idle subscribers also reconnect. Compare delivery
rate, delay and handshake cost; reconnect gaps can lose messages. Keep the
publisher steady. Neither new pool connections nor a physical handshake is
inferred to be a logical reconnect.

For **Redis OSS Cluster**, add `--oss-cluster-api-distribute-subscribers` to both
processes and choose a TLS seed node. Every advertised node address must be
reachable and covered by its certificate. For **sharded Pub/Sub**, also change
`subscribe`/`publish` to `ssubscribe`/`spublish`; keep the hash tag shown above so
all channels assigned to a connection share a slot. The existing client selects
a master using its first channel; arbitrary cross-slot channel sets and
resharding during the run are not handled by this benchmark. Run each topology
as its own matched pair.

All TLS sockets use one shared recorder, including initial PING/control
connections, cluster discovery, node clients, publisher pool expansion,
subscriber creation and automatic/scheduled replacement sockets. No measurement
runs per successful Redis command. Omitting `--tls-groups` keeps Go's ordinary
TLS negotiation defaults while still recording handshakes. Plaintext retains the
standard go-redis dialer and produces no TLS report.

Text reports and the JSON `TLS` object separate requested settings from the
first negotiated protocol, suite, group and certificate key algorithm. This is
first-connection evidence, not a per-node negotiation inventory. The recorder
counts actual full/resumed/failed handshakes, TCP failures and suite mismatches;
Go's client session cache is disabled, so these runs normally use full
handshakes. Suite mismatches are completed handshakes rejected by the subsequent
suite check, not failed TLS protocol handshakes. `RedisError` identifies a terminal
Redis error response separately; `Error` preserves the terminal failure text.
Workers and clients stop before final reporting, including on SIGINT/SIGTERM or
terminal errors. Invalid configuration cannot produce handshake samples.

Latency is TLS handshake wall time in microseconds, excluding TCP dialing and
Redis AUTH/commands. Percentiles use successful handshakes and report `N/A`
(JSON `null`) when sample resolution is insufficient: p99 needs at least 100
samples and p99.9 at least 1,000. Full/resumed outcomes are counted separately;
the latency distribution combines them. One-second outcome buckets retain a
60-second window ending at the most recent handshake; older omitted outcomes
are counted in the report, while lifetime totals remain complete. These are final reports,
not a live one-second telemetry stream. The CLI's **Logical Connect Rate** is
an application counter, not a TCP/TLS handshake rate.

JSON also records workload settings, Go/tool and go-redis versions, architecture,
session policy and each discovered node's `INFO server` (or an explicit
unavailable reason). Archive server crypto library/provider versions, server
architecture/build, certificate signature details, TLS configuration, and
session/ticket policy alongside results; these are not all exposed by Redis
`INFO`. Never label a hybrid run verified solely from its requested flags.

### TLS integration validation

`make test` runs Go unit tests with the race detector. `make test-integration`
retains the disposable Docker TLS harness. A local TLS-enabled Redis binary can
instead run the existing tests plus isolated real-server topology/group tests:

```bash
REDIS_SERVER=/absolute/path/to/redis-server REQUIRE_TLS_GROUPS=1 make test-integration
```

Native tests create fresh CA/certificates, temporary data directories and ports,
and terminate only their own Redis processes. The group matrix enforces the
same server suite, checks `tls-groups`, and exercises both singleton groups,
incompatible peers, subscriber/publisher/control paths, single-master and
three-master cluster discovery, standard/sharded delivery, pool expansion,
server-forced and idle reconnects, and CLI error reports.
`REQUIRE_TLS_GROUPS=1` fails unsupported server builds instead of skipping the
matrix. CI runs both the native group matrix and the existing Docker certificate
and ordinary-TLS CLI tests. Local runs without `REDIS_SERVER` skip the native
topology tests. Failover/resharding and performance claims require
separate workload runs; these tests establish correctness, not a speedup.
