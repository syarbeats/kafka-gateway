package config

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/viper"
)

type Config struct {
	Server ServerConfig `mapstructure:"server"`
	Kafka  KafkaConfig  `mapstructure:"kafka"`
	Auth   AuthConfig   `mapstructure:"auth"`
}

type ServerConfig struct {
	Address     string     `mapstructure:"address"`
	GRPCAddress string     `mapstructure:"grpc_address"`
	TLS         TLSConfig  `mapstructure:"tls"`
	CORS        CORSConfig `mapstructure:"cors"`
}

type TLSConfig struct {
	Enabled    bool   `mapstructure:"enabled"`
	CACert     string `mapstructure:"ca_cert"`
	ServerCert string `mapstructure:"server_cert"`
	ServerKey  string `mapstructure:"server_key"`
}

type CORSConfig struct {
	// AllowedOrigins lists the other origins whose pages may call the API.
	AllowedOrigins []string `mapstructure:"allowed_origins"`
}

type KafkaConfig struct {
	Brokers          []string       `mapstructure:"brokers"`
	ConsumerGroup    string         `mapstructure:"consumer_group"`
	SecurityProtocol string         `mapstructure:"security_protocol"`
	SASLMechanism    string         `mapstructure:"sasl_mechanism"`
	SASLUsername     string         `mapstructure:"sasl_username"`
	SASLPassword     string         `mapstructure:"sasl_password"`
	TLS              KafkaTLSConfig `mapstructure:"tls"`
}

// UsesTLS reports whether broker connections are encrypted.
func (k KafkaConfig) UsesTLS() bool {
	return k.SecurityProtocol == "SSL" || k.SecurityProtocol == "SASL_SSL"
}

// UsesSASL reports whether the gateway logs in to the brokers.
func (k KafkaConfig) UsesSASL() bool {
	return k.SecurityProtocol == "SASL_PLAINTEXT" || k.SecurityProtocol == "SASL_SSL"
}

type KafkaTLSConfig struct {
	CACert     string `mapstructure:"ca_cert"`
	ClientCert string `mapstructure:"client_cert"`
	ClientKey  string `mapstructure:"client_key"`
}

type AuthConfig struct {
	Enabled bool   `mapstructure:"enabled"`
	Secret  string `mapstructure:"secret"`
}

// Load reads config.yaml from the working directory or ./config. Every key can
// be overridden by an environment variable: kafka.sasl_password becomes
// KAFKA_GATEWAY_KAFKA_SASL_PASSWORD.
func Load() (*Config, error) {
	return load(".", "./config")
}

func load(paths ...string) (*Config, error) {
	v := viper.New()
	v.SetConfigName("config")
	v.SetConfigType("yaml")
	for _, path := range paths {
		v.AddConfigPath(path)
	}

	// Viper only applies environment overrides to keys it knows about, so every
	// key needs a default, even an empty one.
	v.SetDefault("server.address", ":8080")
	v.SetDefault("server.grpc_address", ":9090")
	v.SetDefault("server.tls.enabled", true)
	v.SetDefault("server.tls.ca_cert", "certs/ca/ca.crt")
	v.SetDefault("server.tls.server_cert", "certs/server/server.crt")
	v.SetDefault("server.tls.server_key", "certs/server/server.key")
	v.SetDefault("server.cors.allowed_origins", []string{})
	v.SetDefault("kafka.brokers", []string{"localhost:9092"})
	v.SetDefault("kafka.consumer_group", "kafka-gateway")
	v.SetDefault("kafka.security_protocol", "PLAINTEXT")
	v.SetDefault("kafka.sasl_mechanism", "")
	v.SetDefault("kafka.sasl_username", "")
	v.SetDefault("kafka.sasl_password", "")
	v.SetDefault("kafka.tls.ca_cert", "")
	v.SetDefault("kafka.tls.client_cert", "")
	v.SetDefault("kafka.tls.client_key", "")
	v.SetDefault("auth.enabled", false)
	v.SetDefault("auth.secret", "")

	v.SetEnvPrefix("KAFKA_GATEWAY")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	if err := v.ReadInConfig(); err != nil {
		return nil, err
	}

	var config Config
	if err := v.Unmarshal(&config); err != nil {
		return nil, err
	}

	config.Kafka.SecurityProtocol = strings.ToUpper(config.Kafka.SecurityProtocol)
	config.Kafka.SASLMechanism = strings.ToUpper(config.Kafka.SASLMechanism)
	if config.Kafka.UsesSASL() && config.Kafka.SASLMechanism == "" {
		config.Kafka.SASLMechanism = "PLAIN"
	}

	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("invalid configuration: %w", err)
	}
	return &config, nil
}

// Validate rejects settings that would make the gateway fail later or run with
// less protection than the configuration suggests.
func (c *Config) Validate() error {
	var errs []error

	if !c.Server.TLS.Enabled {
		errs = append(errs, errors.New("server.tls.enabled must be true"))
	}
	for _, origin := range c.Server.CORS.AllowedOrigins {
		if origin == "*" {
			errs = append(errs, errors.New(`server.cors.allowed_origins must list exact origins, not "*"`))
		}
	}
	if c.Auth.Enabled && c.Auth.Secret == "" {
		errs = append(errs, errors.New("auth.secret is required when auth.enabled is true"))
	}
	if len(c.Kafka.Brokers) == 0 {
		errs = append(errs, errors.New("kafka.brokers must not be empty"))
	}

	switch c.Kafka.SecurityProtocol {
	case "PLAINTEXT", "SSL":
	case "SASL_PLAINTEXT", "SASL_SSL":
		switch c.Kafka.SASLMechanism {
		case "PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512":
		default:
			errs = append(errs, fmt.Errorf("unsupported kafka.sasl_mechanism %q", c.Kafka.SASLMechanism))
		}
		if c.Kafka.SASLUsername == "" || c.Kafka.SASLPassword == "" {
			errs = append(errs, errors.New("kafka.sasl_username and kafka.sasl_password are required for SASL"))
		}
	default:
		errs = append(errs, fmt.Errorf("unsupported kafka.security_protocol %q", c.Kafka.SecurityProtocol))
	}

	return errors.Join(errs...)
}
