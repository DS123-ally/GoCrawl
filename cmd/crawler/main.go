package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/DS123-ally/GoCrawl/internal/config"
	"github.com/DS123-ally/GoCrawl/internal/crawler"
	"github.com/DS123-ally/GoCrawl/internal/fetcher"
	"github.com/DS123-ally/GoCrawl/internal/models"
	"github.com/DS123-ally/GoCrawl/internal/output"
	"github.com/DS123-ally/GoCrawl/internal/parser"
	"github.com/DS123-ally/GoCrawl/internal/robots"
	"github.com/DS123-ally/GoCrawl/internal/urlfilter"
	"github.com/DS123-ally/GoCrawl/internal/visited"
	"github.com/temoto/robotstxt"
	"golang.org/x/time/rate"
)

// Release builds set these values through Go linker flags.
var (
	version   = "dev"
	commit    = "unknown"
	buildDate = "unknown"
)

type task = models.Job
type page = models.Result
type resultEncoder interface {
	Encode(any) error
}
type hostState struct {
	once    sync.Once
	limiter *rate.Limiter
	robots  *robotstxt.RobotsData
	err     error
}
type pageFetcher struct {
	client *fetcher.Client
	agent  string
	delay  time.Duration
	mu     sync.Mutex
	hosts  map[string]*hostState
}

func main() {
	cfg, err := config.Parse(os.Args[1:], os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if cfg.ShowVersion {
		fmt.Fprintf(os.Stdout, "GoCrawl %s (commit %s, built %s, %s/%s, %s)\n", version, commit, buildDate, runtime.GOOS, runtime.GOARCH, runtime.Version())
		return
	}
	if err := os.MkdirAll(filepath.Dir(cfg.Output), 0755); err != nil {
		fatal(err)
	}
	file, err := os.Create(cfg.Output)
	if err != nil {
		fatal(err)
	}
	defer file.Close()
	var terminal io.Writer = os.Stdout
	if cfg.Quiet {
		terminal = nil
	}
	enc, err := output.New(file, terminal, cfg.Format)
	if err != nil {
		file.Close()
		fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if cfg.Duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cfg.Duration)
		defer cancel()
	}
	fmt.Fprintf(os.Stderr, "Crawling %d seed URL(s) with %d workers...\n", len(cfg.Seeds), cfg.Workers)
	count, stats, err := runWithStats(ctx, cfg.Seeds, cfg.Workers, cfg.MaxPages, cfg.MaxDepth, cfg.Delay, cfg.Timeout, cfg.UserAgent, enc, cfg.Retries, cfg.Filters)
	formatErr := enc.Close()
	closeErr := file.Close()
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded) && errors.Is(err, context.DeadlineExceeded)
	fmt.Fprintf(os.Stderr, "Crawl statistics: fetched=%d failed=%d duplicates=%d robots_blocked=%d peak_in_flight=%d\n",
		stats.Fetched, stats.Failed, stats.Duplicate, stats.RobotsBlocked, stats.PeakInFlight)
	if err != nil && !errors.Is(err, context.Canceled) && !timedOut {
		fatal(err)
	}
	if closeErr != nil {
		fatal(closeErr)
	}
	if formatErr != nil {
		fatal(formatErr)
	}
	if errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "Crawl interrupted.")
	}
	if timedOut {
		fmt.Fprintln(os.Stderr, "Crawl time limit reached.")
	}
	fmt.Fprintf(os.Stderr, "Visited %d URLs; results saved to %s\n", count, cfg.Output)
}

func fatal(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }

func run(ctx context.Context, seeds []string, workers, maxPages, maxDepth int, delay, timeout time.Duration, agent string, enc resultEncoder, retries int) (int, error) {
	count, _, err := runWithStats(ctx, seeds, workers, maxPages, maxDepth, delay, timeout, agent, enc, retries, urlfilter.Filter{})
	return count, err
}

func runWithStats(ctx context.Context, seeds []string, workers, maxPages, maxDepth int, delay, timeout time.Duration, agent string, enc resultEncoder, retries int, filters urlfilter.Filter) (int, models.CrawlStats, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stats models.CrawlStats
	allowed := make(map[string]bool)
	seen := visited.New(maxPages)
	reserve := func(key string) bool {
		if seen.Contains(key) {
			stats.Duplicate++
			return false
		}
		return seen.AddIfNew(key)
	}
	queue := make([]task, 0)
	for _, raw := range seeds {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return 0, stats, fmt.Errorf("invalid seed URL %q", raw)
		}
		allowed[parser.NormalizeHost(u)] = true
		if !filters.Allows(u) {
			continue
		}
		key := parser.Normalize(u)
		if reserve(key) {
			queue = append(queue, task{URL: key, Depth: 0})
		}
	}
	c := &pageFetcher{agent: agent, delay: delay, hosts: make(map[string]*hostState), client: fetcher.New(timeout, agent)}
	c.client.Retries = retries
	pool, err := crawler.StartPool(ctx, workers, c.fetch)
	if err != nil {
		return 0, stats, err
	}
	jobs, results := pool.Jobs, pool.Results
	active, count := 0, 0
	// Collect links for the next depth until every job at this depth finishes.
	// Same-depth redirects can then reserve their destinations first.
	var nextDepth []task
	pending := make(map[string]struct{})
	var writeErr error
	record := func(r crawler.WorkResult) {
		count++
		if r.Page.RedirectURL != "" && r.Page.Error == "" {
			u, err := url.Parse(r.Page.RedirectURL)
			switch {
			case err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https"):
				r.Page.Error = "invalid redirect destination"
			case !allowed[parser.NormalizeHost(u)]:
				r.Page.Error = "redirect outside seed hosts"
			case !filters.Allows(u):
				r.Page.Error = "redirect excluded by URL filters"
			case r.Job.RedirectHops >= 5:
				r.Page.Error = "too many redirects"
			default:
				link := parser.Normalize(u)
				if ctx.Err() == nil && reserve(link) {
					queue = append(queue, task{URL: link, Depth: r.Page.Depth, RedirectHops: r.Job.RedirectHops + 1})
				}
			}
		}
		if r.Page.Error == "" {
			stats.Fetched++
		} else {
			stats.Failed++
			if r.Page.Error == "blocked by robots.txt" {
				stats.RobotsBlocked++
			}
		}
		if err := enc.Encode(r.Page); err != nil && writeErr == nil {
			writeErr = err
			cancel()
		}
		if ctx.Err() != nil || r.Page.Depth >= maxDepth {
			return
		}
		for _, link := range r.Page.Links {
			u, _ := url.Parse(link)
			if !allowed[parser.NormalizeHost(u)] || !filters.Allows(u) {
				continue
			}
			_, exists := pending[link]
			if exists || seen.Contains(link) {
				stats.Duplicate++
				continue
			}
			if seen.Len() < maxPages && len(pending) < maxPages {
				pending[link] = struct{}{}
				nextDepth = append(nextDepth, task{URL: link, Depth: r.Page.Depth + 1})
			}
		}
	}
	for len(queue) > 0 || active > 0 || len(nextDepth) > 0 {
		if ctx.Err() != nil {
			queue = nil
			nextDepth = nil
		}
		if len(queue) == 0 && active == 0 {
			for _, job := range nextDepth {
				if reserve(job.URL) {
					queue = append(queue, job)
				}
			}
			nextDepth = nil
			clear(pending)
			if len(queue) == 0 {
				break
			}
		}
		var send chan<- task
		var next task
		if len(queue) > 0 {
			send, next = jobs, queue[0]
		}
		select {
		case send <- next:
			queue = queue[1:]
			active++
		case r := <-results:
			active--
			record(r)
		case <-ctx.Done():
			queue = nil
			nextDepth = nil
			for active > 0 {
				r := <-results
				active--
				record(r)
			}
		}
	}
	close(jobs)
	// Results closes only after every worker exits.
	for range results {
	}
	stats.PeakInFlight = c.client.PeakInFlight()
	if writeErr != nil {
		return count, stats, writeErr
	}
	return count, stats, ctx.Err()
}

func (c *pageFetcher) fetch(ctx context.Context, t task) page {
	p := page{URL: t.URL, Depth: t.Depth}
	fail := func(err error) page { p.Error = err.Error(); return p }
	u, _ := url.Parse(t.URL)
	state := c.host(ctx, u)
	if state.err != nil {
		return fail(fmt.Errorf("robots.txt: %w", state.err))
	}
	if !state.robots.TestAgent(u.RequestURI(), c.agent) {
		return fail(errors.New("blocked by robots.txt"))
	}
	resp, err := c.client.FetchWithWait(ctx, t.URL, state.limiter.Wait)
	p.Status = resp.Status
	p.Attempts = resp.Attempts
	p.FetchTimeMS = float64(resp.Duration) / float64(time.Millisecond)
	if resp.Status != 0 {
		p.FetchedAt = time.Now().UTC()
	}
	if err != nil {
		return fail(err)
	}
	if resp.RedirectURL != "" {
		p.RedirectURL = resp.RedirectURL
		return p
	}
	if resp.Status >= 400 {
		return fail(fmt.Errorf("HTTP %d", resp.Status))
	}
	parsed, err := parser.Parse(u, resp.ContentType, resp.Body)
	if err != nil {
		return fail(err)
	}
	p.Title, p.Links = parsed.Title, parsed.Links
	return p
}

func (c *pageFetcher) host(ctx context.Context, u *url.URL) *hostState {
	key := u.Scheme + "://" + parser.NormalizeHost(u)
	c.mu.Lock()
	state := c.hosts[key]
	if state == nil {
		state = &hostState{}
		c.hosts[key] = state
	}
	c.mu.Unlock()
	// Network I/O for one origin must not hold the shared hosts lock.
	state.once.Do(func() {
		state.robots, state.err = robots.Load(ctx, c.client, key)
		if state.err != nil {
			return
		}
		delay := max(c.delay, state.robots.FindGroup(c.agent).CrawlDelay)
		state.limiter = rate.NewLimiter(rate.Every(delay), 1)
	})
	return state
}
