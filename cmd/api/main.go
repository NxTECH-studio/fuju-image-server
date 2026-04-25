package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/fuju/image/internal/api"
	"github.com/fuju/image/internal/api/gen"
	"github.com/fuju/image/internal/auth"
	"github.com/fuju/image/internal/config"
	"github.com/fuju/image/internal/metadata"
	"github.com/fuju/image/internal/signer"
	"github.com/fuju/image/internal/storage"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		logger.Error("config load", "err", err)
		os.Exit(1)
	}

	backend, err := buildBackend(cfg)
	if err != nil {
		logger.Error("storage init", "err", err)
		os.Exit(1)
	}
	repo := metadata.NewMemoryRepository()
	sgn := signer.New(cfg.SigningSecret)
	tokens := auth.NewTokenIssuer(cfg.JWTSecret, time.Duration(cfg.AccessTokenTTL)*time.Second)
	clients := auth.MapClientStore{Clients: cfg.OAuthClients}

	baseURL := fmt.Sprintf("http://localhost:%d", cfg.Port)
	srv := api.NewServer(cfg, backend, repo, sgn, tokens, clients, baseURL)

	mux := http.NewServeMux()
	gen.HandlerFromMux(srv, mux)

	httpSrv := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Port),
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Info("listening", "addr", httpSrv.Addr)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("server", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		logger.Error("shutdown", "err", err)
	}
}

func buildBackend(cfg *config.Config) (storage.Backend, error) {
	switch cfg.StorageDriver {
	case "localfs":
		return storage.NewLocalFSBackend(cfg.StorageRoot)
	case "s3":
		return storage.NewS3Backend(cfg.StorageBucket), nil
	default:
		return nil, fmt.Errorf("unknown STORAGE_DRIVER %q", cfg.StorageDriver)
	}
}
