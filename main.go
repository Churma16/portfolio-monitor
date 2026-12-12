package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Churma16/portfolio-monitor/internal/api"
	"github.com/Churma16/portfolio-monitor/internal/monitor"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	authToken := os.Getenv("MONITOR_AUTH_TOKEN")

	store := monitor.NewStore(100)
	healthStore := monitor.NewHealthStore()
	server := api.NewServer(store, healthStore, authToken)

	targets := monitor.ParseTargets(os.Getenv("MONITOR_HEALTH_TARGETS"))
	probeTimeout := parseDurationEnv("MONITOR_HEALTH_TIMEOUT", 5*time.Second)
	probeInterval := parseDurationEnv("MONITOR_HEALTH_INTERVAL", 30*time.Second)
	prober := monitor.NewProber(healthStore, targets, probeTimeout, probeInterval)

	// Probe loop runs for the lifetime of the process.
	probeCtx, stopProbe := context.WithCancel(context.Background())
	defer stopProbe()
	go prober.Run(probeCtx)

	if len(targets) == 0 {
		log.Printf("[INFO] MONITOR_HEALTH_TARGETS not set; /api/status will report no services")
	} else {
		log.Printf("[INFO] probing %d health target(s) every %s", len(targets), probeInterval)
	}

	httpServer := &http.Server{
		Addr:         ":" + port,
		Handler:      server.Routes(),
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// Server run context
	serverErrors := make(chan error, 1)
	go func() {
		log.Printf("[INFO] portfolio-monitor listening on port %s", port)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrors <- err
		}
	}()

	// Graceful shutdown listener
	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-serverErrors:
		log.Fatalf("[FATAL] Server error: %v", err)

	case sig := <-shutdown:
		log.Printf("[INFO] Received signal %v, initiating graceful shutdown...", sig)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if err := httpServer.Shutdown(ctx); err != nil {
			log.Printf("[WARN] Error during graceful shutdown: %v", err)
			_ = httpServer.Close()
		}
		log.Println("[INFO] Server stopped gracefully.")
	}
}

// parseDurationEnv reads a Go duration string from the environment, falling
// back to def when unset or invalid.
func parseDurationEnv(key string, def time.Duration) time.Duration {
	raw := os.Getenv(key)
	if raw == "" {
		return def
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		log.Printf("[WARN] invalid %s=%q, using default %s", key, raw, def)
		return def
	}
	return parsed
}
