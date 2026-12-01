package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "github.com/joho/godotenv/autoload"

	"anthillslogo/internal/api"
	"anthillslogo/internal/core"
	"anthillslogo/internal/core/netx"
	"anthillslogo/internal/core/resolve"
	"anthillslogo/internal/core/site"
	"anthillslogo/internal/core/store"
	"anthillslogo/internal/web"
)

func main() {
	addr := envString("ADDR", ":8080")
	fetchTimeout := envDuration("FETCH_TIMEOUT", 5*time.Second)
	cfg := core.Config{
		ImageCacheBytes: int64(envInt("IMAGE_CACHE_MAX_MB", 256)) << 20,
		TTL:             envDuration("CACHE_TTL", 30*24*time.Hour),
		NegativeTTL:     envDuration("CACHE_NEGATIVE_TTL", 15*24*time.Hour),
		ErrorTTL:        envDuration("CACHE_ERROR_TTL", 10*time.Minute),
		LookupTimeout:   envDuration("LOOKUP_TIMEOUT", 12*time.Second),
		QueryCacheBytes: int64(envInt("QUERY_CACHE_MAX_MB", 16)) << 20,
		QueryTTL:        envDuration("QUERY_CACHE_TTL", 24*time.Hour),
		QueryCandidates: envInt("QUERY_CANDIDATES", 3),
	}

	llmKey, llmModels := os.Getenv("LLM_API_KEY"), envList("LLM_MODELS")
	if llmKey == "" || len(llmModels) == 0 {
		slog.Error("LLM_API_KEY and LLM_MODELS are required")
		os.Exit(1)
	}
	resolver := resolve.New(resolve.Config{
		TLDs:       envListDefault("QUERY_TLDS", []string{"com", "ua", "com.ua"}),
		BaseURL:    envString("LLM_BASE_URL", "https://openrouter.ai/api/v1"),
		APIKey:     llmKey,
		Models:     llmModels,
		Timeout:    envDuration("LLM_TIMEOUT", 10*time.Second),
		DNSTimeout: envDuration("DNS_TIMEOUT", 5*time.Second),
		MaxResults: envInt("QUERY_MAX_RESULTS", 10),
	})
	finder := site.NewFinder(netx.New(fetchTimeout), envInt("MAX_CANDIDATES", 8), envInt("FETCH_PARALLELISM", 4))
	db, err := store.Open(envString("DB_PATH", "logoproxy.db"), envInt("CACHE_MAX_ENTRIES", 10000))
	if err != nil {
		slog.Error("open store", "err", err)
		os.Exit(1)
	}
	defer db.Close()
	svc := core.NewService(cfg, finder, resolver, db)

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
		slog.Info("listening", "addr", addr, "imageCacheMB", cfg.ImageCacheBytes>>20, "ttl", cfg.TTL)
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

func envList(key string) []string {
	var out []string
	for _, s := range strings.Split(os.Getenv(key), ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func envListDefault(key string, def []string) []string {
	if v := envList(key); len(v) > 0 {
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
