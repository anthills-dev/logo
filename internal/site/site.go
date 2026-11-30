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

	"anthillslogo/internal/imgmeta"
	"anthillslogo/internal/netx"
)

type Candidate struct {
	URL    string  `json:"url"`
	Rel    string  `json:"rel"`
	Sizes  string  `json:"sizes,omitempty"`
	MIME   string  `json:"mime,omitempty"`
	Width  int     `json:"width,omitempty"`
	Height int     `json:"height,omitempty"`
	Bytes  int     `json:"bytes,omitempty"`
	Score  float64 `json:"score,omitempty"`
	Error  string  `json:"error,omitempty"`
	Data   []byte  `json:"-"`
}

type Result struct {
	Domain     string
	Page       string
	Best       *Candidate
	Candidates []Candidate
	Error      string
	Transient  bool
	FetchedAt  time.Time
}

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

func (f *Finder) Lookup(ctx context.Context, domain string) *Result {
	res := &Result{Domain: domain, FetchedAt: time.Now()}

	page, err := f.fetchPage(ctx, domain)
	if err != nil {
		res.Error = "fetch page: " + err.Error()
		res.Transient = true
		return res
	}
	res.Page = page.URL.String()

	cands := extractIcons(page.Body, page.URL)
	if len(cands) == 0 {
		res.Error = "no icons in html"
		return res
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

func (f *Finder) load(ctx context.Context, c *Candidate) {
	resp, err := f.client.Get(ctx, c.URL, acceptImage)
	if err != nil {
		c.Error = err.Error()
		return
	}
	info, ok := imgmeta.Detect(resp.Body)
	if !ok {
		c.Error = "unsupported image format"
		return
	}
	c.MIME, c.Width, c.Height, c.Bytes = info.MIME, info.Width, info.Height, len(resp.Body)
	c.Data = resp.Body
	c.Score = score(info, c.Rel)
}

func score(info imgmeta.Info, rel string) float64 {
	side, long := min(info.Width, info.Height), max(info.Width, info.Height)
	s := float64(min(side, 512)) * float64(side) / float64(long)
	if rel == "apple-touch-icon" {
		s *= 1.1
	}
	if side < 16 {
		s *= 0.5
	}
	return math.Round(s*100) / 100
}

func extractIcons(body []byte, pageURL *url.URL) []Candidate {
	base := pageURL
	seen := map[string]bool{}
	var out []Candidate

	z := html.NewTokenizer(bytes.NewReader(body))
loop:
	for {
		switch z.Next() {
		case html.ErrorToken:
			break loop
		case html.EndTagToken:
			if t := z.Token(); t.DataAtom == atom.Head {
				break loop
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			switch t.DataAtom {
			case atom.Body:
				break loop
			case atom.Base:
				if u, err := pageURL.Parse(attr(t, "href")); err == nil && attr(t, "href") != "" {
					base = u
				}
			case atom.Link:
				if c, ok := iconCandidate(t, base); ok && !seen[c.URL] {
					seen[c.URL] = true
					out = append(out, c)
				}
			}
		}
	}

	sort.SliceStable(out, func(i, j int) bool { return declaredSize(out[i]) > declaredSize(out[j]) })
	return out
}

func iconCandidate(t html.Token, base *url.URL) (Candidate, bool) {
	rel := iconRel(attr(t, "rel"))
	href := strings.TrimSpace(attr(t, "href"))
	if rel == "" || href == "" || strings.Contains(strings.ToLower(attr(t, "type")), "svg") {
		return Candidate{}, false
	}
	u, err := base.Parse(href)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.HasSuffix(strings.ToLower(u.Path), ".svg") {
		return Candidate{}, false
	}
	u.Fragment = ""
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
