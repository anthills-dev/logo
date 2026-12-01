package main

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "github.com/joho/godotenv/autoload"
	"github.com/pocketbase/pocketbase"
	"github.com/pocketbase/pocketbase/apis"
	pbcore "github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/tools/router"

	"anthillslogo/internal/api"
	"anthillslogo/internal/auth"
	"anthillslogo/internal/core"
	"anthillslogo/internal/core/netx"
	"anthillslogo/internal/core/resolve"
	"anthillslogo/internal/core/site"
	"anthillslogo/internal/core/store"
	"anthillslogo/internal/keys"
	"anthillslogo/internal/web"
)

func main() {
	if len(os.Args) == 1 {
		os.Args = append(os.Args, "serve", "--http="+envString("ADDR", "0.0.0.0:8080"))
	}

	fetchTimeout := envDuration("FETCH_TIMEOUT", 5*time.Second)
	cfg := core.Config{
		ImageCacheBytes: int64(envInt("IMAGE_CACHE_MAX_MB", 256)) << 20,
		TTL:             envDuration("CACHE_TTL", 30*24*time.Hour),
		NegativeTTL:     envDuration("CACHE_NEGATIVE_TTL", 15*24*time.Hour),
		ErrorTTL:        envDuration("CACHE_ERROR_TTL", 10*time.Minute),
		LookupTimeout:   envDuration("LOOKUP_TIMEOUT", 12*time.Second),
		QueryCacheBytes: int64(envInt("QUERY_CACHE_MAX_MB", 16)) << 20,
		QueryTTL:        envDuration("QUERY_CACHE_TTL", 2*time.Hour),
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
	dataDir := envString("DATA_DIR", "run_tree")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		slog.Error("create data dir", "err", err)
		os.Exit(1)
	}
	db, err := store.Open(envString("DB_PATH", filepath.Join(dataDir, "logoproxy.db")), envInt("CACHE_MAX_ENTRIES", 10000))
	if err != nil {
		slog.Error("open store", "err", err)
		os.Exit(1)
	}
	defer db.Close()
	svc := core.NewService(cfg, finder, resolver, db)

	app := pocketbase.NewWithConfig(pocketbase.Config{DefaultDataDir: filepath.Join(dataDir, "pb_data")})
	authn := auth.New(keys.NewStore(app), envBool("AUTH_REQUIRED", true))

	app.OnServe().BindFunc(func(se *pbcore.ServeEvent) error {
		mux := routes{se.Router}
		api.Register(mux, svc, authn)
		web.Register(mux, svc, authn)
		return se.Next()
	})

	if err := app.Start(); err != nil {
		slog.Error("app failed", "err", err)
		os.Exit(1)
	}
}

type routes struct {
	r *router.Router[*pbcore.RequestEvent]
}

func (m routes) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	method, path, _ := strings.Cut(pattern, " ")
	m.r.Route(method, path, apis.WrapStdHandler(logRequests(http.HandlerFunc(h))))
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

func envBool(key string, def bool) bool {
	if v, err := strconv.ParseBool(os.Getenv(key)); err == nil {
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
