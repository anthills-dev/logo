package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"anthillslogo/internal/auth"
	"anthillslogo/internal/core"
)

type Service interface {
	Lookup(ctx context.Context, domain string) (*core.Result, bool, error)
	LookupQuery(ctx context.Context, query string) (*core.QueryResult, error)
	Image(ctx context.Context, res *core.Result) (*core.Result, []byte, error)
	CacheStats() (items int, used, max int64)
}

type Mux interface {
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
}

type handler struct {
	svc  Service
	auth *auth.Auth
}

func Register(mux Mux, svc Service, a *auth.Auth) {
	h := &handler{svc: svc, auth: a}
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
	Query      string           `json:"query,omitempty"`
	Matches    []core.Match     `json:"matches,omitempty"`
	Domain     string           `json:"domain"`
	Found      bool             `json:"found"`
	Cached     bool             `json:"cached"`
	Page       string           `json:"page,omitempty"`
	Logo       *logoInfo        `json:"logo,omitempty"`
	Error      string           `json:"error,omitempty"`
	Candidates []core.Candidate `json:"candidates"`
	FetchedAt  time.Time        `json:"fetchedAt"`
}

type httpError struct {
	status int
	msg    string
}

func (h *handler) resolve(r *http.Request) (*core.QueryResult, *httpError) {
	if !h.auth.Authorized(r) {
		return nil, &httpError{http.StatusUnauthorized, "invalid or missing API key"}
	}
	q := r.URL.Query()
	switch {
	case q.Get("domain") != "":
		res, cached, err := h.svc.Lookup(r.Context(), q.Get("domain"))
		if err != nil {
			return nil, lookupError(err)
		}
		return &core.QueryResult{Result: res, Cached: cached}, nil
	case q.Get("query") != "":
		qr, err := h.svc.LookupQuery(r.Context(), q.Get("query"))
		if err != nil {
			return nil, lookupError(err)
		}
		if qr.Result == nil {
			return nil, &httpError{http.StatusNotFound, "no matches for query"}
		}
		return qr, nil
	default:
		return nil, &httpError{http.StatusBadRequest, "domain or query parameter is required"}
	}
}

func (h *handler) logo(w http.ResponseWriter, r *http.Request) {
	qr, herr := h.resolve(r)
	if herr != nil {
		http.Error(w, herr.msg, herr.status)
		return
	}
	res, data, err := h.svc.Image(r.Context(), qr.Result)
	if errors.Is(err, core.ErrNoLogo) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	if err != nil {
		herr := lookupError(err)
		http.Error(w, herr.msg, herr.status)
		return
	}
	hdr := w.Header()
	hdr.Set("Content-Type", res.Best.MIME)
	hdr.Set("Content-Length", strconv.Itoa(len(data)))
	hdr.Set("Cache-Control", "public, max-age=86400")
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("X-Logo-Cache", cacheHeader(qr.Cached))
	hdr.Set("X-Logo-Domain", res.Domain)
	w.Write(data)
}

func (h *handler) apiLogo(w http.ResponseWriter, r *http.Request) {
	qr, herr := h.resolve(r)
	if herr != nil {
		writeJSON(w, herr.status, map[string]string{"error": herr.msg})
		return
	}
	res := qr.Result
	out := logoResponse{
		Query:      qr.Query,
		Matches:    qr.Matches,
		Domain:     res.Domain,
		Found:      res.Best != nil,
		Cached:     qr.Cached,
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
			Bytes:  b.Bytes,
		}
	}
	w.Header().Set("X-Logo-Cache", cacheHeader(qr.Cached))
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) health(w http.ResponseWriter, _ *http.Request) {
	items, used, max := h.svc.CacheStats()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cache": map[string]int64{"items": int64(items), "bytes": used, "maxBytes": max}})
}

func lookupError(err error) *httpError {
	switch {
	case errors.Is(err, core.ErrBadDomain), errors.Is(err, core.ErrEmptyQuery):
		return &httpError{http.StatusBadRequest, err.Error()}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return &httpError{http.StatusGatewayTimeout, err.Error()}
	default:
		return &httpError{http.StatusBadGateway, err.Error()}
	}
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
