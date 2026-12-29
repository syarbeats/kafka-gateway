package kafka

import (
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"kafka-gateway/internal/config"

	"github.com/twmb/franz-go/pkg/kfake"
	"go.uber.org/zap"
)

func newCluster(t *testing.T, opts ...kfake.Opt) []string {
	t.Helper()
	cluster, err := kfake.NewCluster(append(opts, kfake.NumBrokers(1), kfake.SeedTopics(3, "seeded"))...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cluster.Close)
	return cluster.ListenAddrs()
}

func newTestClient(t *testing.T, cfg config.KafkaConfig) *Client {
	t.Helper()
	client, err := NewClient(cfg, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func waitConnected(t *testing.T, client *Client, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		err := client.Ping()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("not connected: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestOperations(t *testing.T) {
	client := newTestClient(t, config.KafkaConfig{Brokers: newCluster(t), SecurityProtocol: "PLAINTEXT"})
	waitConnected(t, client, 10*time.Second)

	if err := client.CreateTopic("created", 2, 1); err != nil {
		t.Fatal(err)
	}
	if err := client.CreateTopic("created", 2, 1); !errors.Is(err, ErrTopicExists) {
		t.Errorf("creating a topic twice: got %v, want ErrTopicExists", err)
	}

	topics, err := client.ListTopics()
	if err != nil || !slices.Equal(topics, []string{"created", "seeded"}) {
		t.Errorf("ListTopics = %v, %v", topics, err)
	}

	partitions, err := client.GetTopicPartitions("seeded")
	if err != nil || !slices.Equal(partitions, []int32{0, 1, 2}) {
		t.Errorf("GetTopicPartitions = %v, %v", partitions, err)
	}
	if _, err := client.GetTopicPartitions("missing"); !errors.Is(err, ErrTopicNotFound) {
		t.Errorf("partitions of a missing topic: got %v, want ErrTopicNotFound", err)
	}

	if err := client.PublishMessage("seeded", []byte("k"), []byte("v")); err != nil {
		t.Errorf("PublishMessage: %v", err)
	}
	if err := client.PublishMessage("seeded", nil, make([]byte, 2<<20)); !errors.Is(err, ErrInvalidArgument) {
		t.Errorf("oversized message: got %v, want ErrInvalidArgument", err)
	}
}

func TestSASL(t *testing.T) {
	for _, mechanism := range []string{"PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512"} {
		t.Run(mechanism, func(t *testing.T) {
			t.Parallel()
			client := newTestClient(t, config.KafkaConfig{
				Brokers:          newCluster(t, kfake.EnableSASL(), kfake.Superuser(mechanism, "user", "pass")),
				SecurityProtocol: "SASL_PLAINTEXT",
				SASLMechanism:    mechanism,
				SASLUsername:     "user",
				SASLPassword:     "pass",
			})
			waitConnected(t, client, 10*time.Second)
		})
	}
}

func TestConnectsOnceKafkaIsUp(t *testing.T) {
	// Reserve a port, and leave it closed for now.
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := lis.Addr().(*net.TCPAddr).Port
	addr := lis.Addr().String()
	lis.Close()

	client := newTestClient(t, config.KafkaConfig{Brokers: []string{addr}, SecurityProtocol: "PLAINTEXT"})
	if _, err := client.ListTopics(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("while Kafka is down: got %v, want ErrUnavailable", err)
	}

	newCluster(t, kfake.Ports(port))
	waitConnected(t, client, 25*time.Second)
}

func TestPingAnswersQuicklyWhenKafkaStops(t *testing.T) {
	cluster, err := kfake.NewCluster(kfake.NumBrokers(1))
	if err != nil {
		t.Fatal(err)
	}
	client := newTestClient(t, config.KafkaConfig{Brokers: cluster.ListenAddrs(), SecurityProtocol: "PLAINTEXT"})
	waitConnected(t, client, 10*time.Second)
	cluster.Close()

	start := time.Now()
	if err := client.Ping(); !errors.Is(err, ErrUnavailable) {
		t.Errorf("got %v, want ErrUnavailable", err)
	}
	if elapsed := time.Since(start); elapsed > pingTimeout+time.Second {
		t.Errorf("Ping took %s", elapsed)
	}
}

func TestInvalidArguments(t *testing.T) {
	client := &Client{} // rejected before a connection is needed
	for _, topic := range []string{"", ".", "..", "a b", "a/b", strings.Repeat("x", 250)} {
		if err := client.PublishMessage(topic, nil, nil); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("topic %q: got %v, want ErrInvalidArgument", topic, err)
		}
	}
	// 65537 would wrap around to 1 as an int16.
	for _, c := range [][2]int32{{0, 1}, {1, 0}, {1, 65537}} {
		if err := client.CreateTopic("t", c[0], c[1]); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("CreateTopic%v: got %v, want ErrInvalidArgument", c, err)
		}
	}
}

func TestMissingTLSFiles(t *testing.T) {
	_, err := NewClient(config.KafkaConfig{
		Brokers:          []string{"localhost:1"},
		SecurityProtocol: "SSL",
		TLS:              config.KafkaTLSConfig{CACert: "does-not-exist.crt"},
	}, zap.NewNop())
	if err == nil || !strings.Contains(err.Error(), "does-not-exist.crt") {
		t.Errorf("got %v, want an error naming the configured file", err)
	}
}
