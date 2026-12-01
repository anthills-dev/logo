package core

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/idna"
	"golang.org/x/net/publicsuffix"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"

	"anthillslogo/internal/core/cache"
)

var (
	ErrBadDomain  = errors.New("invalid domain")
	ErrEmptyQuery = errors.New("empty query")
	ErrNoLogo     = errors.New("logo not found")
)

const transientCacheBytes = 4 << 20

type Finder interface {
	Lookup(ctx context.Context, domain string) *Result
	Fetch(ctx context.Context, url string) ([]byte, error)
}

type Resolver interface {
	Resolve(ctx context.Context, query string) ([]Match, error)
}

type Store interface {
	Get(ctx context.Context, domain string) (*Result, bool, error)
	Put(ctx context.Context, r *Result, ttl time.Duration) error
	Delete(ctx context.Context, domain string) error
}

type Config struct {
	ImageCacheBytes int64
	TTL             time.Duration
	NegativeTTL     time.Duration
	ErrorTTL        time.Duration
	LookupTimeout   time.Duration
	QueryCacheBytes int64
	QueryTTL        time.Duration
	QueryCandidates int
}

type Service struct {
	cfg       Config
	finder    Finder
	resolver  Resolver
	store     Store
	transient *cache.LRU[*Result]
	images    *cache.LRU[[]byte]
	queries   *cache.LRU[[]Match]
	flight    singleflight.Group
}

func NewService(cfg Config, finder Finder, resolver Resolver, store Store) *Service {
	return &Service{
		cfg:       cfg,
		finder:    finder,
		resolver:  resolver,
		store:     store,
		transient: cache.New[*Result](transientCacheBytes),
		images:    cache.New[[]byte](cfg.ImageCacheBytes),
		queries:   cache.New[[]Match](cfg.QueryCacheBytes),
	}
}

func (s *Service) Lookup(ctx context.Context, rawDomain string) (res *Result, cached bool, err error) {
	domain, err := NormalizeDomain(rawDomain)
	if err != nil {
		return nil, false, err
	}
	if r, ok := s.transient.Get(domain); ok {
		return r, true, nil
	}
	r, ok, err := s.store.Get(ctx, domain)
	if err != nil {
		slog.Warn("store get", "domain", domain, "err", err)
	}
	if ok {
		return r, true, nil
	}
	r, err = s.refresh(ctx, domain)
	return r, false, err
}

func (s *Service) refresh(ctx context.Context, domain string) (*Result, error) {
	ch := s.flight.DoChan("d:"+domain, func() (any, error) {
		lctx, cancel := context.WithTimeout(context.Background(), s.cfg.LookupTimeout)
		defer cancel()
		r := s.finder.Lookup(lctx, domain)
		if r.Transient {
			s.transient.Set(domain, r, resultSize(r), s.cfg.ErrorTTL)
			return r, nil
		}
		ttl := s.cfg.NegativeTTL
		if r.Best != nil {
			ttl = s.cfg.TTL
			s.images.Set(r.Best.URL, r.Best.Data, int64(len(r.Best.Data)), s.cfg.TTL)
		}
		if err := s.store.Put(lctx, r, ttl); err != nil {
			slog.Warn("store put", "domain", domain, "err", err)
		}
		return r, nil
	})
	select {
	case out := <-ch:
		return out.Val.(*Result), out.Err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Service) Image(ctx context.Context, res *Result) (*Result, []byte, error) {
	if res.Best == nil {
		return res, nil, ErrNoLogo
	}
	if data, ok := s.images.Get(res.Best.URL); ok {
		return res, data, nil
	}
	data, err := s.fetchImage(ctx, res.Best.URL)
	if err == nil {
		return res, data, nil
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}

	slog.Info("cached logo unavailable, refreshing", "domain", res.Domain, "url", res.Best.URL, "err", err)
	if err := s.store.Delete(ctx, res.Domain); err != nil {
		slog.Warn("store delete", "domain", res.Domain, "err", err)
	}
	fresh, err := s.refresh(ctx, res.Domain)
	if err != nil {
		return nil, nil, err
	}
	if fresh.Best == nil {
		return fresh, nil, ErrNoLogo
	}
	return fresh, fresh.Best.Data, nil
}

func (s *Service) fetchImage(ctx context.Context, url string) ([]byte, error) {
	ch := s.flight.DoChan("i:"+url, func() (any, error) {
		lctx, cancel := context.WithTimeout(context.Background(), s.cfg.LookupTimeout)
		defer cancel()
		data, err := s.finder.Fetch(lctx, url)
		if err != nil {
			return nil, err
		}
		s.images.Set(url, data, int64(len(data)), s.cfg.TTL)
		return data, nil
	})
	select {
	case out := <-ch:
		if out.Err != nil {
			return nil, out.Err
		}
		return out.Val.([]byte), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Service) Search(ctx context.Context, rawQuery string) ([]Match, error) {
	query := NormalizeQuery(rawQuery)
	if query == "" {
		return nil, ErrEmptyQuery
	}
	if m, ok := s.queries.Get(query); ok {
		return m, nil
	}
	ch := s.flight.DoChan("q:"+query, func() (any, error) {
		lctx, cancel := context.WithTimeout(context.Background(), s.cfg.LookupTimeout)
		defer cancel()
		m, err := s.resolver.Resolve(lctx, query)
		if err != nil {
			return nil, err
		}
		s.queries.Set(query, m, matchesSize(m), s.cfg.QueryTTL)
		return m, nil
	})
	select {
	case out := <-ch:
		if out.Err != nil {
			return nil, out.Err
		}
		return out.Val.([]Match), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Service) LookupQuery(ctx context.Context, rawQuery string) (*QueryResult, error) {
	matches, err := s.Search(ctx, rawQuery)
	if err != nil {
		return nil, err
	}
	qr := &QueryResult{Query: NormalizeQuery(rawQuery), Matches: matches}
	top := matches[:min(s.cfg.QueryCandidates, len(matches))]
	if len(top) == 0 {
		return qr, nil
	}

	results := make([]*Result, len(top))
	cached := make([]bool, len(top))
	var g errgroup.Group
	for i, m := range top {
		g.Go(func() error {
			results[i], cached[i], _ = s.Lookup(ctx, m.Domain)
			return nil
		})
	}
	g.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	pick, best := -1, 0.0
	for i, r := range results {
		if r == nil {
			continue
		}
		if total := top[i].Score * logoQuality(r.Best); pick < 0 || total > best {
			pick, best = i, total
		}
	}
	if pick >= 0 {
		qr.Result, qr.Cached = results[pick], cached[pick]
	}
	return qr, nil
}

const fullQualitySide = 128

func logoQuality(c *Candidate) float64 {
	if c == nil {
		return 0
	}
	side := min(c.Width, c.Height)
	if side <= 1 {
		return 0
	}
	return min(1, math.Log2(float64(side))/math.Log2(fullQualitySide))
}

func (s *Service) CacheStats() (items int, used, max int64) {
	return s.images.Stats()
}

func resultSize(r *Result) int64 {
	return int64(1024 + 512*len(r.Candidates))
}

func matchesSize(m []Match) int64 {
	return int64(256 + 384*len(m))
}

func NormalizeQuery(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

func NormalizeDomain(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return "", ErrBadDomain
	}
	host, err := idna.Lookup.ToASCII(strings.TrimSuffix(u.Hostname(), "."))
	if err != nil || net.ParseIP(host) != nil {
		return "", ErrBadDomain
	}
	if _, err := publicsuffix.EffectiveTLDPlusOne(host); err != nil {
		return "", ErrBadDomain
	}
	if suffix, icann := publicsuffix.PublicSuffix(host); !icann && !strings.Contains(suffix, ".") {
		return "", ErrBadDomain
	}
	return strings.TrimPrefix(host, "www."), nil
}
