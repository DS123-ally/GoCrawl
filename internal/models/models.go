package models

import "time"

// Job is a URL scheduled at a particular link depth.
type Job struct {
	URL          string
	Depth        int
	RedirectHops int
}

// Result is the structured outcome of an attempted URL.
type Result struct {
	URL         string    `json:"url"`
	Depth       int       `json:"depth"`
	Status      int       `json:"status,omitempty"`
	Title       string    `json:"title,omitempty"`
	Text        string    `json:"text,omitempty"`
	Links       []string  `json:"links,omitempty"`
	RedirectURL string    `json:"redirect_url,omitempty"`
	Error       string    `json:"error,omitempty"`
	FetchedAt   time.Time `json:"fetched_at,omitzero"`
	Attempts    int       `json:"attempts,omitempty"`
	FetchTimeMS float64   `json:"fetch_time_ms,omitempty"`
}

// CrawlStats counts final URL outcomes and scheduler duplicates.
// Fetched includes successful redirects. Failed includes RobotsBlocked.
// PeakInFlight includes page attempts and robots.txt requests.
type CrawlStats struct {
	Fetched       int `json:"fetched"`
	Failed        int `json:"failed"`
	Duplicate     int `json:"duplicate"`
	RobotsBlocked int `json:"robots_blocked"`
	PeakInFlight  int `json:"peak_in_flight"`
}
