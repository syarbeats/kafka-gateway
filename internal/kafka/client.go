package kafka

import (
	"fmt"
	"regexp"
	"slices"
	"sync"
	"time"

	"kafka-gateway/internal/config"
	"kafka-gateway/internal/tlsconfig"

	"github.com/IBM/sarama"
	"github.com/xdg-go/scram"
	"go.uber.org/zap"
)

const (
	minReconnectDelay = 1 * time.Second
	maxReconnectDelay = 30 * time.Second
	pingTimeout       = 3 * time.Second
)

// Service is the set of Kafka operations that the gateway exposes.
type Service interface {
	Ping() error
	PublishMessage(topic string, key, value []byte) error
	ListTopics() ([]string, error)
	GetTopicPartitions(topic string) ([]int32, error)
	CreateTopic(topic string, numPartitions, replicationFactor int32) error
}

// connection is one established session with the cluster.
type connection struct {
	producer sarama.SyncProducer
	admin    sarama.ClusterAdmin
}

// Client talks to Kafka. It connects in the background and keeps trying, so the
// gateway can start before Kafka does; until then calls fail with ErrUnavailable.
type Client struct {
	brokers []string
	config  *sarama.Config
	logger  *zap.Logger

	mu   sync.RWMutex
	conn *connection

	pingMu sync.Mutex
	ping   *pingCall

	stop    chan struct{}
	stopped chan struct{}
	once    sync.Once
}

// NewClient validates the settings and starts connecting. It returns an error
// only for settings that can never work.
func NewClient(cfg config.KafkaConfig, logger *zap.Logger) (*Client, error) {
	saramaConfig, err := newSaramaConfig(cfg)
	if err != nil {
		return nil, err
	}

	c := &Client{
		brokers: cfg.Brokers,
		config:  saramaConfig,
		logger:  logger,
		stop:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
	go c.connect()
	return c, nil
}

func newSaramaConfig(cfg config.KafkaConfig) (*sarama.Config, error) {
	c := sarama.NewConfig()
	c.ClientID = "kafka-gateway"

	// Producer configs
	c.Producer.RequiredAcks = sarama.WaitForAll
	c.Producer.Retry.Max = 5
	c.Producer.Return.Successes = true

	// Connection configs
	c.Net.DialTimeout = 10 * time.Second
	c.Net.ReadTimeout = 10 * time.Second
	c.Net.WriteTimeout = 10 * time.Second
	c.Metadata.Retry.Max = 3
	c.Metadata.Retry.Backoff = 1 * time.Second

	if cfg.UsesTLS() {
		tlsConfig, err := tlsconfig.Client(cfg.TLS.CACert, cfg.TLS.ClientCert, cfg.TLS.ClientKey)
		if err != nil {
			return nil, fmt.Errorf("failed to create Kafka TLS config: %w", err)
		}
		c.Net.TLS.Enable = true
		c.Net.TLS.Config = tlsConfig
	}

	if cfg.UsesSASL() {
		c.Net.SASL.Enable = true
		c.Net.SASL.User = cfg.SASLUsername
		c.Net.SASL.Password = cfg.SASLPassword
		c.Net.SASL.Mechanism = sarama.SASLMechanism(cfg.SASLMechanism)
		switch c.Net.SASL.Mechanism {
		case sarama.SASLTypeSCRAMSHA256:
			c.Net.SASL.SCRAMClientGeneratorFunc = newSCRAMClient(scram.SHA256)
		case sarama.SASLTypeSCRAMSHA512:
			c.Net.SASL.SCRAMClientGeneratorFunc = newSCRAMClient(scram.SHA512)
		}
	}

	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("invalid Kafka client settings: %w", err)
	}
	return c, nil
}

func (c *Client) connect() {
	defer close(c.stopped)

	for delay := minReconnectDelay; ; delay = min(delay*2, maxReconnectDelay) {
		conn, err := dial(c.brokers, c.config)
		if err == nil {
			c.mu.Lock()
			c.conn = conn
			c.mu.Unlock()
			c.logger.Info("Connected to Kafka", zap.Strings("brokers", c.brokers))
			return
		}
		c.logger.Warn("Failed to connect to Kafka, will retry", zap.Error(err), zap.Duration("retry_in", delay))

		select {
		case <-c.stop:
			return
		case <-time.After(delay):
		}
	}
}

func dial(brokers []string, cfg *sarama.Config) (*connection, error) {
	client, err := sarama.NewClient(brokers, cfg)
	if err != nil {
		return nil, fmt.Errorf("failed to create client: %w", err)
	}
	admin, err := sarama.NewClusterAdminFromClient(client)
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("failed to create admin client: %w", err)
	}
	producer, err := sarama.NewSyncProducerFromClient(client)
	if err != nil {
		admin.Close() // also closes client
		return nil, fmt.Errorf("failed to create producer: %w", err)
	}
	return &connection{producer: producer, admin: admin}, nil
}

// connected returns the current connection. Sarama clients are safe for
// concurrent use and reconnect to brokers by themselves once established.
func (c *Client) connected() (*connection, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.conn == nil {
		return nil, fmt.Errorf("%w: not connected yet", ErrUnavailable)
	}
	return c.conn, nil
}

// Close stops connecting and releases the connection. It flushes the producer
// first, and closes the admin client even if that fails.
func (c *Client) Close() error {
	c.once.Do(func() { close(c.stop) })
	<-c.stopped

	c.mu.Lock()
	conn := c.conn
	c.conn = nil
	c.mu.Unlock()
	if conn == nil {
		return nil
	}

	producerErr := conn.producer.Close()
	adminErr := conn.admin.Close()
	if producerErr != nil {
		return fmt.Errorf("failed to close producer: %w", producerErr)
	}
	if adminErr != nil {
		return fmt.Errorf("failed to close admin client: %w", adminErr)
	}
	return nil
}

// pingCall is one check of the cluster, shared by everyone who asks meanwhile.
type pingCall struct {
	done chan struct{}
	err  error
}

// Ping checks that the cluster answers requests. Sarama retries for much longer
// than a readiness probe waits, so Ping gives up on the answer after a while,
// and never runs more than one check at a time.
func (c *Client) Ping() error {
	conn, err := c.connected()
	if err != nil {
		return err
	}

	c.pingMu.Lock()
	call := c.ping
	if call == nil {
		call = &pingCall{done: make(chan struct{})}
		c.ping = call
		go func() {
			if _, _, err := conn.admin.DescribeCluster(); err != nil {
				call.err = wrap("reach cluster", err)
			}
			c.pingMu.Lock()
			c.ping = nil
			c.pingMu.Unlock()
			close(call.done)
		}()
	}
	c.pingMu.Unlock()

	select {
	case <-call.done:
		return call.err
	case <-time.After(pingTimeout):
		return fmt.Errorf("%w: no answer within %s", ErrUnavailable, pingTimeout)
	}
}

func (c *Client) PublishMessage(topic string, key []byte, value []byte) error {
	if err := validateTopic(topic); err != nil {
		return err
	}
	conn, err := c.connected()
	if err != nil {
		return err
	}

	msg := &sarama.ProducerMessage{
		Topic: topic,
		Value: sarama.ByteEncoder(value),
	}
	if key != nil {
		msg.Key = sarama.ByteEncoder(key)
	}

	partition, offset, err := conn.producer.SendMessage(msg)
	if err != nil {
		return wrap("publish message", err)
	}

	c.logger.Debug("Message published",
		zap.String("topic", topic), zap.Int32("partition", partition), zap.Int64("offset", offset))
	return nil
}

// ListTopics returns the topic names in alphabetical order.
func (c *Client) ListTopics() ([]string, error) {
	conn, err := c.connected()
	if err != nil {
		return nil, err
	}

	topics, err := conn.admin.ListTopics()
	if err != nil {
		return nil, wrap("list topics", err)
	}

	topicList := make([]string, 0, len(topics))
	for topic := range topics {
		topicList = append(topicList, topic)
	}
	slices.Sort(topicList)
	return topicList, nil
}

// GetTopicPartitions returns the partition ids of a topic in ascending order.
func (c *Client) GetTopicPartitions(topic string) ([]int32, error) {
	if err := validateTopic(topic); err != nil {
		return nil, err
	}
	conn, err := c.connected()
	if err != nil {
		return nil, err
	}

	metadata, err := conn.admin.DescribeTopics([]string{topic})
	if err != nil {
		return nil, wrap("get topic metadata", err)
	}
	if len(metadata) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrTopicNotFound, topic)
	}
	// A per-topic failure, such as an unknown topic, is reported here and not
	// as an error of the call.
	if metadata[0].Err != sarama.ErrNoError {
		return nil, wrap("get topic metadata", metadata[0].Err)
	}

	partitions := make([]int32, len(metadata[0].Partitions))
	for i, partition := range metadata[0].Partitions {
		partitions[i] = partition.ID
	}
	slices.Sort(partitions)
	return partitions, nil
}

func (c *Client) CreateTopic(topic string, numPartitions, replicationFactor int32) error {
	if err := validateTopic(topic); err != nil {
		return err
	}
	if numPartitions < 1 {
		return fmt.Errorf("%w: number of partitions must be at least 1", ErrInvalidArgument)
	}
	// Kafka stores the replication factor as an int16.
	if replicationFactor < 1 || replicationFactor > 1<<15-1 {
		return fmt.Errorf("%w: replication factor must be between 1 and 32767", ErrInvalidArgument)
	}
	conn, err := c.connected()
	if err != nil {
		return err
	}

	err = conn.admin.CreateTopic(topic, &sarama.TopicDetail{
		NumPartitions:     numPartitions,
		ReplicationFactor: int16(replicationFactor),
	}, false)
	if err != nil {
		return wrap("create topic", err)
	}
	return nil
}

var topicPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,249}$`)

// validateTopic applies Kafka's own naming rules.
func validateTopic(topic string) error {
	if !topicPattern.MatchString(topic) || topic == "." || topic == ".." {
		return fmt.Errorf("%w: topic must be 1 to 249 letters, digits, dots, underscores or hyphens", ErrInvalidArgument)
	}
	return nil
}
