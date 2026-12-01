package site

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
)

const acceptManifest = "application/manifest+json,application/json;q=0.9,*/*;q=0.5"

func (f *Finder) manifestIcons(ctx context.Context, manifestURL *url.URL) []Candidate {
	resp, err := f.client.Get(ctx, manifestURL.String(), acceptManifest)
	if err != nil {
		return nil
	}
	var m struct {
		Icons []struct {
			Src     string `json:"src"`
			Sizes   string `json:"sizes"`
			Purpose string `json:"purpose"`
		} `json:"icons"`
	}
	if json.Unmarshal(resp.Body, &m) != nil {
		return nil
	}
	var out []Candidate
	for _, icon := range m.Icons {
		purposes := strings.Fields(strings.ToLower(icon.Purpose))
		if len(purposes) > 0 && !slices.Contains(purposes, "any") && !slices.Contains(purposes, "maskable") {
			continue
		}
		if u, ok := resolveHTTP(resp.URL, icon.Src); ok {
			out = append(out, Candidate{URL: u.String(), Rel: "manifest", Sizes: icon.Sizes})
		}
	}
	return out
}

func ldLogos(data []byte) []string {
	var root any
	if json.Unmarshal(data, &root) != nil {
		return nil
	}
	var out []string
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			if logo, ok := x["logo"]; ok {
				out = append(out, ldURLs(logo)...)
			}
			for k, e := range x {
				if k != "logo" {
					walk(e)
				}
			}
		}
	}
	walk(root)
	return out
}

func ldURLs(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case map[string]any:
		for _, k := range []string{"url", "contentUrl"} {
			if s, ok := x[k].(string); ok {
				return []string{s}
			}
		}
	case []any:
		var out []string
		for _, e := range x {
			out = append(out, ldURLs(e)...)
		}
		return out
	}
	return nil
}

func resolveHTTP(base *url.URL, ref string) (*url.URL, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, false
	}
	u, err := base.Parse(ref)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, false
	}
	u.Fragment = ""
	return u, true
}
