package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"anthillslogo/internal/auth"
	"anthillslogo/internal/core"
)

//go:embed templates/index.html
var templatesFS embed.FS

var pageTmpl = template.Must(template.New("index.html").Funcs(template.FuncMap{
	"kb": func(n int) string {
		if n < 1024 {
			return fmt.Sprintf("%d B", n)
		}
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	},
	"ms": func(d time.Duration) string {
		if d < time.Second {
			return fmt.Sprintf("%d ms", d.Milliseconds())
		}
		return fmt.Sprintf("%.1f s", d.Seconds())
	},
	"format": func(mime string) string {
		f := strings.TrimPrefix(strings.TrimPrefix(mime, "image/"), "x-")
		if f == "icon" {
			f = "ico"
		}
		return strings.ToUpper(f)
	},
}).ParseFS(templatesFS, "templates/index.html"))

type Service interface {
	Lookup(ctx context.Context, domain string) (*core.Result, bool, error)
	LookupQuery(ctx context.Context, query string) (*core.QueryResult, error)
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
	mux.HandleFunc("GET /{$}", h.index)
	mux.HandleFunc("POST /login", h.login)
	mux.HandleFunc("POST /logout", h.logout)
}

type pageData struct {
	Login   bool
	Logout  bool
	Input   string
	Query   string
	Matches []core.Match
	Result  *core.Result
	Cached  bool
	Elapsed time.Duration
	Error   string
	Notice  string
}

func (h *handler) login(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PostFormValue("key"))
	if !h.auth.Check(key) {
		render(w, http.StatusUnauthorized, pageData{Login: true, Error: "Invalid API key"})
		return
	}
	auth.SetCookie(w, r, key)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *handler) logout(w http.ResponseWriter, r *http.Request) {
	auth.ClearCookie(w, r)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	if !h.auth.Authorized(r) {
		render(w, http.StatusOK, pageData{Login: true})
		return
	}
	data := pageData{Logout: h.auth.Required(), Input: strings.TrimSpace(r.URL.Query().Get("q"))}
	start := time.Now()

	switch {
	case data.Input == "":
	case strings.Contains(data.Input, "."):
		res, cached, err := h.svc.Lookup(r.Context(), data.Input)
		switch {
		case errors.Is(err, core.ErrBadDomain):
			data.Error = "Invalid domain: " + data.Input
		case err != nil:
			data.Error = "Lookup failed: " + err.Error()
		default:
			data.Result, data.Cached = res, cached
		}
	default:
		qr, err := h.svc.LookupQuery(r.Context(), data.Input)
		switch {
		case err != nil:
			data.Error = "Search failed: " + err.Error()
		case len(qr.Matches) == 0:
			data.Notice = "No matches for “" + data.Input + "”. Try the site's domain instead."
		default:
			data.Query, data.Matches = qr.Query, qr.Matches
			data.Result, data.Cached = qr.Result, qr.Cached
		}
	}
	data.Elapsed = time.Since(start)
	render(w, http.StatusOK, data)
}

func render(w http.ResponseWriter, status int, data pageData) {
	var buf bytes.Buffer
	if err := pageTmpl.Execute(&buf, data); err != nil {
		slog.Error("render page", "err", err)
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}
