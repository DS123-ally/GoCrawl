package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCrawlRespectsRobotsDedupAndLimit(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprint(w, "User-agent: *\nDisallow: /private\n")
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>Home</title><a href="/a#one">A</a><a href="/a#two">Again</a><a href="/private">Private</a>`)
		case "/a":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>A</title><a href="/">Home</a>`)
		}
	}))
	defer server.Close()
	var out bytes.Buffer
	count, err := run(context.Background(), []string{server.URL}, 3, 3, 2, 0, 5*time.Second, "GoCrawlTest", json.NewEncoder(&out))
	if err != nil || count != 3 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if hits["/"] != 1 || hits["/a"] != 1 || hits["/private"] != 0 || hits["/robots.txt"] != 1 {
		t.Fatalf("unexpected requests: %v", hits)
	}
	if !strings.Contains(out.String(), "blocked by robots.txt") || !strings.Contains(out.String(), `"title":"Home"`) {
		t.Fatalf("unexpected output: %s", out.String())
	}
	if strings.Contains(out.String(), "0001-01-01T00:00:00Z") {
		t.Fatalf("unfetched pages must not contain a zero fetch timestamp: %s", out.String())
	}
}

func TestRedirectsReturnToScheduler(t *testing.T) {
	var allowedHits, blockedHits, externalHits atomic.Int32
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		externalHits.Add(1)
	}))
	defer external.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprint(w, "User-agent: *\nDisallow: /blocked\n")
		case "/allowed-redirect":
			http.Redirect(w, r, "/allowed", 302)
		case "/redirect-blocked":
			http.Redirect(w, r, "/blocked", 302)
		case "/external-redirect":
			http.Redirect(w, r, external.URL, 302)
		case "/allowed":
			allowedHits.Add(1)
		case "/blocked":
			blockedHits.Add(1)
		}
	}))
	defer server.Close()
	var out bytes.Buffer
	count, err := run(context.Background(), []string{server.URL + "/allowed-redirect", server.URL + "/redirect-blocked", server.URL + "/external-redirect"}, 3, 5, 0, 0, 5*time.Second, "GoCrawlTest", json.NewEncoder(&out))
	if err != nil || count != 5 || allowedHits.Load() != 1 || blockedHits.Load() != 0 || externalHits.Load() != 0 {
		t.Fatalf("count=%d err=%v allowed=%d blocked=%d external=%d", count, err, allowedHits.Load(), blockedHits.Load(), externalHits.Load())
	}
	for _, want := range []string{"redirect_url", "blocked by robots.txt", "redirect outside seed hosts"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %s", want, out.String())
		}
	}
}
