package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"anthillslogo/internal/api"
	"anthillslogo/internal/core"
	"anthillslogo/internal/core/netx"
	"anthillslogo/internal/core/site"
	"anthillslogo/internal/web"
)

func main() {
	addr := envString("ADDR", ":8080")
	fetchTimeout := envDuration("FETCH_TIMEOUT", 5*time.Second)
	cfg := core.Config{
		CacheBytes:    int64(envInt("CACHE_MAX_MB", 256)) << 20,
		TTL:           envDuration("CACHE_TTL", 7*24*time.Hour),
		NegativeTTL:   envDuration("CACHE_NEGATIVE_TTL", 24*time.Hour),
		ErrorTTL:      envDuration("CACHE_ERROR_TTL", 10*time.Minute),
		LookupTimeout: envDuration("LOOKUP_TIMEOUT", 12*time.Second),
	}

	finder := site.NewFinder(netx.New(fetchTimeout), envInt("MAX_CANDIDATES", 8), envInt("FETCH_PARALLELISM", 4))
	svc := core.NewService(cfg, finder)

	mux := http.NewServeMux()
	api.Register(mux, svc)
	web.Register(mux, svc)

	srv := &http.Server{
		Addr:              addr,
		Handler:           logRequests(mux),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      cfg.LookupTimeout + 10*time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		slog.Info("listening", "addr", addr, "cacheMB", cfg.CacheBytes>>20, "ttl", cfg.TTL)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server failed", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv.Shutdown(shutdownCtx)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		slog.Info("request", "method", r.Method, "uri", r.URL.RequestURI(), "status", rec.status, "dur", time.Since(start).Round(time.Millisecond))
	})
}

func envString(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(key)); err == nil && v > 0 {
		return v
	}
	return def
}

func envDuration(key string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(os.Getenv(key)); err == nil && v > 0 {
		return v
	}
	return def
}
