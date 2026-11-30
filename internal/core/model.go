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

type Result struct {
	Domain     string
	Page       string
	Best       *Candidate
	Candidates []Candidate
	Error      string
	Transient  bool
	FetchedAt  time.Time
}
