package main

import (
	"context"
	"fmt"
	"net/http"

	_ "kafka-gateway/docs"
	"kafka-gateway/internal/config"
	"kafka-gateway/internal/handler"
	"kafka-gateway/internal/kafka"
	"kafka-gateway/internal/middleware"
	pb "kafka-gateway/proto/gen"

	"github.com/gin-gonic/gin"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
	"go.uber.org/zap"
)

const (
	// maxBodyBytes matches the default message limit of the gRPC server.
	maxBodyBytes = 4 << 20

	grpcGatewayPrefix = "/grpc/v1"
)

func newRouter(cfg *config.Config, client kafka.Service, grpcService pb.KafkaGatewayServiceServer, logger *zap.Logger) (http.Handler, error) {
	// The gRPC-Gateway calls the service in process. Its requests have already
	// passed the client certificate and token checks of this router.
	gwmux := runtime.NewServeMux()
	if err := pb.RegisterKafkaGatewayServiceHandlerServer(context.Background(), gwmux, grpcService); err != nil {
		return nil, fmt.Errorf("failed to register gRPC-Gateway: %w", err)
	}

	router := gin.New()
	// Recovery comes after the logger and metrics so that they see its status.
	router.Use(middleware.Logger(logger))
	router.Use(middleware.Metrics())
	router.Use(gin.Recovery())
	router.Use(middleware.CORS(cfg.Server.CORS.AllowedOrigins))
	router.Use(middleware.MaxBodySize(maxBodyBytes))
	if cfg.Auth.Enabled {
		router.Use(middleware.Auth(cfg.Auth))
	}

	router.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
	router.GET("/health", handler.HealthCheck)
	router.GET("/ready", handler.Ready(client))
	router.GET("/metrics", gin.WrapH(promhttp.Handler()))

	api := router.Group("/api/v1")
	{
		api.POST("/publish/:topic", handler.PublishMessage(client))
		api.GET("/topics", handler.ListTopics(client))
		api.GET("/topics/:topic/partitions", handler.GetTopicPartitions(client))
		api.POST("/topics/:topic", handler.CreateTopic(client))
	}

	// The routes in the proto file start at the root, e.g. /api/v1/topics.
	router.Any(grpcGatewayPrefix+"/*path", gin.WrapH(http.StripPrefix(grpcGatewayPrefix, gwmux)))

	return router, nil
}
