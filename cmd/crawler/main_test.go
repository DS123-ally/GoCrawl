package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DS123-ally/GoCrawl/internal/config"
	"github.com/DS123-ally/GoCrawl/internal/fetcher"
	"github.com/DS123-ally/GoCrawl/internal/logger"
	"github.com/DS123-ally/GoCrawl/internal/output"
	"github.com/DS123-ally/GoCrawl/internal/urlfilter"
	"golang.org/x/time/rate"
)

func TestCrawlJSONOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			fmt.Fprint(w, "User-agent: *\nDisallow:\n")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<title>Saved</title>")
	}))
	defer server.Close()
	var file bytes.Buffer
	enc, err := output.New(&file, nil, "json")
	if err != nil {
		t.Fatal(err)
	}
	count, err := run(ctx, []string{server.URL}, 2, 1, 0, 0, 5*time.Second, "GoCrawlTest", enc, 0)
	if err != nil || count != 1 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}
	var results []page
	if err := json.Unmarshal(file.Bytes(), &results); err != nil || len(results) != 1 || results[0].Title != "Saved" {
		t.Fatalf("JSON=%s err=%v", file.String(), err)
	}
}

func TestCrawlStatistics(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprint(w, "User-agent: *\nDisallow: /private\n")
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<a href="/ok">ok</a><a href="/ok#duplicate">again</a><a href="/private">blocked</a><a href="/missing">missing</a><a href="/redirect">redirect</a><a href="/">home</a>`)
		case "/ok":
			fmt.Fprint(w, "ok")
		case "/redirect":
			http.Redirect(w, r, "/ok", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	for _, tc := range []struct {
		name       string
		limit      int
		count      int
		fetched    int
		failed     int
		blocked    int
		duplicates int
	}{
		{"complete", 10, 5, 3, 2, 1, 4},
		{"page cap", 1, 1, 1, 0, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var out bytes.Buffer
			count, stats, err := runWithStats(ctx, []string{server.URL, server.URL + "/#duplicate"}, 3, tc.limit, 2, 0, 5*time.Second, "GoCrawlTest", json.NewEncoder(&out), 0, urlfilter.Filter{})
			if err != nil || count != tc.count || stats.Fetched != tc.fetched || stats.Failed != tc.failed ||
				stats.RobotsBlocked != tc.blocked || stats.Duplicate != tc.duplicates ||
				stats.PeakInFlight < 1 || stats.PeakInFlight > 3 || stats.Fetched+stats.Failed != count {
				t.Fatalf("count=%d stats=%+v err=%v", count, stats, err)
			}
			if lines := bytes.Count(out.Bytes(), []byte("\n")); lines != count {
				t.Fatalf("records=%d count=%d", lines, count)
			}
		})
	}
}

func TestCrawlCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var started, stopped atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			fmt.Fprint(w, "User-agent: *\nDisallow:\n")
			return
		}
		if started.Add(1) == 2 {
			cancel()
		}
		<-r.Context().Done()
		stopped.Add(1)
	}))
	defer server.Close()
	seeds := make([]string, 20)
	for i := range seeds {
		seeds[i] = fmt.Sprintf("%s/page/%d", server.URL, i)
	}
	var out bytes.Buffer
	count, stats, err := runWithStats(ctx, seeds, 2, 20, 3, 0, 5*time.Second, "GoCrawlTest", json.NewEncoder(&out), 0, urlfilter.Filter{})
	if stats.Failed != count || stats.Fetched != 0 || stats.RobotsBlocked != 0 || stats.PeakInFlight != 2 {
		t.Fatalf("unexpected cancellation statistics: %+v", stats)
	}
	if !errors.Is(err, context.Canceled) || started.Load() != 2 {
		t.Fatalf("err=%v started=%d, want cancellation after two requests", err, started.Load())
	}
	decoder := json.NewDecoder(&out)
	seen := make(map[string]bool)
	for {
		var result page
		if err := decoder.Decode(&result); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if seen[result.URL] || !strings.Contains(result.Error, "context canceled") {
			t.Fatalf("unexpected cancellation result: %+v", result)
		}
		seen[result.URL] = true
	}
	if len(seen) != count || count < 2 || count > 4 {
		t.Fatalf("records=%d count=%d, want one result per submitted job (2 to 4)", len(seen), count)
	}
	server.Close()
	if stopped.Load() != 2 {
		t.Fatalf("canceled HTTP handlers=%d, want 2", stopped.Load())
	}
}

func TestCrawlRetries(t *testing.T) {
	var rulesHits, pageHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			if rulesHits.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			fmt.Fprint(w, "User-agent: *\nDisallow:\n")
			return
		}
		if pageHits.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<title>Recovered</title>")
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var out bytes.Buffer
	count, stats, err := runWithStats(ctx, []string{server.URL}, 2, 1, 0, 0, 5*time.Second, "GoCrawlTest", json.NewEncoder(&out), 1, urlfilter.Filter{})
	if stats.Fetched != 1 || stats.Failed != 0 || stats.Duplicate != 0 || stats.PeakInFlight != 1 {
		t.Fatalf("retries must count one successful result: %+v", stats)
	}
	var result page
	decodeErr := json.NewDecoder(&out).Decode(&result)
	if err != nil || decodeErr != nil || count != 1 || result.Status != 200 || result.Title != "Recovered" ||
		result.Error != "" || rulesHits.Load() != 2 || pageHits.Load() != 2 || result.Attempts != 2 || result.FetchTimeMS < 0 {
		t.Fatalf("count=%d err=%v decodeErr=%v result=%+v rules=%d pages=%d", count, err, decodeErr, result, rulesHits.Load(), pageHits.Load())
	}
}

type failingWriter struct {
	err error
}

func (w failingWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func TestCrawlStopsOnOutputFailure(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			fmt.Fprint(w, "User-agent: *\nDisallow:\n")
			return
		}
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<a href="/child">child</a>`)
	}))
	defer server.Close()
	writeErr := errors.New("output unavailable")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	count, err := run(ctx, []string{server.URL}, 2, 100, 3, 0, 5*time.Second, "GoCrawlTest", json.NewEncoder(failingWriter{err: writeErr}), 0)
	if !errors.Is(err, writeErr) || count != 1 || hits.Load() != 1 {
		t.Fatalf("count=%d hits=%d err=%v, want one page and output error", count, hits.Load(), err)
	}
}

func TestOriginDelay(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "User-agent: *\nCrawl-delay: 2\n\nUser-agent: GoCrawl\nCrawl-delay: 0.5\n")
	}))
	defer server.Close()
	u, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		agent string
		delay time.Duration
		want  time.Duration
	}{
		{"GoCrawl/0.1", 0, 500 * time.Millisecond},
		{"GoCrawl/0.1", time.Second, time.Second},
		{"OtherBot", time.Second, 2 * time.Second},
	} {
		c := &pageFetcher{agent: tc.agent, delay: tc.delay, hosts: make(map[string]*hostState), client: fetcher.New(5*time.Second, tc.agent)}
		state := c.host(context.Background(), u)
		if state.err != nil {
			t.Fatal(state.err)
		}
		if state.limiter.Limit() != rate.Every(tc.want) || state.limiter.Burst() != 1 {
			t.Errorf("agent=%s delay=%v: got %v requests/s, burst=%d, want one request every %v", tc.agent, tc.delay, state.limiter.Limit(), state.limiter.Burst(), tc.want)
		}
	}
}

func TestOriginDelayDeadline(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			fmt.Fprint(w, "User-agent: *\nCrawl-delay: 60\n")
			return
		}
		hits.Add(1)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	count, err := run(ctx, []string{server.URL, server.URL + "/second"}, 2, 2, 0, 0, 5*time.Second, "GoCrawlTest", json.NewEncoder(&out), 0)
	if err != nil || count != 2 || hits.Load() != 1 || !strings.Contains(out.String(), "context deadline") {
		t.Fatalf("count=%d hits=%d err=%v output=%s", count, hits.Load(), err, out.String())
	}
}

func TestDynamicScheduler(t *testing.T) {
	const workers = 5
	const branches = 20
	const leaves = 100

	for _, tc := range []struct {
		name     string
		maxPages int
		maxDepth int
		want     int
	}{
		{name: "cyclic graph", maxPages: 200, maxDepth: 10, want: 1 + branches + leaves},
		{name: "page limit", maxPages: 50, maxDepth: 10, want: 50},
		{name: "depth limit", maxPages: 200, maxDepth: 1, want: 1 + branches},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			hits := make(map[string]int)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/robots.txt" {
					fmt.Fprint(w, "User-agent: *\nDisallow:\n")
					return
				}
				mu.Lock()
				hits[r.URL.Path]++
				mu.Unlock()
				w.Header().Set("Content-Type", "text/html")
				switch {
				case r.URL.Path == "/":
					for i := 0; i < branches; i++ {
						fmt.Fprintf(w, `<a href="/branch/%d">branch</a>`, i)
					}
				case strings.HasPrefix(r.URL.Path, "/branch/"):
					fmt.Fprint(w, `<a href="/#cycle">root</a>`)
					for i := 0; i < leaves; i++ {
						fmt.Fprintf(w, `<a href="/leaf/%d">leaf</a><a href="/leaf/%d#duplicate">duplicate</a>`, i, i)
					}
				case strings.HasPrefix(r.URL.Path, "/leaf/"):
					fmt.Fprint(w, `<a href="/">root</a><a href="/branch/0">branch</a>`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			var out bytes.Buffer
			count, err := run(ctx, []string{server.URL, server.URL + "/#duplicate"}, workers, tc.maxPages, tc.maxDepth, 0, 5*time.Second, "GoCrawlTest", json.NewEncoder(&out), 0)
			if err != nil || count != tc.want {
				t.Fatalf("count=%d err=%v, want %d completed pages", count, err, tc.want)
			}

			seen := make(map[string]bool)
			decoder := json.NewDecoder(&out)
			for {
				var result page
				if err := decoder.Decode(&result); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				path := strings.TrimPrefix(result.URL, server.URL)
				if seen[path] || result.Error != "" || result.Status != http.StatusOK || result.Depth > tc.maxDepth {
					t.Fatalf("unexpected result: %+v", result)
				}
				seen[path] = true
			}
			mu.Lock()
			defer mu.Unlock()
			if len(seen) != tc.want || len(hits) != tc.want {
				t.Fatalf("unique results=%d unique requests=%d, want %d each", len(seen), len(hits), tc.want)
			}
			for path, requests := range hits {
				if requests != 1 || !seen[path] {
					t.Errorf("path %s requested %d times, result recorded=%t", path, requests, seen[path])
				}
			}
			t.Logf("workers=%d completed=%d unique requests=%d", workers, count, len(hits))
		})
	}
}

func TestSchedulerUsesShortestDepth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprint(w, "User-agent: *\nDisallow:\n")
		case "/":
			fmt.Fprint(w, `<a href="/fast">fast</a><a href="/slow">slow</a><a href="/redirect">redirect</a>`)
		case "/fast":
			fmt.Fprint(w, `<a href="/middle">middle</a><a href="/target">target</a>`)
		case "/slow":
			time.Sleep(100 * time.Millisecond)
			fmt.Fprint(w, `<a href="/shared">shared</a>`)
		case "/middle":
			fmt.Fprint(w, `<a href="/shared">shared</a>`)
		case "/shared":
			fmt.Fprint(w, `<a href="/final">final</a>`)
		case "/redirect":
			time.Sleep(100 * time.Millisecond)
			http.Redirect(w, r, "/target", http.StatusFound)
		case "/target", "/final":
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var out bytes.Buffer
	count, err := run(ctx, []string{server.URL}, 5, 100, 3, 0, 5*time.Second, "GoCrawlTest", json.NewEncoder(&out), 0)
	if err != nil || count != 8 {
		t.Fatalf("count=%d err=%v, want 8 completed pages", count, err)
	}
	want := map[string]int{
		"/": 0, "/fast": 1, "/slow": 1, "/redirect": 1,
		"/target": 1, "/middle": 2, "/shared": 2, "/final": 3,
	}
	decoder := json.NewDecoder(&out)
	for {
		var result page
		if err := decoder.Decode(&result); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		path := strings.TrimPrefix(result.URL, server.URL)
		depth, exists := want[path]
		if !exists || result.Depth != depth || result.Error != "" {
			t.Fatalf("unexpected result: %+v, expected depth=%d", result, depth)
		}
		delete(want, path)
	}
	if len(want) != 0 {
		t.Fatalf("missing pages: %v", want)
	}
}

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
	count, err := run(context.Background(), []string{server.URL}, 3, 3, 2, 0, 5*time.Second, "GoCrawlTest", json.NewEncoder(&out), 0)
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

func TestRobotsPerOrigin(t *testing.T) {
	var lookups, rulesHits, blockedHits atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			if lookups.Add(1) == 1 {
				close(started)
			}
			select {
			case <-release:
				http.Redirect(w, r, "/rules", http.StatusMovedPermanently)
			case <-r.Context().Done():
			}
		case "/rules":
			rulesHits.Add(1)
			fmt.Fprint(w, "User-agent: *\nDisallow: /private\n")
		case "/private":
			blockedHits.Add(1)
		}
	}))
	defer slow.Close()
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			http.NotFound(w, r)
			return
		}
		select {
		case <-started:
			close(release)
		case <-r.Context().Done():
		}
	}))
	defer fast.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var out bytes.Buffer
	seeds := []string{slow.URL, slow.URL + "/private", fast.URL}
	count, err := run(ctx, seeds, 3, 3, 0, 0, 5*time.Second, "GoCrawlTest", json.NewEncoder(&out), 0)
	if err != nil || count != 3 || lookups.Load() != 1 || rulesHits.Load() != 1 || blockedHits.Load() != 0 ||
		strings.Count(out.String(), "blocked by robots.txt") != 1 || strings.Count(out.String(), `"status":200`) != 2 {
		t.Fatalf("count=%d err=%v lookups=%d rules=%d blocked hits=%d output=%s", count, err, lookups.Load(), rulesHits.Load(), blockedHits.Load(), out.String())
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
	count, err := run(context.Background(), []string{server.URL + "/allowed-redirect", server.URL + "/redirect-blocked", server.URL + "/external-redirect"}, 3, 5, 0, 0, 5*time.Second, "GoCrawlTest", json.NewEncoder(&out), 0)
	if err != nil || count != 5 || allowedHits.Load() != 1 || blockedHits.Load() != 0 || externalHits.Load() != 0 {
		t.Fatalf("count=%d err=%v allowed=%d blocked=%d external=%d", count, err, allowedHits.Load(), blockedHits.Load(), externalHits.Load())
	}
	for _, want := range []string{"redirect_url", "blocked by robots.txt", "redirect outside seed hosts"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %s", want, out.String())
		}
	}
}

func TestCrawlWithSitemapHeadersAndCookies(t *testing.T) {
	var base string
	mux := http.NewServeMux()
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "User-agent: *\nAllow: /\nSitemap: %s/sitemap.xml\n", base)
	})
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<urlset><url><loc>%s/from-sitemap</loc></url></urlset>`, base)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "secret" || r.Header.Get("Cookie") != "auth=ok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<title>Home</title>")
	})
	mux.HandleFunc("/from-sitemap", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "secret" || r.Header.Get("Cookie") != "auth=ok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<title>Sitemap Page</title>")
	})

	server := httptest.NewServer(mux)
	defer server.Close()
	base = server.URL

	var out bytes.Buffer
	cfg := config.Config{
		Seeds:      []string{server.URL + "/"},
		Workers:    2,
		MaxPages:   10,
		MaxDepth:   0,
		Timeout:    5 * time.Second,
		UserAgent:  "GoCrawlTest",
		UseSitemap: true,
		Headers:    http.Header{"X-Api-Key": []string{"secret"}},
		Cookies:    []*http.Cookie{{Name: "auth", Value: "ok"}},
	}
	count, stats, err := runConfig(context.Background(), cfg, json.NewEncoder(&out))
	if err != nil {
		t.Fatalf("runConfig failed: %v", err)
	}
	if count != 2 || stats.Fetched != 2 || stats.Failed != 0 {
		t.Fatalf("unexpected count=%d stats=%+v out=%s", count, stats, out.String())
	}
	if !strings.Contains(out.String(), "/from-sitemap") {
		t.Fatalf("expected /from-sitemap in output: %s", out.String())
	}
}

func TestHostAllowedScopes(t *testing.T) {
	allowed := map[string]bool{"example.com": true, "custom.test:8080": true}
	mustParse := func(raw string) *url.URL {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}

	if hostAllowed("host", allowed, mustParse("https://docs.example.com/a")) {
		t.Fatal("host scope should reject subdomain")
	}
	if !hostAllowed("subdomains", allowed, mustParse("https://docs.example.com/a")) {
		t.Fatal("subdomains scope should allow subdomain")
	}
	if !hostAllowed("subdomains", allowed, mustParse("http://api.custom.test:8080/v1")) {
		t.Fatal("subdomains scope should allow matching port subdomain")
	}
	if hostAllowed("subdomains", allowed, mustParse("https://other.org/")) {
		t.Fatal("subdomains scope should reject unrelated domain")
	}
	if !hostAllowed("any", allowed, mustParse("https://other.org/")) {
		t.Fatal("any scope should allow cross-host URL")
	}
}

func TestCrawlCrossHostScope(t *testing.T) {
	targetServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<title>External</title>")
	}))
	defer targetServer.Close()

	seedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<title>Seed</title><a href="%s/ext">ext</a>`, targetServer.URL)
	}))
	defer seedServer.Close()

	var out bytes.Buffer
	cfg := config.Config{
		Seeds:     []string{seedServer.URL + "/"},
		Workers:   2,
		MaxPages:  10,
		MaxDepth:  1,
		Timeout:   5 * time.Second,
		UserAgent: "GoCrawlTest",
		Scope:     "any",
	}
	count, stats, err := runConfig(context.Background(), cfg, json.NewEncoder(&out))
	if err != nil {
		t.Fatalf("runConfig failed: %v", err)
	}
	if count != 2 || stats.Fetched != 2 || !strings.Contains(out.String(), targetServer.URL+"/ext") {
		t.Fatalf("expected cross-host crawl of 2 pages, got count=%d stats=%+v out=%s", count, stats, out.String())
	}
}

func TestCrawlCheckpointAndResume(t *testing.T) {
	startedSecond := make(chan struct{})
	releaseSecond := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<title>Root</title><a href="/slow">slow</a><a href="/next">next</a>`)
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-startedSecond:
		default:
			close(startedSecond)
		}
		select {
		case <-releaseSecond:
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>Slow</title>`)
		case <-r.Context().Done():
		}
	})
	mux.HandleFunc("/next", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, `<title>Next</title>`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	cpPath := filepath.Join(t.TempDir(), "crawl.ckpt.json")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-startedSecond
		cancel()
	}()

	var firstOut bytes.Buffer
	_, _, err := runConfig(ctx, config.Config{
		Seeds:      []string{server.URL + "/"},
		Workers:    1,
		MaxPages:   10,
		MaxDepth:   1,
		Timeout:    5 * time.Second,
		UserAgent:  "GoCrawlTest",
		Checkpoint: cpPath,
	}, json.NewEncoder(&firstOut))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if _, statErr := os.Stat(cpPath); statErr != nil {
		t.Fatalf("expected checkpoint file at %s: %v", cpPath, statErr)
	}

	close(releaseSecond)
	var resumeOut bytes.Buffer
	count, _, err := runConfig(context.Background(), config.Config{
		Workers:    2,
		MaxPages:   10,
		MaxDepth:   1,
		Timeout:    5 * time.Second,
		UserAgent:  "GoCrawlTest",
		Resume:     cpPath,
		Checkpoint: cpPath,
	}, json.NewEncoder(&resumeOut))
	if err != nil {
		t.Fatalf("resume failed: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected 2 remaining pages on resume, got %d (%s)", count, resumeOut.String())
	}
	if strings.Contains(resumeOut.String(), `"Title":"Root"`) || strings.Contains(resumeOut.String(), `"title":"Root"`) {
		t.Fatalf("root should not be re-crawled on resume: %s", resumeOut.String())
	}
}

func TestRunConfigWithLogger(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.WriteHeader(http.StatusNotFound)
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><head><title>Home</title></head><body>ok</body></html>`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var logBuf, out bytes.Buffer
	log, err := logger.New(&logBuf, "debug", "json")
	if err != nil {
		t.Fatal(err)
	}
	count, stats, err := runConfigWithLogger(context.Background(), config.Config{
		Seeds:     []string{srv.URL + "/"},
		Workers:   1,
		MaxPages:  5,
		MaxDepth:  0,
		Timeout:   5 * time.Second,
		UserAgent: "GoCrawlTest",
	}, json.NewEncoder(&out), log)
	if err != nil || count != 1 || stats.Fetched != 1 {
		t.Fatalf("unexpected result: count=%d stats=%+v err=%v", count, stats, err)
	}
	lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
	if len(lines) < 3 {
		t.Fatalf("expected structured log lines, got %q", logBuf.String())
	}
	var seenStarted, seenFetched, seenFinished bool
	for _, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("invalid json log line %q: %v", line, err)
		}
		switch entry["msg"] {
		case "crawl started":
			seenStarted = true
		case "page fetched":
			seenFetched = true
		case "crawl finished":
			seenFinished = true
		}
	}
	if !seenStarted || !seenFetched || !seenFinished {
		t.Fatalf("missing expected log events in %q", logBuf.String())
	}
}

func TestRunConfigWithProgress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.WriteHeader(http.StatusNotFound)
		case "/":
			time.Sleep(60 * time.Millisecond)
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><head><title>Home</title></head><body><a href="/a">A</a></body></html>`)
		case "/a":
			time.Sleep(60 * time.Millisecond)
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<html><head><title>A</title></head><body>ok</body></html>`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var progressBuf, out bytes.Buffer
	count, stats, err := runConfigWithProgress(context.Background(), config.Config{
		Seeds:            []string{srv.URL + "/"},
		Workers:          1,
		MaxPages:         5,
		MaxDepth:         1,
		Delay:            0,
		Timeout:          5 * time.Second,
		UserAgent:        "GoCrawlTest",
		Progress:         true,
		ProgressInterval: 25 * time.Millisecond,
	}, json.NewEncoder(&out), nil, &progressBuf)
	if err != nil || count != 2 || stats.Fetched != 2 {
		t.Fatalf("unexpected result: count=%d stats=%+v err=%v", count, stats, err)
	}
	progressOut := progressBuf.String()
	for _, want := range []string{"Progress:", "fetched=", "failed=", "in_flight=", "queue_size=", "depth=", "pages_per_sec="} {
		if !strings.Contains(progressOut, want) {
			t.Fatalf("progress output missing %q:\n%s", want, progressOut)
		}
	}
}
