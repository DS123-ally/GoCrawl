// Package visited tracks unique, normalized URLs reserved for crawling.
package visited

import "sync"

// Set protects URL reservations and the page limit with a single mutex.
type Set struct {
	mu    sync.Mutex
	urls  map[string]struct{}
	limit int
}

// New creates a set that can reserve at most limit distinct URLs.
func New(limit int) *Set {
	return &Set{urls: make(map[string]struct{}), limit: limit}
}

// AddIfNew reserves a normalized URL, returning false if it already exists
// or the page limit has been reached. Checking and inserting are atomic.
func (s *Set) AddIfNew(url string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.urls[url]; exists || len(s.urls) >= s.limit {
		return false
	}
	s.urls[url] = struct{}{}
	return true
}

// Len returns the number of reserved URLs.
func (s *Set) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.urls)
}

// Contains reports whether a normalized URL has already been reserved.
func (s *Set) Contains(url string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, exists := s.urls[url]
	return exists
}

// Mark records normalized URLs as already visited without failing on duplicates.
func (s *Set) Mark(urls []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, u := range urls {
		if u != "" {
			s.urls[u] = struct{}{}
		}
	}
}
