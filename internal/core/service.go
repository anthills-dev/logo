package core

import (
	"context"
	"errors"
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
)

type Finder interface {
	Lookup(ctx context.Context, domain string) *Result
}

type Resolver interface {
	Resolve(ctx context.Context, query string) ([]Match, error)
}

type Config struct {
	CacheBytes      int64
	TTL             time.Duration
	NegativeTTL     time.Duration
	ErrorTTL        time.Duration
	LookupTimeout   time.Duration
	QueryCacheBytes int64
	QueryTTL        time.Duration
	QueryCandidates int
}

type Service struct {
	cfg      Config
	finder   Finder
	resolver Resolver
	cache    *cache.LRU[*Result]
	queries  *cache.LRU[[]Match]
	flight   singleflight.Group
}

func NewService(cfg Config, finder Finder, resolver Resolver) *Service {
	return &Service{
		cfg:      cfg,
		finder:   finder,
		resolver: resolver,
		cache:    cache.New[*Result](cfg.CacheBytes),
		queries:  cache.New[[]Match](cfg.QueryCacheBytes),
	}
}

func (s *Service) Lookup(ctx context.Context, rawDomain string) (res *Result, cached bool, err error) {
	domain, err := NormalizeDomain(rawDomain)
	if err != nil {
		return nil, false, err
	}
	if r, ok := s.cache.Get(domain); ok {
		return r, true, nil
	}
	ch := s.flight.DoChan("d:"+domain, func() (any, error) {
		lctx, cancel := context.WithTimeout(context.Background(), s.cfg.LookupTimeout)
		defer cancel()
		r := s.finder.Lookup(lctx, domain)
		s.cache.Set(domain, r, resultSize(r), s.ttl(r))
		return r, nil
	})
	select {
	case out := <-ch:
		return out.Val.(*Result), false, out.Err
	case <-ctx.Done():
		return nil, false, ctx.Err()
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

	pick := -1
	for i, r := range results {
		if r != nil && r.Best != nil {
			pick = i
			break
		}
		if r != nil && pick < 0 {
			pick = i
		}
	}
	if pick >= 0 {
		qr.Result, qr.Cached = results[pick], cached[pick]
	}
	return qr, nil
}

func (s *Service) CacheStats() (items int, used, max int64) {
	return s.cache.Stats()
}

func (s *Service) ttl(r *Result) time.Duration {
	switch {
	case r.Best != nil:
		return s.cfg.TTL
	case r.Transient:
		return s.cfg.ErrorTTL
	default:
		return s.cfg.NegativeTTL
	}
}

func resultSize(r *Result) int64 {
	size := int64(1024 + 512*len(r.Candidates))
	if r.Best != nil {
		size += int64(len(r.Best.Data))
	}
	return size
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
