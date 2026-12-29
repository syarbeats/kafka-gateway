package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"kafka-gateway/internal/config"
	grpcserver "kafka-gateway/internal/grpc"
	"kafka-gateway/internal/kafka"
	"kafka-gateway/internal/tlsconfig"

	"go.uber.org/zap"
)

const shutdownTimeout = 5 * time.Second

// @title           Kafka Gateway API
// @version         1.0
// @description     A REST API gateway for Apache Kafka operations
// @termsOfService  http://swagger.io/terms/

// @contact.name   API Support
// @contact.url    http://www.swagger.io/support
// @contact.email  support@swagger.io

// @license.name  Apache 2.0
// @license.url   http://www.apache.org/licenses/LICENSE-2.0.html

// @host      localhost:8080
// @BasePath  /
// @schemes   https

// @securityDefinitions.apikey ApiKeyAuth
// @in header
// @name Authorization
func main() {
	logger, err := zap.NewProduction()
	if err != nil {
		fmt.Fprintln(os.Stderr, "failed to create logger:", err)
		os.Exit(1)
	}

	err = run(logger)
	if err != nil {
		logger.Error("Gateway stopped", zap.Error(err))
	}
	logger.Sync()
	if err != nil {
		os.Exit(1)
	}
}

// run starts both servers and blocks until a signal arrives or one of them
// fails. It returns only after everything it started has been stopped.
func run(logger *zap.Logger) error {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}
	tlsConfig, err := tlsconfig.Server(cfg.Server.TLS.CACert, cfg.Server.TLS.ServerCert, cfg.Server.TLS.ServerKey)
	if err != nil {
		return err
	}

	kafkaClient, err := kafka.NewClient(cfg.Kafka, logger)
	if err != nil {
		return err
	}
	defer func() {
		if err := kafkaClient.Close(); err != nil {
			logger.Error("Failed to close Kafka client", zap.Error(err))
		}
	}()

	grpcServer := grpcserver.NewServer(kafkaClient, tlsConfig.Clone(), cfg.Auth, logger)
	router, err := newRouter(cfg, kafkaClient, grpcServer, logger)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           router,
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	// Listen before serving, so that a port in use is reported right away.
	grpcListener, err := net.Listen("tcp", cfg.Server.GRPCAddress)
	if err != nil {
		return fmt.Errorf("failed to listen for gRPC: %w", err)
	}
	httpListener, err := net.Listen("tcp", cfg.Server.Address)
	if err != nil {
		grpcListener.Close()
		return fmt.Errorf("failed to listen for HTTPS: %w", err)
	}

	failed := make(chan error, 2)
	go func() {
		logger.Info("Starting gRPC server", zap.String("address", cfg.Server.GRPCAddress))
		if err := grpcServer.Serve(grpcListener); err != nil {
			failed <- fmt.Errorf("gRPC server failed: %w", err)
		}
	}()
	go func() {
		logger.Info("Starting HTTPS server", zap.String("address", cfg.Server.Address))
		if err := srv.ServeTLS(httpListener, "", ""); !errors.Is(err, http.ErrServerClosed) {
			failed <- fmt.Errorf("HTTPS server failed: %w", err)
		}
	}()

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-failed:
	}

	logger.Info("Shutting down servers...")
	grpcServer.Stop(shutdownTimeout)
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancelShutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		srv.Close()
		return errors.Join(runErr, fmt.Errorf("HTTPS server forced to shut down: %w", err))
	}
	logger.Info("Servers exited")
	return runErr
}
