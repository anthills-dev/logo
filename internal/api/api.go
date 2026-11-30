package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"anthillslogo/internal/core"
)

type Service interface {
	Lookup(ctx context.Context, domain string) (*core.Result, bool, error)
	CacheStats() (items int, used, max int64)
}

type handler struct {
	svc Service
}

func Register(mux *http.ServeMux, svc Service) {
	h := &handler{svc: svc}
	mux.HandleFunc("GET /logo", h.logo)
	mux.HandleFunc("GET /api/logo", h.apiLogo)
	mux.HandleFunc("GET /healthz", h.health)
}

type logoInfo struct {
	Href   string `json:"href"`
	Source string `json:"source"`
	Rel    string `json:"rel"`
	MIME   string `json:"mime"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bytes  int    `json:"bytes"`
}

type logoResponse struct {
	Domain     string           `json:"domain"`
	Found      bool             `json:"found"`
	Cached     bool             `json:"cached"`
	Page       string           `json:"page,omitempty"`
	Logo       *logoInfo        `json:"logo,omitempty"`
	Error      string           `json:"error,omitempty"`
	Candidates []core.Candidate `json:"candidates"`
	FetchedAt  time.Time        `json:"fetchedAt"`
}

func (h *handler) logo(w http.ResponseWriter, r *http.Request) {
	domain, status, msg := target(r)
	if status != 0 {
		http.Error(w, msg, status)
		return
	}
	res, cached, err := h.svc.Lookup(r.Context(), domain)
	if err != nil {
		status, msg := lookupError(err)
		http.Error(w, msg, status)
		return
	}
	if res.Best == nil {
		http.Error(w, "logo not found", http.StatusNotFound)
		return
	}
	hdr := w.Header()
	hdr.Set("Content-Type", res.Best.MIME)
	hdr.Set("Content-Length", strconv.Itoa(len(res.Best.Data)))
	hdr.Set("Cache-Control", "public, max-age=86400")
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("X-Logo-Cache", cacheHeader(cached))
	w.Write(res.Best.Data)
}

func (h *handler) apiLogo(w http.ResponseWriter, r *http.Request) {
	domain, status, msg := target(r)
	if status != 0 {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	res, cached, err := h.svc.Lookup(r.Context(), domain)
	if err != nil {
		status, msg := lookupError(err)
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	out := logoResponse{
		Domain:     res.Domain,
		Found:      res.Best != nil,
		Cached:     cached,
		Page:       res.Page,
		Error:      res.Error,
		Candidates: res.Candidates,
		FetchedAt:  res.FetchedAt,
	}
	if out.Candidates == nil {
		out.Candidates = []core.Candidate{}
	}
	if b := res.Best; b != nil {
		out.Logo = &logoInfo{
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

func (h *handler) health(w http.ResponseWriter, _ *http.Request) {
	items, used, max := h.svc.CacheStats()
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
	if errors.Is(err, core.ErrBadDomain) {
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
