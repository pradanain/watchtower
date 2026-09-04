package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"watchtower/internal/collector"
	"watchtower/internal/monitor"
	webapp "watchtower/internal/web"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		if err := healthcheck(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	mode := env("WATCHTOWER_MODE", "web")
	address := env("WATCHTOWER_ADDR", ":8080")
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	appCtx, cancelApp := context.WithCancel(context.Background())
	defer cancelApp()

	var handler http.Handler
	var closeApp func()
	switch mode {
	case "collector":
		handler = collector.New(
			env("WATCHTOWER_DOCKER_SOCKET", "/var/run/docker.sock"),
			env("WATCHTOWER_PROC_ROOT", "/host/proc"),
			env("WATCHTOWER_SYS_ROOT", "/host/sys"),
			collector.Metadata{
				MemoryType:     env("WATCHTOWER_MEMORY_TYPE", "DDR4"),
				SystemStorage:  env("WATCHTOWER_STORAGE_SYSTEM", "M.2 NVMe · V-GEN 256 GB"),
				StorageStorage: env("WATCHTOWER_STORAGE_DATA", "SATA SSD · Samsung 870 EVO 2 TB"),
				BackupStorage:  env("WATCHTOWER_STORAGE_BACKUP", "HDD · WD WD10EZEX 1 TB"),
			},
			logger,
		).Handler()
	case "monitor":
		targets, err := monitor.ParseTargets(os.Getenv("WATCHTOWER_TARGETS_JSON"))
		if err != nil {
			logger.Error("invalid monitor targets", "error", err)
			os.Exit(1)
		}
		service, err := monitor.Open(monitor.Config{
			DatabasePath: env("WATCHTOWER_DATABASE_PATH", "/data/watchtower.db"),
			Targets:      targets,
			Interval:     envDuration("WATCHTOWER_PROBE_INTERVAL", time.Minute),
			Timeout:      envDuration("WATCHTOWER_PROBE_TIMEOUT", 10*time.Second),
			WebhookURL:   os.Getenv("WATCHTOWER_WEBHOOK_URL"),
		}, logger)
		if err != nil {
			logger.Error("monitor initialization failed", "error", err)
			os.Exit(1)
		}
		closeApp = func() { _ = service.Close() }
		defer closeApp()
		go service.Run(appCtx)
		handler = service.Handler()
	case "web":
		web, err := webapp.New(
			env("WATCHTOWER_COLLECTOR_URL", "http://watchtower-collector:9090"),
			env("WATCHTOWER_MONITOR_URL", "http://watchtower-monitor:9091"),
			logger,
		)
		if err != nil {
			logger.Error("invalid web configuration", "error", err)
			os.Exit(1)
		}
		handler = web.Handler()
	default:
		logger.Error("invalid mode", "mode", mode)
		os.Exit(1)
	}

	server := &http.Server{
		Addr:              address,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-stop
		cancelApp()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()
	logger.Info("server starting", "mode", mode, "address", address)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func envDuration(name string, fallback time.Duration) time.Duration {
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func healthcheck(args []string) error {
	flags := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("usage: watchtower healthcheck http://127.0.0.1:PORT/healthz")
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(flags.Arg(0))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck returned %s", resp.Status)
	}
	return nil
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
