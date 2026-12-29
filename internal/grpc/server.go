package grpc

import (
	"context"
	"crypto/tls"
	"errors"
	"kafka-gateway/internal/auth"
	"kafka-gateway/internal/config"
	"kafka-gateway/internal/kafka"
	pb "kafka-gateway/proto/gen"
	"net"
	"runtime/debug"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

type Server struct {
	pb.UnimplementedKafkaGatewayServiceServer
	kafkaClient kafka.Service
	grpcServer  *grpc.Server
}

// NewServer creates the gRPC server. It enforces the same bearer token as the
// REST API when authentication is enabled.
func NewServer(kafkaClient kafka.Service, tlsConfig *tls.Config, authCfg config.AuthConfig, logger *zap.Logger) *Server {
	grpcServer := grpc.NewServer(
		grpc.Creds(credentials.NewTLS(tlsConfig)),
		grpc.UnaryInterceptor(func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (resp any, err error) {
			defer recoverPanic(logger, &err)
			if err := authorize(ctx, authCfg); err != nil {
				return nil, err
			}
			return next(ctx, req)
		}),
		grpc.StreamInterceptor(func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, next grpc.StreamHandler) (err error) {
			defer recoverPanic(logger, &err)
			if err := authorize(stream.Context(), authCfg); err != nil {
				return err
			}
			return next(srv, stream)
		}),
	)
	server := &Server{
		kafkaClient: kafkaClient,
		grpcServer:  grpcServer,
	}
	pb.RegisterKafkaGatewayServiceServer(grpcServer, server)
	reflection.Register(grpcServer)
	return server
}

func authorize(ctx context.Context, cfg config.AuthConfig) error {
	if !cfg.Enabled {
		return nil
	}
	var header string
	if values := metadata.ValueFromIncomingContext(ctx, "authorization"); len(values) > 0 {
		header = values[0]
	}
	if err := auth.CheckBearer(header, cfg.Secret); err != nil {
		return status.Error(codes.Unauthenticated, err.Error())
	}
	return nil
}

// recoverPanic keeps a panic in one call from stopping the whole gateway.
func recoverPanic(logger *zap.Logger, err *error) {
	if r := recover(); r != nil {
		logger.Error("Panic in gRPC handler", zap.Any("panic", r), zap.ByteString("stack", debug.Stack()))
		*err = status.Error(codes.Internal, "internal error")
	}
}

// Serve accepts connections until the server is stopped.
func (s *Server) Serve(lis net.Listener) error {
	return s.grpcServer.Serve(lis)
}

// Stop lets calls in progress finish, and cuts them off after the timeout.
func (s *Server) Stop(timeout time.Duration) {
	timer := time.AfterFunc(timeout, s.grpcServer.Stop)
	defer timer.Stop()
	s.grpcServer.GracefulStop()
}

// statusError gives a Kafka error the matching gRPC status code.
func statusError(err error) error {
	code := codes.Internal
	switch {
	case errors.Is(err, kafka.ErrInvalidArgument):
		code = codes.InvalidArgument
	case errors.Is(err, kafka.ErrForbidden):
		code = codes.PermissionDenied
	case errors.Is(err, kafka.ErrTopicNotFound):
		code = codes.NotFound
	case errors.Is(err, kafka.ErrTopicExists):
		code = codes.AlreadyExists
	case errors.Is(err, kafka.ErrUnavailable):
		code = codes.Unavailable
	}
	return status.Error(code, err.Error())
}

// Service implementations
func (s *Server) HealthCheck(ctx context.Context, _ *emptypb.Empty) (*pb.HealthCheckResponse, error) {
	return &pb.HealthCheckResponse{
		Status: "healthy",
	}, nil
}

func (s *Server) PublishMessage(ctx context.Context, req *pb.PublishMessageRequest) (*pb.PublishMessageResponse, error) {
	if req.GetMessage() == nil {
		return nil, status.Error(codes.InvalidArgument, "message is required")
	}

	var key []byte
	if req.Message.Key != "" {
		key = []byte(req.Message.Key)
	}

	err := s.kafkaClient.PublishMessage(req.Topic, key, []byte(req.Message.Value))
	if err != nil {
		return nil, statusError(err)
	}

	return &pb.PublishMessageResponse{
		Status:  "success",
		Message: "Message published successfully",
		Topic:   req.Topic,
	}, nil
}

func (s *Server) ListTopics(ctx context.Context, _ *emptypb.Empty) (*pb.ListTopicsResponse, error) {
	topics, err := s.kafkaClient.ListTopics()
	if err != nil {
		return nil, statusError(err)
	}

	return &pb.ListTopicsResponse{
		Topics: topics,
	}, nil
}

func (s *Server) GetTopicPartitions(ctx context.Context, req *pb.GetTopicPartitionsRequest) (*pb.GetTopicPartitionsResponse, error) {
	partitions, err := s.kafkaClient.GetTopicPartitions(req.Topic)
	if err != nil {
		return nil, statusError(err)
	}

	return &pb.GetTopicPartitionsResponse{
		Topic:      req.Topic,
		Partitions: partitions,
	}, nil
}

func (s *Server) CreateTopic(ctx context.Context, req *pb.CreateTopicRequest) (*pb.CreateTopicResponse, error) {
	if req.GetConfig() == nil {
		return nil, status.Error(codes.InvalidArgument, "config is required")
	}

	err := s.kafkaClient.CreateTopic(req.Topic, req.Config.NumPartitions, req.Config.ReplicationFactor)
	if err != nil {
		return nil, statusError(err)
	}

	return &pb.CreateTopicResponse{
		Status:  "success",
		Message: "Topic created successfully",
		Topic:   req.Topic,
	}, nil
}
