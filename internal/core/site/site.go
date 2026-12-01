package site

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/sync/errgroup"

	"anthillslogo/internal/core"
	"anthillslogo/internal/core/imgmeta"
	"anthillslogo/internal/core/netx"
)

type Candidate = core.Candidate

type Finder struct {
	client        *netx.Client
	maxCandidates int
	parallelism   int
}

func NewFinder(client *netx.Client, maxCandidates, parallelism int) *Finder {
	return &Finder{client: client, maxCandidates: maxCandidates, parallelism: parallelism}
}

const (
	acceptHTML  = "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8"
	acceptImage = "image/webp,image/png,image/*;q=0.8,*/*;q=0.5"
)

func (f *Finder) Lookup(ctx context.Context, domain string) *core.Result {
	res := &core.Result{Domain: domain, FetchedAt: time.Now()}

	page, err := f.fetchPage(ctx, domain)
	if err != nil {
		res.Error = "fetch page: " + err.Error()
		res.Transient = true
		return res
	}
	res.Page = page.URL.String()

	refs := parsePage(page.Body, page.URL)
	cands := refs.icons
	if refs.manifest != nil {
		cands = append(cands, f.manifestIcons(ctx, refs.manifest)...)
	}
	cands = append(cands, refs.logos...)
	seen := map[string]bool{}
	cands = slices.DeleteFunc(cands, func(c Candidate) bool {
		dup := seen[c.URL]
		seen[c.URL] = true
		return dup
	})
	sort.SliceStable(cands, func(i, j int) bool { return declaredSize(cands[i]) > declaredSize(cands[j]) })
	if len(cands) == 0 {
		cands = []Candidate{{URL: page.URL.ResolveReference(&url.URL{Path: "/favicon.ico"}).String(), Rel: "favicon.ico"}}
	}
	if len(cands) > f.maxCandidates {
		cands = cands[:f.maxCandidates]
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(f.parallelism)
	for i := range cands {
		g.Go(func() error {
			f.load(gctx, &cands[i])
			return nil
		})
	}
	g.Wait()

	sort.SliceStable(cands, func(i, j int) bool { return cands[i].Score > cands[j].Score })
	if cands[0].Error == "" && cands[0].Data != nil {
		best := cands[0]
		res.Best = &best
	} else {
		res.Error = "no usable icons"
	}
	for i := range cands {
		cands[i].Data = nil
	}
	res.Candidates = cands
	return res
}

func (f *Finder) fetchPage(ctx context.Context, domain string) (*netx.Response, error) {
	urls := []string{"https://" + domain + "/", "https://www." + domain + "/", "http://" + domain + "/"}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		once   sync.Once
		winner *netx.Response
		errs   = make([]error, len(urls))
		g      errgroup.Group
	)
	for i, u := range urls {
		g.Go(func() error {
			resp, err := f.client.Get(ctx, u, acceptHTML)
			if err != nil {
				errs[i] = err
				return nil
			}
			once.Do(func() {
				winner = resp
				cancel()
			})
			return nil
		})
	}
	g.Wait()

	if winner != nil {
		return winner, nil
	}
	return nil, errors.Join(errs...)
}

func (f *Finder) Fetch(ctx context.Context, url string) ([]byte, error) {
	resp, err := f.client.Get(ctx, url, acceptImage)
	if err != nil {
		return nil, err
	}
	data, _, ok := imgmeta.Normalize(resp.Body)
	if !ok {
		return nil, errors.New("unsupported image format")
	}
	return data, nil
}

func (f *Finder) load(ctx context.Context, c *Candidate) {
	resp, err := f.client.Get(ctx, c.URL, acceptImage)
	if err != nil {
		c.Error = err.Error()
		return
	}
	data, info, ok := imgmeta.Normalize(resp.Body)
	if !ok {
		c.Error = "unsupported image format"
		return
	}
	c.MIME, c.Width, c.Height, c.Bytes = info.MIME, info.Width, info.Height, len(data)
	c.Data = data
	c.Score = score(info, c.Rel)
}

func score(info imgmeta.Info, rel string) float64 {
	side, long := min(info.Width, info.Height), max(info.Width, info.Height)
	s := float64(min(side, 512)) * float64(side) / float64(long)
	if rel == "apple-touch-icon" || rel == "manifest" {
		s *= 1.1
	}
	if side < 16 {
		s *= 0.5
	}
	if info.Vector {
		s *= 0.6
	}
	return math.Round(s*100) / 100
}

type pageRefs struct {
	icons    []Candidate
	manifest *url.URL
	logos    []Candidate
}

func parsePage(body []byte, pageURL *url.URL) pageRefs {
	base := pageURL
	inHead := true
	var refs pageRefs

	z := html.NewTokenizer(bytes.NewReader(body))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return refs
		case html.EndTagToken:
			if z.Token().DataAtom == atom.Head {
				inHead = false
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			switch t.DataAtom {
			case atom.Body:
				inHead = false
			case atom.Base:
				if u, ok := resolveHTTP(pageURL, attr(t, "href")); ok && inHead {
					base = u
				}
			case atom.Link:
				if !inHead {
					continue
				}
				if slices.Contains(strings.Fields(strings.ToLower(attr(t, "rel"))), "manifest") {
					if u, ok := resolveHTTP(base, attr(t, "href")); ok && refs.manifest == nil {
						refs.manifest = u
					}
				} else if c, ok := iconCandidate(t, base); ok {
					refs.icons = append(refs.icons, c)
				}
			case atom.Script:
				if !strings.EqualFold(strings.TrimSpace(attr(t, "type")), "application/ld+json") || z.Next() != html.TextToken {
					continue
				}
				for _, s := range ldLogos(z.Text()) {
					if u, ok := resolveHTTP(base, s); ok {
						refs.logos = append(refs.logos, Candidate{URL: u.String(), Rel: "ld-logo"})
					}
				}
			}
		}
	}
}

func iconCandidate(t html.Token, base *url.URL) (Candidate, bool) {
	rel := iconRel(attr(t, "rel"))
	if rel == "" {
		return Candidate{}, false
	}
	u, ok := resolveHTTP(base, attr(t, "href"))
	if !ok {
		return Candidate{}, false
	}
	return Candidate{URL: u.String(), Rel: rel, Sizes: attr(t, "sizes")}, true
}

func attr(t html.Token, key string) string {
	for _, a := range t.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func iconRel(rel string) string {
	tokens := strings.Fields(strings.ToLower(rel))
	for _, t := range tokens {
		if t == "apple-touch-icon" || t == "apple-touch-icon-precomposed" {
			return "apple-touch-icon"
		}
	}
	if slices.Contains(tokens, "icon") {
		return "icon"
	}
	return ""
}

func declaredSize(c Candidate) int {
	best := 0
	for s := range strings.FieldsSeq(strings.ToLower(c.Sizes)) {
		w, _, ok := strings.Cut(s, "x")
		if !ok {
			continue
		}
		if n, err := strconv.Atoi(w); err == nil {
			best = max(best, n)
		}
	}
	if best == 0 && c.Rel == "apple-touch-icon" {
		best = 180
	}
	return best
}
