package core

import "time"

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

type Match struct {
	Domain      string  `json:"domain"`
	Name        string  `json:"name,omitempty"`
	Description string  `json:"description,omitempty"`
	Source      string  `json:"source"`
	Score       float64 `json:"score"`
}

type QueryResult struct {
	Query   string
	Matches []Match
	Result  *Result
	Cached  bool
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
