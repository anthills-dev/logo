package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"anthillslogo/internal/logo"
	"anthillslogo/internal/site"
)

type Server struct {
	svc *logo.Service
}

func New(svc *logo.Service) http.Handler {
	s := &Server{svc: svc}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /logo", s.logo)
	mux.HandleFunc("GET /api/logo", s.apiLogo)
	mux.HandleFunc("GET /healthz", s.health)
	return logRequests(mux)
}

type apiLogo struct {
	Href   string `json:"href"`
	Source string `json:"source"`
	Rel    string `json:"rel"`
	MIME   string `json:"mime"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bytes  int    `json:"bytes"`
}

type apiResponse struct {
	Domain     string           `json:"domain"`
	Found      bool             `json:"found"`
	Cached     bool             `json:"cached"`
	Page       string           `json:"page,omitempty"`
	Logo       *apiLogo         `json:"logo,omitempty"`
	Error      string           `json:"error,omitempty"`
	Candidates []site.Candidate `json:"candidates"`
	FetchedAt  time.Time        `json:"fetchedAt"`
}

func (s *Server) logo(w http.ResponseWriter, r *http.Request) {
	domain, status, msg := target(r)
	if status != 0 {
		http.Error(w, msg, status)
		return
	}
	res, cached, err := s.svc.Lookup(r.Context(), domain)
	if err != nil {
		status, msg := lookupError(err)
		http.Error(w, msg, status)
		return
	}
	if res.Best == nil {
		http.Error(w, "logo not found", http.StatusNotFound)
		return
	}
	h := w.Header()
	h.Set("Content-Type", res.Best.MIME)
	h.Set("Content-Length", strconv.Itoa(len(res.Best.Data)))
	h.Set("Cache-Control", "public, max-age=86400")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Logo-Cache", cacheHeader(cached))
	w.Write(res.Best.Data)
}

func (s *Server) apiLogo(w http.ResponseWriter, r *http.Request) {
	domain, status, msg := target(r)
	if status != 0 {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	res, cached, err := s.svc.Lookup(r.Context(), domain)
	if err != nil {
		status, msg := lookupError(err)
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	out := apiResponse{
		Domain:     res.Domain,
		Found:      res.Best != nil,
		Cached:     cached,
		Page:       res.Page,
		Error:      res.Error,
		Candidates: res.Candidates,
		FetchedAt:  res.FetchedAt,
	}
	if out.Candidates == nil {
		out.Candidates = []site.Candidate{}
	}
	if b := res.Best; b != nil {
		out.Logo = &apiLogo{
			Href:   "/logo?domain=" + url.QueryEscape(res.Domain),
			Source: b.URL,
			Rel:    b.Rel,
			MIME:   b.MIME,
			Width:  b.Width,
			Height: b.Height,
			Bytes:  len(b.Data),
		}
	}
	w.Header().Set("X-Logo-Cache", cacheHeader(cached))
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	items, used, max := s.svc.CacheStats()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cache": map[string]int64{"items": int64(items), "bytes": used, "maxBytes": max}})
}

func target(r *http.Request) (domain string, status int, msg string) {
	q := r.URL.Query()
	switch {
	case q.Get("domain") != "":
		return q.Get("domain"), 0, ""
	case q.Get("query") != "":
		return "", http.StatusNotImplemented, "search by query is not implemented yet"
	default:
		return "", http.StatusBadRequest, "domain or query parameter is required"
	}
}

func lookupError(err error) (int, string) {
	if errors.Is(err, logo.ErrBadDomain) {
		return http.StatusBadRequest, err.Error()
	}
	return http.StatusGatewayTimeout, err.Error()
}

func cacheHeader(cached bool) string {
	if cached {
		return "hit"
	}
	return "miss"
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	enc.Encode(v)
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
