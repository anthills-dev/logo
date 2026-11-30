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
}

type handler struct {
	svc Service
}

func Register(mux *http.ServeMux, svc Service) {
	h := &handler{svc: svc}
	mux.HandleFunc("GET /{$}", h.index)
}

type pageData struct {
	Input   string
	Result  *core.Result
	Cached  bool
	Elapsed time.Duration
	Error   string
	Notice  string
}

func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	data := pageData{Input: strings.TrimSpace(r.URL.Query().Get("q"))}

	if data.Input != "" {
		if _, err := core.NormalizeDomain(data.Input); err != nil {
			if strings.Contains(data.Input, ".") {
				data.Error = "Invalid domain: " + data.Input
			} else {
				data.Notice = "Search by name is not supported yet. Enter a domain, e.g. netflix.com."
			}
		} else {
			start := time.Now()
			res, cached, err := h.svc.Lookup(r.Context(), data.Input)
			switch {
			case errors.Is(err, core.ErrBadDomain):
				data.Error = "Invalid domain: " + data.Input
			case err != nil:
				data.Error = "Lookup failed: " + err.Error()
			default:
				data.Result, data.Cached = res, cached
				data.Elapsed = time.Since(start)
			}
		}
	}

	var buf bytes.Buffer
	if err := pageTmpl.Execute(&buf, data); err != nil {
		slog.Error("render page", "err", err)
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}
