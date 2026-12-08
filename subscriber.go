package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/ioutil"
	"log"
	"math"
	"math/rand"
	"net"
	"os"
	"os/signal"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"text/tabwriter"
	"time"

	hdrhistogram "github.com/HdrHistogram/hdrhistogram-go"
	"github.com/RedisLabs/pubsub-sub-bench/internal/tlsbench"
	redis "github.com/redis/go-redis/v9"
	"golang.org/x/time/rate"
)

const (
	redisPoolSize              = "pool_size"
	redisPoolSizeDefault       = 0
	redisTLS                   = "tls"
	redisTLSCA                 = "tls_ca"
	redisTLSCert               = "tls_cert"
	redisTLSKey                = "tls_key"
	redisTLSInsecureSkipVerify = "tls_insecure_skip_verify"
	timestampSize              = 13 // UnixMilli() produces 13-digit number
)

const Inf = rate.Limit(math.MaxFloat64)

var totalMessages uint64
var totalSubscribedChannels int64
var totalPublishers int64
var totalConnects uint64
var clusterSlicesMu sync.Mutex

type testResult struct {
	RedisError            bool              `json:"RedisError,omitempty"`
	StartTime             int64             `json:"StartTime"`
	Duration              float64           `json:"Duration"`
	Mode                  string            `json:"Mode"`
	MessageRate           float64           `json:"MessageRate"`
	TotalMessages         uint64            `json:"TotalMessages"`
	TotalSubscriptions    int               `json:"TotalSubscriptions"`
	ChannelMin            int               `json:"ChannelMin"`
	ChannelMax            int               `json:"ChannelMax"`
	SubscribersPerChannel int               `json:"SubscribersPerChannel"`
	MessagesPerChannel    int64             `json:"MessagesPerChannel"`
	MessageRateTs         []float64         `json:"MessageRateTs"`
	OSSDistributedSlots   bool              `json:"OSSDistributedSlots"`
	Addresses             []string          `json:"Addresses"`
	TLS                   any               `json:"TLS,omitempty"`
	Workload              map[string]any    `json:"Workload,omitempty"`
	ServerInfo            map[string]string `json:"ServerInfo,omitempty"`
	Error                 string            `json:"Error,omitempty"`
}

func publisherRoutine(clientName string, channels []string, mode string, measureRTT bool, verbose bool, dataSize int, ctx context.Context, client *redis.Client, useLimiter bool, rateLimiter *rate.Limiter) error {

	if verbose {
		log.Printf("Publisher %s started. Mode: %s | Channels: %d | Payload: %s",
			clientName, mode, len(channels),
			func() string {
				if measureRTT {
					return fmt.Sprintf("RTT timestamp + padding to %d bytes", dataSize)
				}
				return fmt.Sprintf("fixed size %d bytes", dataSize)
			}(),
		)
	}

	// Pre-generate payload once per goroutine
	// For RTT mode: we'll use a template with padding that we'll prepend timestamp to
	// Timestamp format: 13 bytes (e.g., "1762249648882")
	// Format: "<timestamp> <padding>" to reach dataSize
	var paddingPayload string
	if measureRTT && dataSize > timestampSize+1 {
		// +1 for space separator
		paddingSize := dataSize - timestampSize - 1
		paddingPayload = strings.Repeat("A", paddingSize)
	} else if !measureRTT {
		paddingPayload = strings.Repeat("A", dataSize)
	}

	for {
		select {
		case <-ctx.Done():
			log.Printf("Publisher %s exiting due to context cancellation.", clientName)
			return nil

		default:
			var msg string

			for _, ch := range channels {
				if useLimiter {
					if err := rateLimiter.Wait(ctx); err != nil {
						return nil
					}
				}
				if measureRTT {
					now := time.Now().UnixMilli()
					if dataSize > timestampSize+1 {
						// Format: "<timestamp> <padding>"
						msg = strconv.FormatInt(int64(now), 10) + " " + paddingPayload
					} else {
						// Just timestamp if dataSize is too small
						msg = strconv.FormatInt(int64(now), 10)
					}
				} else {
					msg = paddingPayload
				}
				var err error
				switch mode {
				case "spublish":
					err = client.SPublish(ctx, ch, msg).Err()
				default:
					err = client.Publish(ctx, ch, msg).Err()
				}
				if err != nil {
					if ctx.Err() != nil {
						return nil
					}
					return fmt.Errorf("Redis publish %s: %w", ch, err)
				}
				atomic.AddUint64(&totalMessages, 1)
			}
		}
	}
}

func subscriberRoutine(clientName, mode string, channels []string, verbose bool, connectionReconnectInterval int, measureRTT bool, rttLatencyChannel chan int64, ctx context.Context, client *redis.Client) error {
	var pubsub *redis.PubSub
	var nextReconnect time.Time
	connected := false
	defer func() {
		if pubsub != nil {
			_ = pubsub.Close()
		}
		if connected {
			atomic.AddInt64(&totalSubscribedChannels, -int64(len(channels)))
		}
	}()
	subscribe := func() {
		if pubsub != nil {
			_ = pubsub.Close()
		}
		if connected {
			atomic.AddInt64(&totalSubscribedChannels, -int64(len(channels)))
			connected = false
		}
		if mode == "ssubscribe" {
			pubsub = client.SSubscribe(ctx, channels...)
		} else {
			pubsub = client.Subscribe(ctx, channels...)
		}
		if connectionReconnectInterval > 0 {
			nextReconnect = time.Now().Add(time.Duration(connectionReconnectInterval) * time.Millisecond)
		}
	}
	subscribe()
	for ctx.Err() == nil {
		if !nextReconnect.IsZero() && !time.Now().Before(nextReconnect) {
			subscribe()
		}
		// ReceiveMessage ignores context cancellation while blocked in go-redis v9.0.5.
		// A bounded read lets idle subscribers stop and reconnect on schedule.
		readTimeout := 250 * time.Millisecond
		if !nextReconnect.IsZero() && time.Until(nextReconnect) < readTimeout {
			readTimeout = max(time.Nanosecond, time.Until(nextReconnect))
		}
		value, err := pubsub.ReceiveTimeout(ctx, readTimeout)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				continue
			}
			// go-redis already attempts to reopen/resubscribe after a read failure.
			var opErr *net.OpError
			if errors.Is(err, io.EOF) || (errors.As(err, &opErr) && opErr.Op == "read") {
				continue
			}
			return fmt.Errorf("Redis subscriber %s: %w", clientName, err)
		}
		switch msg := value.(type) {
		case *redis.Subscription:
			if !connected {
				connected = true
				atomic.AddInt64(&totalSubscribedChannels, int64(len(channels)))
				atomic.AddUint64(&totalConnects, 1)
			}
		case *redis.Message:
			if verbose {
				log.Printf("received message in channel %s. Message: %s", msg.Channel, msg.Payload)
			}
			if measureRTT {
				timestampStr := msg.Payload
				if len(timestampStr) > timestampSize {
					timestampStr = timestampStr[:timestampSize]
				}
				if ts, err := strconv.ParseInt(timestampStr, 10, 64); err == nil {
					rtt := time.Now().UnixMicro() - ts*1000
					select {
					case rttLatencyChannel <- rtt:
					case <-ctx.Done():
						return nil
					}
				} else {
					log.Printf("Invalid timestamp in message: %s, err: %v", timestampStr, err)
				}
			}
			atomic.AddUint64(&totalMessages, 1)
		}
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() (runErr error) {
	host := flag.String("host", "127.0.0.1", "redis host.")
	port := flag.String("port", "6379", "redis port.")
	cpuprofile := flag.String("cpuprofile", "", "write cpu profile to file")
	rps := flag.Int64("rps", 0, "Max rps for publisher mode. If 0 no limit is applied and the DB is stressed up to maximum.")
	rpsburst := flag.Int64("rps-burst", 0, "Max rps burst for publisher mode. If 0 the allowed burst will be the amount of clients.")
	password := flag.String("a", "", "Password for Redis Auth.")
	dataSize := flag.Int("data-size", 128, "Payload size in bytes. In RTT mode, timestamp (13 bytes) + space + padding to reach this size.")
	mode := flag.String("mode", "subscribe", "Mode: 'subscribe', 'ssubscribe', 'publish', or 'spublish'.")
	username := flag.String("user", "", "Used to send ACL style 'AUTH username pass'. Needs -a.")
	subscribers_placement := flag.String("subscribers-placement-per-channel", "dense", "(dense,sparse) dense - Place all subscribers to channel in a specific shard. sparse- spread the subscribers across as many shards possible, in a round-robin manner.")
	channel_minimum := flag.Int("channel-minimum", 1, "channel ID minimum value ( each channel has a dedicated thread ).")
	channel_maximum := flag.Int("channel-maximum", 100, "channel ID maximum value ( each channel has a dedicated thread ).")
	subscribers_per_channel := flag.Int("subscribers-per-channel", 1, "number of subscribers per channel.")
	clients := flag.Int("clients", 50, "Number of parallel connections.")
	min_channels_per_subscriber := flag.Int("min-number-channels-per-subscriber", 1, "min number of channels to subscribe to, per connection.")
	max_channels_per_subscriber := flag.Int("max-number-channels-per-subscriber", 1, "max number of channels to subscribe to, per connection.")
	min_reconnect_interval := flag.Int("min-reconnect-interval", 0, "min subscriber socket reconnect interval in milliseconds; 0 disables scheduled reconnects.")
	max_reconnect_interval := flag.Int("max-reconnect-interval", 0, "max subscriber socket reconnect interval in milliseconds; 0 disables scheduled reconnects.")
	messages_per_channel_subscriber := flag.Int64("messages", 0, "Number of total messages per subscriber per channel. Mutually exclusive with --test-time.")
	json_out_file := flag.String("json-out-file", "", "Name of json output file, if not set, will not print to json.")
	client_update_tick := flag.Int("client-update-tick", 1, "client update tick in seconds.")
	test_time := flag.Int("test-time", 0, "Number of seconds to run the test, after receiving the first message. Mutually exclusive with --messages.")
	randSeed := flag.Int64("rand-seed", 12345, "Random deterministic seed.")
	subscribe_prefix := flag.String("subscriber-prefix", "channel-", "prefix for subscribing to channel, used in conjunction with channel-minimum and channel-maximum.")
	client_output_buffer_limit_pubsub := flag.String("client-output-buffer-limit-pubsub", "", "Specify client output buffer limits for clients subscribed to at least one pubsub channel or pattern. If the value specified is different that the one present on the DB, this setting will apply.")
	distributeSubscribers := flag.Bool("oss-cluster-api-distribute-subscribers", false, "read cluster slots and distribute subscribers among them (Redis OSS Cluster mode).")
	printMessages := flag.Bool("print-messages", false, "print messages.")
	verbose := flag.Bool("verbose", false, "verbose print.")
	measureRTT := flag.Bool("measure-rtt-latency", false, "Enable RTT latency measurement. Publisher sends timestamp in message, subscriber measures round-trip time.")
	version := flag.Bool("version", false, "print version and exit.")
	timeout := flag.Duration("redis-timeout", time.Second*30, "determines the timeout to pass to redis connection setup. It adjust the connection, read, and write timeouts.")
	poolSizePtr := flag.Int(redisPoolSize, redisPoolSizeDefault, "Maximum number of socket connections per node.")
	resp := flag.Int("resp", 2, "redis command response protocol (2 - RESP 2, 3 - RESP 3)")
	tlsEnabled := flag.Bool(redisTLS, false, "Enable TLS when connecting to Redis.")
	tlsCA := flag.String(redisTLSCA, "", "CA cert file to verify the Redis server certificate, used in conjunction with --tls.")
	tlsCert := flag.String(redisTLSCert, "", "Client cert file for mutual TLS, used in conjunction with --tls and --tls_key.")
	tlsKey := flag.String(redisTLSKey, "", "Client key file for mutual TLS, used in conjunction with --tls and --tls_cert.")
	tlsInsecureSkipVerify := flag.Bool(redisTLSInsecureSkipVerify, false, "Skip TLS certificate verification (insecure), used in conjunction with --tls.")
	tlsGroups := flag.String("tls-groups", "", "Comma-separated TLS named groups: X25519, X25519MLKEM768; requires --tls.")
	tlsVersion := flag.String("tls-version", "", "Exact TLS version: TLSv1.3 or TLSv1.2; groups/suite require TLSv1.3. Empty preserves ordinary TLS defaults.")
	tlsSuite := flag.String("tls-ciphersuites", "", "Expected negotiated TLS 1.3 suite; checked after handshake (Go cannot configure TLS 1.3 suites).")
	tlsPercentiles := flag.String("tls-percentiles", "", "Comma-separated handshake latency percentiles; sample-aware reporting, requires --tls.")
	flag.Parse()

	git_sha := toolGitSHA1()
	git_dirty_str := ""
	if toolGitDirty() {
		git_dirty_str = "-dirty"
	}
	if *version {
		fmt.Fprintf(os.Stdout, "pubsub-sub-bench (git_sha1:%s%s)\n", git_sha, git_dirty_str)
		return nil
	}

	if *test_time != 0 && *messages_per_channel_subscriber != 0 {
		return fmt.Errorf("--messages and --test-time are mutually exclusive (please specify one or the other)")
	}
	log.Println(fmt.Sprintf("pubsub-sub-bench (git_sha1:%s%s)", git_sha, git_dirty_str))
	log.Println(fmt.Sprintf("using random seed:%d", *randSeed))
	rng := rand.New(rand.NewSource(*randSeed))
	if *measureRTT {
		log.Println("RTT measurement enabled.")
	} else {
		log.Println("RTT measurement disabled.")
	}
	if *verbose {
		log.Println("verbose mode enabled.")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	nodeCount := 0
	var nodesAddresses []string
	var nodeClients []*redis.Client
	poolSize := *poolSizePtr
	var clusterClient *redis.ClusterClient
	var standaloneClient *redis.Client

	tlsConfig, err := buildTLSConfig(*tlsEnabled, *tlsCA, *tlsCert, *tlsKey, *tlsInsecureSkipVerify)
	if err != nil {
		return err
	}
	if *tlsEnabled {
		log.Println("TLS enabled.")
	} else if *tlsCA != "" || *tlsCert != "" || *tlsKey != "" || *tlsInsecureSkipVerify || *tlsGroups != "" || *tlsVersion != "" || *tlsSuite != "" || *tlsPercentiles != "" {
		return fmt.Errorf("TLS options were set but -tls was not; refusing to silently fall back to a plaintext connection. Pass -tls to actually enable TLS")
	}

	if *tlsInsecureSkipVerify && (*tlsGroups != "" || *tlsSuite != "") {
		return fmt.Errorf("named-group/suite benchmarks require verified TLS; remove --tls_insecure_skip_verify")
	}
	var recorder *tlsbench.Recorder
	if tlsConfig != nil {
		recorder, err = (tlsbench.Options{Groups: *tlsGroups, Version: *tlsVersion, ExpectedSuite: *tlsSuite, Percentiles: *tlsPercentiles}).Configure(tlsConfig)
		if err != nil {
			return err
		}
	}
	result := testResult{StartTime: time.Now().Unix(), Mode: *mode, ChannelMin: *channel_minimum, ChannelMax: *channel_maximum, OSSDistributedSlots: *distributeSubscribers}
	if recorder != nil {
		result.Workload = map[string]any{
			"clients": *clients, "requested_pool_size": *poolSizePtr,
			"payload_bytes": *dataSize, "rps": *rps, "rps_burst": *rpsburst,
			"min_channels": *min_channels_per_subscriber, "max_channels": *max_channels_per_subscriber,
			"min_reconnect_ms": *min_reconnect_interval, "max_reconnect_ms": *max_reconnect_interval,
			"seed": *randSeed, "resp": *resp, "measure_rtt": *measureRTT,
			"toolchain": runtime.Version(), "architecture": runtime.GOARCH, "os": runtime.GOOS,
			"client": "go-redis/" + redis.Version(), "git_sha": git_sha, "git_dirty": toolGitDirty(),
			"subscriber_prefix": *subscribe_prefix, "test_time_seconds": *test_time,
			"redis_timeout": timeout.String(), "certificate_verification": !*tlsInsecureSkipVerify,
			"session_policy": "no client session cache",
		}
		result.ServerInfo = make(map[string]string)
	}
	defer func() {
		if runErr != nil {
			result.Error = runErr.Error()
			var redisErr redis.Error
			if errors.As(runErr, &redisErr) {
				result.RedisError = true
			}
		}
		if recorder != nil {
			recorder.Print(os.Stdout)
			fmt.Fprintf(os.Stdout, "Terminal Redis response error: %t\n", result.RedisError)
			result.TLS = recorder.Snapshot()
		}
		if *json_out_file != "" {
			data, err := json.MarshalIndent(result, "", " ")
			if err == nil {
				err = ioutil.WriteFile(*json_out_file, data, 0644)
			}
			if err != nil {
				runErr = errors.Join(runErr, err)
			}
		}
	}()
	wg := sync.WaitGroup{}
	workerErrors := make(chan error, 1)
	reportWorkerError := func(err error) {
		if err != nil {
			select {
			case workerErrors <- err:
			default:
			}
			cancel()
		}
	}
	defer func() {
		cancel()
		wg.Wait()
		select {
		case err := <-workerErrors:
			runErr = errors.Join(runErr, err)
		default:
		}
		if clusterClient != nil {
			_ = clusterClient.Close()
		}
		if standaloneClient != nil {
			_ = standaloneClient.Close()
		}
	}()
	if *client_update_tick <= 0 || *clients <= 0 || *channel_maximum < *channel_minimum || *min_channels_per_subscriber <= 0 || *max_channels_per_subscriber < *min_channels_per_subscriber || *min_reconnect_interval < 0 || *max_reconnect_interval < *min_reconnect_interval || *rps < 0 || *rpsburst < 0 || *dataSize < 0 {
		return fmt.Errorf("invalid workload bounds, clients, rate, size, or update interval")
	}
	if *subscribers_placement != "dense" {
		return fmt.Errorf("only dense subscriber placement is implemented")
	}
	switch *mode {
	case "publish", "spublish", "subscribe", "ssubscribe":
	default:
		return fmt.Errorf("invalid mode %q", *mode)
	}
	dialer := measuredTLSDialer(tlsConfig, recorder, *timeout)

	standaloneOptions := redis.Options{Protocol: *resp,
		Addr:         net.JoinHostPort(*host, *port),
		Username:     *username,
		Password:     *password,
		DialTimeout:  *timeout,
		ReadTimeout:  *timeout,
		WriteTimeout: *timeout,
		PoolSize:     poolSize,
		TLSConfig:    tlsConfig,
		Dialer:       dialer,
	}
	clusterOptions := redis.ClusterOptions{Protocol: *resp,
		Addrs:        []string{net.JoinHostPort(*host, *port)},
		Username:     *username,
		Password:     *password,
		DialTimeout:  *timeout,
		ReadTimeout:  *timeout,
		WriteTimeout: *timeout,
		PoolSize:     poolSize,
		TLSConfig:    tlsConfig,
		Dialer:       dialer,
	}

	if *distributeSubscribers {
		clusterClient = redis.NewClusterClient(&clusterOptions)
		// ReloadState reloads cluster state. It calls ClusterSlots func
		// to get cluster slots information.
		log.Println("Reloading cluster state.")
		clusterClient.ReloadState(ctx)
		err := clusterClient.Ping(ctx).Err()
		if err != nil {
			return err
		}
		nodeCount, nodeClients, nodesAddresses, err = updateSecondarySlicesCluster(clusterClient, ctx)
		if err != nil {
			return err
		}
	} else {
		nodeCount = 1
		nodesAddresses = append(nodesAddresses, net.JoinHostPort(*host, *port))
		standaloneClient = redis.NewClient(&standaloneOptions)
		err := standaloneClient.Ping(ctx).Err()
		if err != nil {
			return err
		}
		nodeClients = append(nodeClients, standaloneClient)
	}
	//
	if strings.Compare(*client_output_buffer_limit_pubsub, "") != 0 {
		log.Println("client-output-buffer-limit-pubsub is not being enforced currently.")
	}

	totalMessages = 0
	total_channels := *channel_maximum - *channel_minimum + 1
	total_subscriptions := total_channels * *subscribers_per_channel
	total_messages := int64(total_subscriptions) * *messages_per_channel_subscriber
	subscriptions_per_node := total_subscriptions / nodeCount

	log.Println(fmt.Sprintf("Will use a subscriber prefix of: %s<channel id>", *subscribe_prefix))
	log.Println(fmt.Sprintf("total_channels: %d", total_channels))
	if *test_time != 0 {
		log.Println(fmt.Sprintf("Will stop benchmark after test_time: %d", *test_time))
	}

	if *poolSizePtr == 0 {
		poolSize = subscriptions_per_node
		log.Println(fmt.Sprintf("Setting per Node pool size of %d given you haven't specified a value and we have %d Subscriptions per node. You can control this option via --%s=<value>", poolSize, subscriptions_per_node, redisPoolSize))
		clusterOptions.PoolSize = poolSize
		if *distributeSubscribers {
			log.Println("Reloading cluster state given we've changed pool size.")
			_ = clusterClient.Close()
			clusterClient = redis.NewClusterClient(&clusterOptions)
			// ReloadState reloads cluster state. It calls ClusterSlots func
			// to get cluster slots information.
			clusterClient.ReloadState(ctx)
			err := clusterClient.Ping(ctx).Err()
			if err != nil {
				return err
			}
			nodeCount, nodeClients, nodesAddresses, err = updateSecondarySlicesCluster(clusterClient, ctx)
			if err != nil {
				return err
			}
		}

	}

	log.Println(fmt.Sprintf("Detailing final setup used for benchmark."))
	log.Println(fmt.Sprintf("\tTotal nodes: %d", nodeCount))
	for i, nodeAddress := range nodesAddresses {
		log.Println(fmt.Sprintf("\tnode #%d: Address: %s", i, nodeAddress))
		log.Println(fmt.Sprintf("\t\tClient struct: %v", nodeClients[i]))
	}
	if recorder != nil {
		effectivePools := make(map[string]int)
		for _, client := range nodeClients {
			effectivePools[client.Options().Addr] = client.Options().PoolSize
			info, err := client.Info(ctx, "server").Result()
			if err != nil {
				info = "unavailable: " + err.Error()
			}
			result.ServerInfo[client.Options().Addr] = info
		}
		result.Workload["effective_pool_size_by_node"] = effectivePools
	}

	if *cpuprofile != "" {
		f, err := os.Create(*cpuprofile)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := pprof.StartCPUProfile(f); err != nil {
			return err
		}
		defer pprof.StopCPUProfile()
	}
	rttLatencyChannel := make(chan int64, 100000) // Channel for RTT measurements. buffer of 100K messages to process
	totalCreatedClients := 0
	if strings.Contains(*mode, "publish") {
		var requestRate = Inf
		var requestBurst = int(*rps)
		useRateLimiter := false
		if *rps != 0 {
			requestRate = rate.Limit(*rps)
			log.Println(fmt.Sprintf("running publisher mode with rate-limit enabled. Max published %d messages/sec.\n", *rps))
			useRateLimiter = true
			if *rpsburst != 0 {
				requestBurst = int(*rpsburst)
			}
		} else {
			log.Println(fmt.Sprintf("running publisher mode with maximum rate enabled."))
		}

		var rateLimiter = rate.NewLimiter(requestRate, requestBurst)
		// Only run publishers
		for client_id := 1; client_id <= *clients; client_id++ {
			channels := []string{}
			n_channels_this_pub := 0
			if *max_channels_per_subscriber == *min_channels_per_subscriber {
				n_channels_this_pub = *max_channels_per_subscriber
			} else {
				n_channels_this_pub = rng.Intn(*max_channels_per_subscriber-*min_channels_per_subscriber) + *min_channels_per_subscriber
			}
			for i := 0; i < n_channels_this_pub; i++ {
				new_channel_id := rng.Intn(*channel_maximum-*channel_minimum+1) + *channel_minimum
				new_channel := fmt.Sprintf("%s%d", *subscribe_prefix, new_channel_id)
				channels = append(channels, new_channel)
			}

			publisherName := fmt.Sprintf("publisher#%d", client_id)
			var client *redis.Client
			var err error

			if strings.Compare(*mode, "spublish") == 0 && *distributeSubscribers {
				firstChannel := channels[0]
				client, err = clusterClient.MasterForKey(ctx, firstChannel)
				if err != nil {
					return err
				}
			} else {
				nodePos := client_id % nodeCount
				client = nodeClients[nodePos]
				err = client.Ping(ctx).Err()
				if err != nil {
					return err
				}
			}

			if *verbose {
				log.Printf("publisher %d targeting channels %v", client_id, channels)
			}

			wg.Add(1)
			go func() {
				defer wg.Done()
				reportWorkerError(publisherRoutine(publisherName, channels, *mode, *measureRTT, *verbose, *dataSize, ctx, client, useRateLimiter, rateLimiter))
			}()
			atomic.AddInt64(&totalPublishers, 1)
			atomic.AddUint64(&totalConnects, 1)
		}

	} else if strings.Contains(*mode, "subscribe") {
		// Only run subscribers
		if strings.Compare(*subscribers_placement, "dense") == 0 {
			for client_id := 1; client_id <= *clients; client_id++ {
				channels := []string{}
				n_channels_this_conn := 0
				if *max_channels_per_subscriber == *min_channels_per_subscriber {
					n_channels_this_conn = *max_channels_per_subscriber
				} else {
					n_channels_this_conn = rng.Intn(*max_channels_per_subscriber-*min_channels_per_subscriber) + *min_channels_per_subscriber
				}
				for channel_this_conn := 1; channel_this_conn <= n_channels_this_conn; channel_this_conn++ {
					new_channel_id := rng.Intn(*channel_maximum-*channel_minimum+1) + *channel_minimum
					new_channel := fmt.Sprintf("%s%d", *subscribe_prefix, new_channel_id)
					channels = append(channels, new_channel)
				}
				totalCreatedClients++
				subscriberName := fmt.Sprintf("subscriber#%d", client_id)
				var client *redis.Client
				var err error = nil

				if strings.Compare(*mode, "ssubscribe") == 0 && *distributeSubscribers == true {
					firstChannel := channels[0]
					client, err = clusterClient.MasterForKey(ctx, firstChannel)
					if err != nil {
						return err
					}
				} else {
					nodes_pos := client_id % nodeCount
					addr := nodesAddresses[nodes_pos]
					client = nodeClients[nodes_pos]
					if *verbose {
						log.Printf("client %d is a STANDALONE client connected to node %d (address %s). Subscriber name %s", totalCreatedClients, nodes_pos, addr, subscriberName)
					}
					err = client.Ping(ctx).Err()
					if err != nil {
						return err
					}
				}

				connectionReconnectInterval := 0
				if *max_reconnect_interval == *min_reconnect_interval {
					connectionReconnectInterval = *max_reconnect_interval
				} else {
					connectionReconnectInterval = rng.Intn(*max_reconnect_interval-*min_reconnect_interval) + *min_reconnect_interval
				}

				if connectionReconnectInterval > 0 {
					log.Printf("Using reconnection interval of %d milliseconds for subscriber: %s", connectionReconnectInterval, subscriberName)
				}
				if *verbose {
					log.Printf("subscriber: %s. Total channels %d: %v", subscriberName, len(channels), channels)
				}
				if totalCreatedClients%100 == 0 {
					log.Printf("Created %d clients so far.", totalCreatedClients)
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					reportWorkerError(subscriberRoutine(subscriberName, *mode, channels, *printMessages, connectionReconnectInterval, *measureRTT, rttLatencyChannel, ctx, client))
				}()
			}
		}
	} else {
		return fmt.Errorf("invalid mode %q", *mode)
	}

	w := new(tabwriter.Writer)
	tick := time.NewTicker(time.Duration(*client_update_tick) * time.Second)
	defer tick.Stop()
	_, start_time, duration, messageCount, messageRateTs, rttValues := updateCLI(tick, ctx.Done(), total_messages, w, *test_time, *measureRTT, *mode, rttLatencyChannel, *verbose)
	cancel()
	wg.Wait()
	select {
	case runErr = <-workerErrors:
	default:
	}

	messageRate := float64(messageCount) / float64(duration.Seconds())

	fmt.Fprintf(w, "#################################################\n")
	fmt.Fprintf(w, "Mode: %s\n", *mode)
	fmt.Fprintf(w, "Total Duration: %f Seconds\n", duration.Seconds())
	fmt.Fprintf(w, "Message Rate: %f msg/sec\n", messageRate)
	if *measureRTT && (*mode != "publish" && *mode != "spublish") {
		hist := hdrhistogram.New(1, 10_000_000, 3) // 1us to 10s, 3 sig digits
		for _, rtt := range rttValues {
			_ = hist.RecordValue(rtt)
		}
		avg := hist.Mean()
		p50 := hist.ValueAtQuantile(50.0)
		p95 := hist.ValueAtQuantile(95.0)
		p99 := hist.ValueAtQuantile(99.0)
		p999 := hist.ValueAtQuantile(99.9)
		fmt.Fprintf(w, "Avg RTT       %.3f ms\n", avg/1000.0)
		fmt.Fprintf(w, "P50 RTT       %.3f ms\n", float64(p50)/1000.0)
		fmt.Fprintf(w, "P95 RTT       %.3f ms\n", float64(p95)/1000.0)
		fmt.Fprintf(w, "P99 RTT       %.3f ms\n", float64(p99)/1000.0)
		fmt.Fprintf(w, "P999 RTT       %.3f ms\n", float64(p999)/1000.0)
	} else {
	}
	fmt.Fprintf(w, "#################################################\n")
	fmt.Fprint(w, "\r\n")
	w.Flush()

	result.StartTime = start_time.Unix()
	result.Duration = duration.Seconds()
	result.Mode = *mode
	result.MessageRate = messageRate
	result.TotalMessages = messageCount
	result.TotalSubscriptions = total_subscriptions
	result.ChannelMin = *channel_minimum
	result.ChannelMax = *channel_maximum
	result.SubscribersPerChannel = *subscribers_per_channel
	result.MessagesPerChannel = *messages_per_channel_subscriber
	result.MessageRateTs = messageRateTs
	result.OSSDistributedSlots = *distributeSubscribers
	result.Addresses = nodesAddresses
	return runErr
}

func updateSecondarySlicesCluster(clusterClient *redis.ClusterClient, ctx context.Context) (int, []*redis.Client, []string, error) {
	var nodeCount = 0
	var nodesAddresses []string
	var nodeClients []*redis.Client
	log.Println("Getting cluster slots info.")
	slots, err := clusterClient.ClusterSlots(ctx).Result()
	if err != nil {
		return 0, nil, nil, err
	}

	log.Println(fmt.Sprintf("Detailing cluster slots info. Total slot groups: %d", len(slots)))
	for _, slotInfo := range slots {
		log.Println(fmt.Sprintf("\tSlot range start %d end %d. Nodes: %v", slotInfo.Start, slotInfo.End, slotInfo.Nodes))
	}
	log.Println(fmt.Sprintf("Detailing cluster node info"))
	fn := func(ctx context.Context, client *redis.Client) (err error) {
		clusterSlicesMu.Lock()
		nodeClients = append(nodeClients, client)
		finalAddr := client.Options().Addr
		log.Println(fmt.Sprintf("Cluster node pos #%d. Address: %s.", len(nodeClients), finalAddr))
		nodesAddresses = append(nodesAddresses, finalAddr)
		clusterSlicesMu.Unlock()
		return
	}
	if err := clusterClient.ForEachMaster(ctx, fn); err != nil {
		return 0, nil, nil, err
	}
	nodeCount = len(nodesAddresses)
	if nodeCount == 0 {
		return 0, nil, nil, fmt.Errorf("cluster has no masters")
	}
	return nodeCount, nodeClients, nodesAddresses, nil
}
func updateCLI(
	tick *time.Ticker,
	c <-chan struct{},
	message_limit int64,
	w *tabwriter.Writer,
	test_time int,
	measureRTT bool,
	mode string,
	rttLatencyChannel chan int64,
	verbose bool,
) (bool, time.Time, time.Duration, uint64, []float64, []int64) {

	start := time.Now()
	prevTime := time.Now()
	prevMessageCount := uint64(0)
	prevConnectCount := uint64(0)
	messageRateTs := []float64{}
	tickRttValues := []int64{}
	rttValues := []int64{}

	w.Init(os.Stdout, 25, 0, 1, ' ', tabwriter.AlignRight)

	// Header
	if measureRTT {
		fmt.Fprint(w, "Test Time\tTotal Messages\t Message Rate \tLogical Connect Rate \t")

		if strings.Contains(mode, "subscribe") {
			fmt.Fprint(w, "Active subscriptions\t")
		} else {
			fmt.Fprint(w, "Active publishers\t")
		}
		fmt.Fprint(w, "Avg RTT (ms)\t\n")
	} else {
		fmt.Fprint(w, "Test Time\tTotal Messages\t Message Rate \tLogical Connect Rate \t")
		if strings.Contains(mode, "subscribe") {
			fmt.Fprint(w, "Active subscriptions\t\n")
		} else {
			fmt.Fprint(w, "Active publishers\t\n")
		}
	}
	w.Flush()

	// Main loop
	for {
		select {
		case rtt := <-rttLatencyChannel:
			rttValues = append(rttValues, rtt)
			tickRttValues = append(tickRttValues, rtt)

		case <-tick.C:
			messageCount := atomic.LoadUint64(&totalMessages)
			connectCount := atomic.LoadUint64(&totalConnects)
			now := time.Now()
			took := now.Sub(prevTime)
			messageRate := float64(messageCount-prevMessageCount) / float64(took.Seconds())
			connectRate := float64(connectCount-prevConnectCount) / float64(took.Seconds())

			// Reset start time when first message arrives (for display purposes)
			if prevMessageCount == 0 && messageCount != 0 {
				fmt.Printf("[DEBUG] Resetting timer given total messages are now > %d\n", messageCount)
				start = time.Now()
			}
			if messageCount != 0 {
				messageRateTs = append(messageRateTs, messageRate)
			}
			prevMessageCount = messageCount
			prevConnectCount = connectCount
			prevTime = now
			// Check test-time condition BEFORE potentially resetting start time
			if test_time > 0 && messageCount != 0 {
				elapsed := time.Since(start)
				testDuration := time.Duration(test_time * int(time.Second))
				if verbose {
					fmt.Printf("[DEBUG] test_time=%d, elapsed=%.2fs, testDuration=%.2fs, messageCount=%d\n",
						test_time, elapsed.Seconds(), testDuration.Seconds(), messageCount)
				}
				if elapsed >= testDuration {
					if verbose {
						fmt.Printf("[DEBUG] Test time reached! Stopping after %.2f seconds\n", elapsed.Seconds())
					}
					return true, start, time.Since(start), messageCount, messageRateTs, rttValues
				}
			}

			// Metrics line
			fmt.Fprintf(w, "%.0f\t%d\t%.2f\t%.2f\t", time.Since(start).Seconds(), messageCount, messageRate, connectRate)

			if strings.Contains(mode, "subscribe") {
				fmt.Fprintf(w, "%d\t", atomic.LoadInt64(&totalSubscribedChannels))
			} else {
				fmt.Fprintf(w, "%d\t", atomic.LoadInt64(&totalPublishers))
			}

			if measureRTT {
				var avgRTTms float64
				if len(tickRttValues) > 0 {
					var total int64
					for _, v := range tickRttValues {
						total += v
					}
					avgRTTms = float64(total) / float64(len(tickRttValues)) / 1000.0
					tickRttValues = tickRttValues[:0]
					fmt.Fprintf(w, "%.3f\t", avgRTTms)
				} else {
					fmt.Fprintf(w, "--\t")
				}
			}

			fmt.Fprint(w, "\r\n")
			w.Flush()

			if message_limit > 0 && messageCount >= uint64(message_limit) {
				return true, start, time.Since(start), messageCount, messageRateTs, rttValues
			}

		case <-c:
			fmt.Println("shutting down")
			return true, start, time.Since(start), atomic.LoadUint64(&totalMessages), messageRateTs, rttValues
		}
	}
}
