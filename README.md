# Kafka Gateway

A dual REST/gRPC API gateway for Apache Kafka operations.

## Features

- REST and gRPC APIs for Apache Kafka operations
- Mutual TLS (mTLS) authentication for all endpoints
- Swagger/OpenAPI documentation (mTLS protected)
- Metrics endpoint with Prometheus integration
- Health and readiness endpoints
- Optional bearer-token authentication for REST and gRPC
- SASL (PLAIN, SCRAM) and TLS connections to Kafka
- Graceful shutdown

## API Endpoints

The service provides both REST and gRPC endpoints for the following operations:

- Health check
- Publish message to topic
- List topics
- Get topic partitions
- Create topic

### REST API

REST endpoints are available at `https://localhost:8080/api/v1/` (requires mTLS):

- `GET /health` - Health check: the service is running
- `GET /ready` - Readiness check: the service can reach Kafka (503 if not)
- `POST /api/v1/publish/{topic}` - Publish message to topic
- `GET /api/v1/topics` - List topics
- `GET /api/v1/topics/{topic}/partitions` - Get topic partitions
- `POST /api/v1/topics/{topic}` - Create topic

The same operations are also available through the gRPC-Gateway under `/grpc/v1`, for example `GET /grpc/v1/api/v1/topics`.

Failures are reported with these status codes:

| HTTP | gRPC | Meaning |
|------|------|---------|
| 400 | `INVALID_ARGUMENT` | Invalid topic name, settings or message |
| 401 | `UNAUTHENTICATED` | Missing or wrong token |
| 403 | `PERMISSION_DENIED` | Kafka denied the operation, or (HTTP only) a write came from a site that is not allowed |
| 404 | `NOT_FOUND` | Topic does not exist |
| 409 | `ALREADY_EXISTS` | Topic already exists |
| 413 | `RESOURCE_EXHAUSTED` | Request is larger than 4 MiB |
| 503 | `UNAVAILABLE` | Kafka cannot be reached |

The gateway can start before Kafka does. It keeps trying to connect, and answers with 503 until it succeeds.

### gRPC API

gRPC server runs on port 9090 with mTLS authentication required. When `auth.enabled` is true, calls also need the token: add `-H "Authorization: Bearer <secret>"` to the `grpcurl` commands.

Example using `grpcurl` with mTLS:

```bash
# Health check
grpcurl -cert certs/client/client.crt -key certs/client/client.key -cacert certs/ca/ca.crt localhost:9090 kafka.gateway.v1.KafkaGatewayService/HealthCheck

# List topics
grpcurl -cert certs/client/client.crt -key certs/client/client.key -cacert certs/ca/ca.crt localhost:9090 kafka.gateway.v1.KafkaGatewayService/ListTopics

# Get topic partitions
grpcurl -cert certs/client/client.crt -key certs/client/client.key -cacert certs/ca/ca.crt -d '{"topic": "my-topic"}' localhost:9090 kafka.gateway.v1.KafkaGatewayService/GetTopicPartitions

# Create topic
grpcurl -cert certs/client/client.crt -key certs/client/client.key -cacert certs/ca/ca.crt -d '{"topic": "my-topic", "config": {"numPartitions": 3, "replicationFactor": 1}}' localhost:9090 kafka.gateway.v1.KafkaGatewayService/CreateTopic

# Publish message
grpcurl -cert certs/client/client.crt -key certs/client/client.key -cacert certs/ca/ca.crt -d '{"topic": "my-topic", "message": {"key": "key1", "value": "Hello, Kafka!"}}' localhost:9090 kafka.gateway.v1.KafkaGatewayService/PublishMessage
```

## API Documentation

Swagger UI is available at `https://localhost:8080/swagger/index.html` (requires mTLS)

### Setting Up Browser Certificates

To access Swagger UI, you need to configure your browser with the client certificate:

1. Import the CA certificate:
   ```bash
   # For Chrome/Safari:
   # - Open Settings > Privacy and Security > Security > Manage Certificates
   # - Go to Authorities tab
   # - Click Import and select certs/ca/ca.crt
   # - Check "Trust this certificate for identifying websites"
   ```

2. Import the client certificate:
   ```bash
   # The client certificate is packaged in PKCS12 format for easy browser import
   # Password: changeit
   
   # For Chrome/Safari:
   # - Open Settings > Privacy and Security > Security > Manage Certificates
   # - Go to Your Certificates tab
   # - Click Import and select certs/client/client.p12
   # - Enter the password: changeit
   ```

3. Access Swagger UI:
   - Navigate to `https://localhost:8080/swagger/index.html`
   - When prompted, select the imported client certificate
   - You should now see the Swagger UI documentation

## Configuration

Configuration is loaded from `config/config.yaml`. Example configuration:

```yaml
server:
  address: ":8080"
  grpc_address: ":9090"
  tls:
    enabled: true  # Must be true
    ca_cert: "certs/ca/ca.crt"
    server_cert: "certs/server/server.crt"
    server_key: "certs/server/server.key"
  cors:
    allowed_origins: []  # Other sites that may call the API, e.g. "https://app.example.com"

kafka:
  brokers:
    - "localhost:9092"
  consumer_group: "kafka-gateway"
  security_protocol: "PLAINTEXT"  # Options: PLAINTEXT, SASL_PLAINTEXT, SASL_SSL, SSL
  sasl_mechanism: ""  # Options: PLAIN (default), SCRAM-SHA-256, SCRAM-SHA-512
  sasl_username: ""
  sasl_password: ""
  tls:  # Used with SSL and SASL_SSL
    ca_cert: ""      # Empty: trust the system's certificate authorities
    client_cert: ""  # Only if the brokers ask for a client certificate
    client_key: ""

auth:
  enabled: false
  secret: ""  # Token that clients send as "Authorization: Bearer <secret>"
```

Every key can be overridden by an environment variable: use the prefix `KAFKA_GATEWAY_` and replace dots with underscores. This keeps secrets out of the file, for example `KAFKA_GATEWAY_KAFKA_SASL_PASSWORD` or `KAFKA_GATEWAY_AUTH_SECRET`. Separate the values of a list with commas.

The service refuses to start with invalid settings, such as `auth.enabled` without a secret.

## Development

### Prerequisites

- Go 1.26 or later
- Protocol Buffers compiler (protoc)
- Kafka cluster
- OpenSSL (for generating certificates)

### Certificate Generation

Before running the service, generate the required certificates:

```bash
./scripts/generate_certs.sh
```

This will create:
- CA certificate and private key
- Server certificate and private key
- Client certificate and private key
- Client certificate in PKCS12 format for browser import (password: `changeit`)

The certificates are valid for 365 days. Run the script again to renew them, and import the new ones into your browser. They are for development only and are not stored in git.

### Building

```bash
# Install tools
make install-tools

# Generate gRPC code
make proto

# Build the service
go build -o kafka-gateway ./cmd/gateway
```

### Testing

```bash
# The tests start an in-process Kafka and need no other services
go test ./...
```

### Running

```bash
# Run the service (TLS is required)
./kafka-gateway

# For testing, you can use the provided test client
go run test_grpc_client.go
```

## Metrics

Prometheus metrics are available at `https://localhost:8080/metrics` (requires mTLS)
