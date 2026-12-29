package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func loadYAML(t *testing.T, yaml string) (*Config, error) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return load(dir)
}

func TestLoadShippedConfig(t *testing.T) {
	cfg, err := load("../../config")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Address != ":8080" || cfg.Server.GRPCAddress != ":9090" {
		t.Errorf("unexpected addresses: %+v", cfg.Server)
	}
}

func TestLoadEnvironmentOverrides(t *testing.T) {
	t.Setenv("KAFKA_GATEWAY_KAFKA_BROKERS", "a:1,b:2")
	t.Setenv("KAFKA_GATEWAY_KAFKA_SASL_PASSWORD", "from-env")
	t.Setenv("KAFKA_GATEWAY_SERVER_GRPC_ADDRESS", ":7070")

	cfg, err := loadYAML(t, "kafka:\n  security_protocol: sasl_ssl\n  sasl_username: user\n")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Kafka.Brokers, []string{"a:1", "b:2"}) {
		t.Errorf("brokers = %v", cfg.Kafka.Brokers)
	}
	if cfg.Kafka.SASLPassword != "from-env" || cfg.Kafka.SASLMechanism != "PLAIN" {
		t.Errorf("unexpected SASL settings: %+v", cfg.Kafka)
	}
	if !cfg.Kafka.UsesTLS() || !cfg.Kafka.UsesSASL() {
		t.Error("SASL_SSL must use both TLS and SASL")
	}
	if cfg.Server.GRPCAddress != ":7070" {
		t.Errorf("grpc address = %q", cfg.Server.GRPCAddress)
	}
}

func TestLoadRejectsUnsafeSettings(t *testing.T) {
	tests := map[string]struct{ yaml, want string }{
		"TLS off":                {"server: {tls: {enabled: false}}", "server.tls.enabled"},
		"auth without secret":    {"auth: {enabled: true}", "auth.secret"},
		"wildcard origin":        {`server: {cors: {allowed_origins: ["*"]}}`, "allowed_origins"},
		"unknown protocol":       {"kafka: {security_protocol: TLS}", "security_protocol"},
		"unknown SASL mechanism": {"kafka: {security_protocol: SASL_SSL, sasl_mechanism: GSSAPI, sasl_username: u, sasl_password: p}", "sasl_mechanism"},
		"SASL without login":     {"kafka: {security_protocol: SASL_SSL}", "sasl_username"},
		"no brokers":             {"kafka: {brokers: []}", "kafka.brokers"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := loadYAML(t, tt.yaml)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got error %v, want one about %s", err, tt.want)
			}
		})
	}
}
