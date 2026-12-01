package resolve

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/shared"
	"golang.org/x/net/publicsuffix"
	"golang.org/x/sync/errgroup"

	"anthillslogo/internal/core"
)

const maxLLMMatches = 10

type Config struct {
	TLDs       []string
	BaseURL    string
	APIKey     string
	Models     []string
	Timeout    time.Duration
	DNSTimeout time.Duration
	MaxResults int
}

type Resolver struct {
	cfg    Config
	client openai.Client
	dns    *net.Resolver
}

func New(cfg Config) *Resolver {
	client := openai.NewClient(
		option.WithBaseURL(cfg.BaseURL),
		option.WithAPIKey(cfg.APIKey),
		option.WithRequestTimeout(cfg.Timeout),
	)
	return &Resolver{cfg: cfg, client: client, dns: net.DefaultResolver}
}

func (r *Resolver) Resolve(ctx context.Context, query string) ([]core.Match, error) {
	var (
		llm     []core.Match
		llmErr  error
		guesses []string
		g       errgroup.Group
	)
	g.Go(func() error {
		llm, llmErr = r.askLLM(ctx, query)
		return nil
	})
	g.Go(func() error {
		guesses = r.guess(ctx, query)
		return nil
	})
	g.Wait()

	matches := map[string]*core.Match{}
	add := func(m core.Match) {
		cur, ok := matches[m.Domain]
		if !ok {
			matches[m.Domain] = &m
			return
		}
		if m.Score > cur.Score {
			cur.Score, cur.Source = m.Score, m.Source
		}
		cur.Name = cmp.Or(cur.Name, m.Name)
		cur.Description = cmp.Or(cur.Description, m.Description)
	}

	for _, m := range llm {
		add(m)
	}
	for _, d := range guesses {
		add(core.Match{Domain: d, Source: "guess", Score: 0.2})
	}

	out := make([]core.Match, 0, len(matches))
	for _, m := range matches {
		m.Score = math.Round(m.Score*100) / 100
		out = append(out, *m)
	}
	slices.SortStableFunc(out, func(a, b core.Match) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.Domain, b.Domain))
	})
	if len(out) > r.cfg.MaxResults {
		out = out[:r.cfg.MaxResults]
	}
	if len(out) == 0 && llmErr != nil {
		return nil, llmErr
	}
	return out, nil
}

const minConfidence = 0.6

var systemPrompt = `You map a brand, company, store, product or service name to its official website domain.

The query may be in any language and may contain typos, transliteration, abbreviations or extra words.
Words like "Shop", "Store", "Delivery", "Restaurant", "Bar", "ATM" describe the category and are not part of the brand name.

First classify the query:
- "brand": a company, chain, store, bank, service, product or public institution that you know has its own website.
- "person": a private person's name.
- "generic": a description of a place or thing, not a specific business (e.g. "Turkish kebab", "WC", "Parking").
- "unknown": anything else, including small local businesses you do not know.

Only for "brand", list its official domains: the main website, country-specific sites and alternative domains, ` + fmt.Sprintf("up to %d, most likely first.", maxLLMMatches) + `
Give each domain a confidence from 0 to 1 that it is the official site of exactly this brand.
Never guess a domain from the words of the query. If you are not sure the brand exists and owns the domain, return no matches. A missing answer is much better than a wrong one.

Reply with JSON only, no prose:
{"kind":"brand","matches":[{"domain":"example.com","name":"Example","description":"one short sentence","confidence":0.9}]}

Examples:
"Lidl Shop" -> {"kind":"brand","matches":[{"domain":"lidl.cz","name":"Lidl","description":"Discount supermarket chain.","confidence":0.95},{"domain":"lidl.com","name":"Lidl","description":"Discount supermarket chain.","confidence":0.9}]}
"ATM CSAS" -> {"kind":"brand","matches":[{"domain":"csas.cz","name":"Česká spořitelna","description":"Czech retail bank.","confidence":0.9}]}
"John Smith" -> {"kind":"person","matches":[]}
"Turecký kebab" -> {"kind":"generic","matches":[]}
"Pekarna U Nadrazi" -> {"kind":"unknown","matches":[]}`

func (r *Resolver) askLLM(ctx context.Context, query string) ([]core.Match, error) {
	opts := []option.RequestOption{}
	if len(r.cfg.Models) > 1 {
		opts = append(opts, option.WithJSONSet("models", r.cfg.Models))
	}
	resp, err := r.client.Chat.Completions.New(ctx, openai.ChatCompletionNewParams{
		Model: r.cfg.Models[0],
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.SystemMessage(systemPrompt),
			openai.UserMessage(query),
		},
		ResponseFormat: openai.ChatCompletionNewParamsResponseFormatUnion{
			OfJSONObject: &shared.ResponseFormatJSONObjectParam{},
		},
		Temperature: openai.Float(0),
		Seed:        openai.Int(0),
	}, opts...)
	if err != nil {
		return nil, fmt.Errorf("llm: %w", err)
	}
	if len(resp.Choices) == 0 {
		return nil, errors.New("llm: empty response")
	}

	var parsed struct {
		Kind    string `json:"kind"`
		Matches []struct {
			Domain      string  `json:"domain"`
			Name        string  `json:"name"`
			Description string  `json:"description"`
			Confidence  float64 `json:"confidence"`
		} `json:"matches"`
	}
	content := resp.Choices[0].Message.Content
	start, end := strings.Index(content, "{"), strings.LastIndex(content, "}")
	if start < 0 || end < start {
		return nil, fmt.Errorf("llm: no json in response %q", content)
	}
	if err := json.Unmarshal([]byte(content[start:end+1]), &parsed); err != nil {
		return nil, fmt.Errorf("llm: bad json: %w", err)
	}
	if parsed.Kind != "brand" {
		return nil, nil
	}

	var cands []core.Match
	seen := map[string]bool{}
	for _, m := range parsed.Matches {
		d, err := core.NormalizeDomain(m.Domain)
		if err != nil || seen[d] || m.Confidence < minConfidence {
			continue
		}
		seen[d] = true
		cands = append(cands, core.Match{
			Domain:      d,
			Name:        strings.TrimSpace(m.Name),
			Description: strings.TrimSpace(m.Description),
			Source:      "llm",
			Score:       min(m.Confidence, 1),
		})
		if len(cands) == maxLLMMatches {
			break
		}
	}

	for i, c := range slices.Clone(cands) {
		label := brandLabel(c.Domain)
		if label == "" {
			continue
		}
		for _, tld := range r.cfg.TLDs {
			d := label + "." + tld
			if seen[d] {
				continue
			}
			seen[d] = true
			cands = append(cands, core.Match{
				Domain: d,
				Name:   c.Name,
				Source: "llm-tld",
				Score:  0.4 - 0.02*float64(i),
			})
		}
	}

	dctx, cancel := context.WithTimeout(ctx, r.cfg.DNSTimeout)
	defer cancel()
	ok := make([]bool, len(cands))
	var g errgroup.Group
	for i, c := range cands {
		g.Go(func() error {
			ok[i] = r.resolves(dctx, c.Domain)
			return nil
		})
	}
	g.Wait()

	out := cands[:0]
	for i, c := range cands {
		if ok[i] {
			out = append(out, c)
		}
	}
	return out, nil
}

func brandLabel(domain string) string {
	etld1, err := publicsuffix.EffectiveTLDPlusOne(domain)
	if err != nil {
		return ""
	}
	suffix, _ := publicsuffix.PublicSuffix(etld1)
	return strings.TrimSuffix(etld1, "."+suffix)
}

func (r *Resolver) resolves(ctx context.Context, domain string) bool {
	addrs, err := r.dns.LookupHost(ctx, domain)
	return err == nil && len(addrs) > 0
}

func (r *Resolver) guess(ctx context.Context, query string) []string {
	if strings.Contains(query, " ") {
		return nil
	}
	slug := transliterate(query)
	if len(slug) < 2 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.DNSTimeout)
	defer cancel()

	found := make([]string, len(r.cfg.TLDs))
	var g errgroup.Group
	for i, tld := range r.cfg.TLDs {
		g.Go(func() error {
			if d := slug + "." + tld; r.resolves(ctx, d) {
				found[i] = d
			}
			return nil
		})
	}
	g.Wait()
	return slices.DeleteFunc(found, func(s string) bool { return s == "" })
}

var translit = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "h", 'ґ': "g", 'д': "d", 'е': "e", 'є': "ye", 'ё': "yo",
	'ж': "zh", 'з': "z", 'и': "y", 'і': "i", 'ї': "yi", 'й': "y", 'к': "k", 'л': "l", 'м': "m",
	'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u", 'ф': "f", 'х': "kh",
	'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "shch", 'ь': "", 'ъ': "", 'ы': "y", 'э': "e",
	'ю': "yu", 'я': "ya",
}

func transliterate(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		default:
			if t, ok := translit[r]; ok {
				b.WriteString(t)
			}
		}
	}
	return strings.Trim(b.String(), "-")
}
