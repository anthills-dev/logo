package auth

import (
	"log/slog"
	"net/http"
	"strings"
	"time"
)

const cookieName = "logo_key"

type Keys interface {
	Valid(key string) (bool, error)
}

type Auth struct {
	keys     Keys
	required bool
}

func New(keys Keys, required bool) *Auth {
	return &Auth{keys: keys, required: required}
}

func (a *Auth) Required() bool {
	return a.required
}

func (a *Auth) Check(key string) bool {
	if !a.required {
		return true
	}
	if key == "" {
		return false
	}
	ok, err := a.keys.Valid(key)
	if err != nil {
		slog.Error("check api key", "err", err)
		return false
	}
	return ok
}

func (a *Auth) Authorized(r *http.Request) bool {
	return a.Check(token(r))
}

func token(r *http.Request) string {
	if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	if t := r.URL.Query().Get("token"); t != "" {
		return t
	}
	if c, err := r.Cookie(cookieName); err == nil {
		return c.Value
	}
	return ""
}

func SetCookie(w http.ResponseWriter, r *http.Request, key string) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    key,
		Path:     "/",
		MaxAge:   int((30 * 24 * time.Hour).Seconds()),
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func ClearCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
