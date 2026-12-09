// Command api is the MatchPoint HTTP and WebSocket server.
//
//	api              serve
//	api healthcheck  exit 0 if the local server is ready
//	api openapi      print the OpenAPI document
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"matchpoint/apps/api/internal/config"
	"matchpoint/apps/api/internal/server"
	"matchpoint/apps/api/internal/store"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)).With("service", "api"))
	command := ""
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	var err error
	switch command {
	case "":
		err = serve()
	case "healthcheck":
		err = healthcheck()
	case "openapi":
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		err = encoder.Encode(server.OpenAPI(server.Routes()))
	default:
		err = fmt.Errorf("unknown command %q", command)
	}
	if err != nil {
		slog.Error("exit", "error", err)
		os.Exit(1)
	}
}

func healthcheck() error {
	address := os.Getenv("API_ADDR")
	if address == "" {
		address = ":8085"
	}
	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 3 * time.Second}
	response, err := client.Get("http://127.0.0.1:" + port + "/readyz")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("not ready: %s", response.Status)
	}
	return nil
}

func serve() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := store.Open(ctx, cfg.DatabaseURL, time.Minute)
	if err != nil {
		return err
	}
	defer db.Close()
	applied, err := store.Migrate(ctx, db)
	if err != nil {
		return err
	}
	if len(applied) > 0 {
		slog.Info("migrations applied", "versions", applied)
	}

	app, err := server.New(cfg, db)
	if err != nil {
		return err
	}
	defer app.Close()
	if cfg.AdminEmail != "" && cfg.AdminPassword != "" {
		if err := app.Auth.EnsureAdmin(ctx, cfg.AdminEmail, cfg.AdminPassword); err != nil {
			return fmt.Errorf("bootstrap administrator: %w", err)
		}
	}
	app.Run(ctx)

	api := &http.Server{
		Addr: cfg.Addr, Handler: app.Handler,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", app.Metrics.Handler())
	metricsServer := &http.Server{Addr: cfg.MetricsAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	failed := make(chan error, 2)
	for _, s := range []*http.Server{api, metricsServer} {
		go func(s *http.Server) {
			if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		}(s)
	}
	slog.Info("listening", "address", cfg.Addr, "metrics", cfg.MetricsAddr)

	select {
	case err = <-failed:
	case <-ctx.Done():
		slog.Info("shutting down")
	}
	app.Hub.Close()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = api.Shutdown(shutdown)
	_ = metricsServer.Shutdown(shutdown)
	return err
}
