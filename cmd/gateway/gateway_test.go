package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kafka-gateway/internal/config"
	grpcserver "kafka-gateway/internal/grpc"
	"kafka-gateway/internal/kafka"
	"kafka-gateway/internal/tlsconfig"
	pb "kafka-gateway/proto/gen"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// fakeKafka returns err from every call, or panics if panics is set.
type fakeKafka struct {
	err    error
	panics bool
}

func (f *fakeKafka) result() error {
	if f.panics {
		panic("boom")
	}
	return f.err
}

func (f *fakeKafka) Ping() error                                 { return f.result() }
func (f *fakeKafka) PublishMessage(string, []byte, []byte) error { return f.result() }
func (f *fakeKafka) ListTopics() ([]string, error)               { return []string{"a"}, f.result() }
func (f *fakeKafka) GetTopicPartitions(string) ([]int32, error)  { return []int32{0}, f.result() }
func (f *fakeKafka) CreateTopic(string, int32, int32) error      { return f.result() }

type gateway struct {
	url    string
	http   *http.Client
	grpc   pb.KafkaGatewayServiceClient
	noCert *http.Client
}

// startGateway runs both servers over mutual TLS with certificates made for the test.
func startGateway(t *testing.T, client kafka.Service, authCfg config.AuthConfig) *gateway {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ca, cert, key := writeCertificates(t)
	serverTLS, err := tlsconfig.Server(ca, cert, key)
	if err != nil {
		t.Fatal(err)
	}
	clientTLS, err := tlsconfig.Client(ca, cert, key)
	if err != nil {
		t.Fatal(err)
	}
	noCertTLS, err := tlsconfig.Client(ca, "", "")
	if err != nil {
		t.Fatal(err)
	}

	service := grpcserver.NewServer(client, serverTLS.Clone(), authCfg, zap.NewNop())
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go service.Serve(lis)
	t.Cleanup(func() { service.Stop(time.Second) })

	router, err := newRouter(&config.Config{Auth: authCfg}, client, service, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(router)
	srv.TLS = serverTLS
	srv.StartTLS()
	t.Cleanup(srv.Close)

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(credentials.NewTLS(clientTLS)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })

	return &gateway{
		url:    srv.URL,
		http:   &http.Client{Transport: &http.Transport{TLSClientConfig: clientTLS}},
		noCert: &http.Client{Transport: &http.Transport{TLSClientConfig: noCertTLS}},
		grpc:   pb.NewKafkaGatewayServiceClient(conn),
	}
}

func (g *gateway) do(t *testing.T, method, path, body, token string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, g.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := g.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func TestErrorsMapToStatusCodes(t *testing.T) {
	tests := []struct {
		err  error
		http int
		grpc codes.Code
	}{
		{nil, 200, codes.OK},
		{fmt.Errorf("x: %w", kafka.ErrInvalidArgument), 400, codes.InvalidArgument},
		{fmt.Errorf("x: %w", kafka.ErrForbidden), 403, codes.PermissionDenied},
		{fmt.Errorf("x: %w", kafka.ErrTopicNotFound), 404, codes.NotFound},
		{fmt.Errorf("x: %w", kafka.ErrTopicExists), 409, codes.AlreadyExists},
		{fmt.Errorf("x: %w", kafka.ErrUnavailable), 503, codes.Unavailable},
		{fmt.Errorf("other"), 500, codes.Internal},
	}
	client := &fakeKafka{}
	g := startGateway(t, client, config.AuthConfig{})
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.err), func(t *testing.T) {
			client.err = tt.err
			for _, path := range []string{"/api/v1/topics", "/grpc/v1/api/v1/topics"} {
				if code, body := g.do(t, "GET", path, "", ""); code != tt.http {
					t.Errorf("GET %s = %d %s, want %d", path, code, body, tt.http)
				}
			}
			_, err := g.grpc.ListTopics(context.Background(), &emptypb.Empty{})
			if status.Code(err) != tt.grpc {
				t.Errorf("gRPC error = %v, want %v", err, tt.grpc)
			}
		})
	}
}

func TestReadiness(t *testing.T) {
	client := &fakeKafka{err: kafka.ErrUnavailable}
	g := startGateway(t, client, config.AuthConfig{})
	if code, _ := g.do(t, "GET", "/ready", "", ""); code != 503 {
		t.Errorf("/ready without Kafka = %d, want 503", code)
	}
	if code, _ := g.do(t, "GET", "/health", "", ""); code != 200 {
		t.Errorf("/health without Kafka = %d, want 200", code)
	}
	client.err = nil
	if code, _ := g.do(t, "GET", "/ready", "", ""); code != 200 {
		t.Errorf("/ready = %d, want 200", code)
	}
}

func TestRequestBodies(t *testing.T) {
	g := startGateway(t, &fakeKafka{}, config.AuthConfig{})
	tests := []struct {
		name, path, body string
		want             int
	}{
		{"publish", "/api/v1/publish/a", `{"value":"v"}`, 200},
		{"publish without body", "/api/v1/publish/a", "", 400},
		{"publish without value", "/api/v1/publish/a", `{"key":"k"}`, 400},
		{"publish over the limit", "/api/v1/publish/a", `{"value":"` + strings.Repeat("x", maxBodyBytes) + `"}`, 413},
		{"create", "/api/v1/topics/a", `{"numPartitions":1,"replicationFactor":1}`, 201},
		{"create without partitions", "/api/v1/topics/a", `{"replicationFactor":1}`, 400},
		{"gateway publish", "/grpc/v1/api/v1/publish/a", `{"value":"v"}`, 200},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if code, body := g.do(t, "POST", tt.path, tt.body, ""); code != tt.want {
				t.Errorf("got %d %s, want %d", code, body, tt.want)
			}
		})
	}
}

func TestGRPCMissingFields(t *testing.T) {
	g := startGateway(t, &fakeKafka{}, config.AuthConfig{})
	ctx := context.Background()
	if _, err := g.grpc.PublishMessage(ctx, &pb.PublishMessageRequest{Topic: "a"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("publish without message: %v", err)
	}
	if _, err := g.grpc.CreateTopic(ctx, &pb.CreateTopicRequest{Topic: "a"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("create without config: %v", err)
	}
}

func TestPanicDoesNotStopTheGateway(t *testing.T) {
	g := startGateway(t, &fakeKafka{panics: true}, config.AuthConfig{})
	if _, err := g.grpc.ListTopics(context.Background(), &emptypb.Empty{}); status.Code(err) != codes.Internal {
		t.Errorf("gRPC error = %v, want Internal", err)
	}
	if code, _ := g.do(t, "GET", "/api/v1/topics", "", ""); code != 500 {
		t.Errorf("HTTP status = %d, want 500", code)
	}
	if code, _ := g.do(t, "GET", "/health", "", ""); code != 200 {
		t.Errorf("health after panics = %d, want 200", code)
	}
}

func TestAuthCoversBothServers(t *testing.T) {
	g := startGateway(t, &fakeKafka{}, config.AuthConfig{Enabled: true, Secret: "s3cret"})
	for token, want := range map[string]struct {
		http int
		grpc codes.Code
	}{
		"":       {401, codes.Unauthenticated},
		"wrong":  {401, codes.Unauthenticated},
		"s3cret": {200, codes.OK},
	} {
		for _, path := range []string{"/api/v1/topics", "/grpc/v1/api/v1/topics"} {
			if code, _ := g.do(t, "GET", path, "", token); code != want.http {
				t.Errorf("token %q: GET %s = %d, want %d", token, path, code, want.http)
			}
		}
		ctx := context.Background()
		if token != "" {
			ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
		}
		if _, err := g.grpc.ListTopics(ctx, &emptypb.Empty{}); status.Code(err) != want.grpc {
			t.Errorf("token %q: gRPC error = %v, want %v", token, err, want.grpc)
		}
	}
}

func TestClientCertificateIsRequired(t *testing.T) {
	g := startGateway(t, &fakeKafka{}, config.AuthConfig{})
	if resp, err := g.noCert.Get(g.url + "/health"); err == nil {
		resp.Body.Close()
		t.Errorf("request without a client certificate got status %d", resp.StatusCode)
	}
}

// writeCertificates creates a CA and one certificate for both client and server.
func writeCertificates(t *testing.T) (ca, cert, key string) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, kind string, der []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	caCert := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caCert, caCert, caKey.Public(), caKey)
	must(err)

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: caCert.NotBefore, NotAfter: caCert.NotAfter,
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, caCert, leafKey.Public(), caKey)
	must(err)
	keyDER, err := x509.MarshalECPrivateKey(leafKey)
	must(err)

	ca = write("ca.crt", "CERTIFICATE", caDER)
	cert = write("tls.crt", "CERTIFICATE", leafDER)
	key = write("tls.key", "EC PRIVATE KEY", keyDER)
	_, err = tls.LoadX509KeyPair(cert, key)
	must(err)
	return ca, cert, key
}
