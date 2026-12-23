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
	Links       []string  `json:"links,omitempty"`
	RedirectURL string    `json:"redirect_url,omitempty"`
	Error       string    `json:"error,omitempty"`
	FetchedAt   time.Time `json:"fetched_at,omitempty"`
}

// CrawlStats defines the counters for crawl reporting.
type CrawlStats struct {
	Fetched       int `json:"fetched"`
	Failed        int `json:"failed"`
	Duplicate     int `json:"duplicate"`
	RobotsBlocked int `json:"robots_blocked"`
	PeakInFlight  int `json:"peak_in_flight"`
}
