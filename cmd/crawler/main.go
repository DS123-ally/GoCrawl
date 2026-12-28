package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/DS123-ally/GoCrawl/internal/checkpoint"
	"github.com/DS123-ally/GoCrawl/internal/config"
	"github.com/DS123-ally/GoCrawl/internal/crawler"
	"github.com/DS123-ally/GoCrawl/internal/fetcher"
	"github.com/DS123-ally/GoCrawl/internal/logger"
	"github.com/DS123-ally/GoCrawl/internal/models"
	"github.com/DS123-ally/GoCrawl/internal/output"
	"github.com/DS123-ally/GoCrawl/internal/parser"
	"github.com/DS123-ally/GoCrawl/internal/renderer"
	"github.com/DS123-ally/GoCrawl/internal/robots"
	"github.com/DS123-ally/GoCrawl/internal/sitemap"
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
	client       *fetcher.Client
	renderer     *renderer.Renderer
	log          *slog.Logger
	agent        string
	delay        time.Duration
	robotsPolicy string
	extractText  bool
	mu           sync.Mutex
	hosts        map[string]*hostState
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
	if cfg.Resume != "" {
		if _, err := checkpoint.Load(cfg.Resume); err != nil {
			fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(cfg.Output), 0755); err != nil {
		fatal(err)
	}
	var file *os.File
	if cfg.Resume != "" && cfg.Format == "jsonl" {
		file, err = os.OpenFile(cfg.Output, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	} else {
		file, err = os.Create(cfg.Output)
	}
	if err != nil {
		fatal(err)
	}
	defer file.Close()
	var terminal io.Writer = os.Stdout
	if cfg.Quiet {
		terminal = nil
	}
	enc, err := output.NewWithOptions(file, terminal, cfg.Format, cfg.ExtractText)
	if err != nil {
		file.Close()
		fatal(err)
	}
	log, err := logger.New(os.Stderr, cfg.LogLevel, cfg.LogFormat)
	if err != nil {
		fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if cfg.Duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cfg.Duration)
		defer cancel()
	}
	if cfg.Resume != "" {
		fmt.Fprintf(os.Stderr, "Resuming crawl from %s with %d workers...\n", cfg.Resume, cfg.Workers)
	} else {
		fmt.Fprintf(os.Stderr, "Crawling %d seed URL(s) with %d workers...\n", len(cfg.Seeds), cfg.Workers)
	}
	count, stats, err := runConfigWithProgress(ctx, cfg, enc, log, os.Stderr)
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
	return runConfig(ctx, config.Config{
		Seeds:     seeds,
		Workers:   workers,
		MaxPages:  maxPages,
		MaxDepth:  maxDepth,
		Delay:     delay,
		Timeout:   timeout,
		UserAgent: agent,
		Retries:   retries,
		Filters:   filters,
	}, enc)
}

func runConfig(ctx context.Context, cfg config.Config, enc resultEncoder) (int, models.CrawlStats, error) {
	discardLog, _ := logger.New(io.Discard, "error", "text")
	return runConfigWithLogger(ctx, cfg, enc, discardLog)
}

func runConfigWithLogger(ctx context.Context, cfg config.Config, enc resultEncoder, log *slog.Logger) (int, models.CrawlStats, error) {
	return runConfigWithProgress(ctx, cfg, enc, log, io.Discard)
}

func runConfigWithProgress(ctx context.Context, cfg config.Config, enc resultEncoder, log *slog.Logger, progressOut io.Writer) (int, models.CrawlStats, error) {
	if log == nil {
		log, _ = logger.New(io.Discard, "error", "text")
	}
	if progressOut == nil {
		progressOut = io.Discard
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	scope := cfg.Scope
	if scope == "" {
		scope = "host"
	}
	var stats models.CrawlStats
	allowed := make(map[string]bool)
	seen := visited.New(cfg.MaxPages)
	reserve := func(key string) bool {
		if seen.Contains(key) {
			stats.Duplicate++
			return false
		}
		return seen.AddIfNew(key)
	}
	queue := make([]task, 0)
	var nextDepth []task
	pending := make(map[string]struct{})
	var completed []string

	if cfg.Resume != "" {
		state, err := checkpoint.Load(cfg.Resume)
		if err != nil {
			return 0, stats, err
		}
		if cfg.Scope == "" && state.Scope != "" {
			scope = state.Scope
		}
		for _, h := range state.SeedHosts {
			allowed[h] = true
		}
		completed = append(completed, state.Completed...)
		seen.Mark(state.Completed)
		stats = state.Stats
		for _, job := range state.Queue {
			if reserve(job.URL) {
				queue = append(queue, job)
			}
		}
		for _, job := range state.NextDepth {
			if !seen.Contains(job.URL) {
				if _, exists := pending[job.URL]; !exists {
					pending[job.URL] = struct{}{}
					nextDepth = append(nextDepth, job)
				}
			}
		}
		log.Info("checkpoint loaded", "path", cfg.Resume, "completed", len(state.Completed), "queue", len(state.Queue), "next_depth", len(state.NextDepth))
	}

	var origins []string
	seenOrigins := make(map[string]struct{})
	for _, raw := range cfg.Seeds {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return 0, stats, fmt.Errorf("invalid seed URL %q", raw)
		}
		host := parser.NormalizeHost(u)
		allowed[host] = true
		origin := u.Scheme + "://" + host
		if _, ok := seenOrigins[origin]; !ok {
			seenOrigins[origin] = struct{}{}
			origins = append(origins, origin)
		}
		if !cfg.Filters.Allows(u) {
			log.Debug("seed excluded by filters", "url", raw)
			continue
		}
		key := parser.Normalize(u)
		if reserve(key) {
			queue = append(queue, task{URL: key, Depth: 0})
		}
	}
	log.Info("crawl started", "seeds", len(queue), "workers", cfg.Workers, "max_pages", cfg.MaxPages, "depth", cfg.MaxDepth, "scope", scope, "format", cfg.Format, "render_js", cfg.RenderJS)
	c := &pageFetcher{log: log, agent: cfg.UserAgent, delay: cfg.Delay, robotsPolicy: cfg.RobotsPolicy, extractText: cfg.ExtractText, hosts: make(map[string]*hostState), client: fetcher.New(cfg.Timeout, cfg.UserAgent)}
	c.client.Retries = cfg.Retries
	c.client.MaxBodyBytes = cfg.MaxBodyBytes
	c.client.Headers = cfg.Headers
	c.client.Cookies = cfg.Cookies
	if cfg.RenderJS {
		r, err := renderer.New(ctx, renderer.Options{
			BrowserPath:  cfg.BrowserPath,
			UserAgent:    cfg.UserAgent,
			Timeout:      cfg.Timeout,
			Wait:         cfg.RenderWait,
			Headers:      cfg.Headers,
			Cookies:      cfg.Cookies,
			MaxBodyBytes: cfg.MaxBodyBytes,
		})
		if err != nil {
			return 0, stats, err
		}
		defer r.Close()
		c.renderer = r
	}
	if cfg.UseSitemap {
		for _, origin := range origins {
			discovered, err := sitemap.Discover(ctx, c.client, origin, cfg.MaxPages)
			if err != nil {
				log.Warn("sitemap discovery failed", "origin", origin, "error", err)
			} else {
				log.Info("sitemap discovered", "origin", origin, "urls", len(discovered))
			}
			for _, raw := range discovered {
				u, parseErr := url.Parse(raw)
				if parseErr != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
					continue
				}
				if !hostAllowed(scope, allowed, u) || !cfg.Filters.Allows(u) {
					continue
				}
				key := parser.Normalize(u)
				if reserve(key) {
					queue = append(queue, task{URL: key, Depth: 0})
				}
			}
			if err != nil && ctx.Err() != nil {
				stats.PeakInFlight = max(c.client.PeakInFlight(), c.renderer.PeakInFlight())
				return 0, stats, ctx.Err()
			}
		}
	}
	pool, err := crawler.StartPool(ctx, cfg.Workers, c.fetch)
	if err != nil {
		return 0, stats, err
	}
	jobs, results := pool.Jobs, pool.Results
	active, count := 0, 0
	// Collect links for the next depth until every job at this depth finishes.
	// Same-depth redirects can then reserve their destinations first.
	inFlight := make(map[string]task)
	var requeue []task
	var writeErr error
	var checkpointErr error
	saveCheckpoint := func() {
		if cfg.Checkpoint == "" || checkpointErr != nil {
			return
		}
		seedHosts := make([]string, 0, len(allowed))
		for h := range allowed {
			seedHosts = append(seedHosts, h)
		}
		sort.Strings(seedHosts)
		savedQueue := make([]task, 0, len(requeue)+len(queue)+len(inFlight))
		savedQueue = append(savedQueue, requeue...)
		savedQueue = append(savedQueue, queue...)
		for _, job := range inFlight {
			savedQueue = append(savedQueue, job)
		}
		if err := checkpoint.Save(cfg.Checkpoint, checkpoint.State{
			Scope:     scope,
			SeedHosts: seedHosts,
			Completed: completed,
			Queue:     savedQueue,
			NextDepth: nextDepth,
			Stats:     stats,
		}); err != nil {
			checkpointErr = err
			log.Warn("checkpoint save failed", "path", cfg.Checkpoint, "error", err)
		} else {
			log.Debug("checkpoint saved", "path", cfg.Checkpoint, "completed", len(completed), "queue", len(savedQueue))
		}
	}
	record := func(r crawler.WorkResult) {
		delete(inFlight, r.Job.URL)
		count++
		if r.Page.RedirectURL != "" && r.Page.Error == "" {
			u, err := url.Parse(r.Page.RedirectURL)
			switch {
			case err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https"):
				r.Page.Error = "invalid redirect destination"
			case !hostAllowed(scope, allowed, u):
				r.Page.Error = "redirect outside seed hosts"
			case !cfg.Filters.Allows(u):
				r.Page.Error = "redirect excluded by URL filters"
			case r.Job.RedirectHops >= 5:
				r.Page.Error = "too many redirects"
			default:
				link := parser.Normalize(u)
				if ctx.Err() == nil && reserve(link) {
					log.Debug("redirect scheduled", "from", r.Page.URL, "to", link, "hops", r.Job.RedirectHops+1)
					queue = append(queue, task{URL: link, Depth: r.Page.Depth, RedirectHops: r.Job.RedirectHops + 1})
				}
			}
		}
		if r.Page.Error == "" {
			stats.Fetched++
			log.Debug("page fetched", "url", r.Page.URL, "depth", r.Page.Depth, "status", r.Page.Status, "attempts", r.Page.Attempts, "fetch_time_ms", r.Page.FetchTimeMS, "links", len(r.Page.Links))
		} else {
			stats.Failed++
			if r.Page.Error == "blocked by robots.txt" {
				stats.RobotsBlocked++
			}
			log.Warn("page failed", "url", r.Page.URL, "depth", r.Page.Depth, "attempts", r.Page.Attempts, "error", r.Page.Error)
		}
		if r.Page.Error != "" && ctx.Err() != nil && isCanceledError(r.Page.Error) {
			requeue = append(requeue, r.Job)
		} else {
			completed = append(completed, r.Job.URL)
		}
		if err := enc.Encode(r.Page); err != nil && writeErr == nil {
			writeErr = err
			cancel()
		}
		if ctx.Err() != nil || r.Page.Depth >= cfg.MaxDepth {
			return
		}
		for _, link := range r.Page.Links {
			u, _ := url.Parse(link)
			if !hostAllowed(scope, allowed, u) || !cfg.Filters.Allows(u) {
				continue
			}
			_, exists := pending[link]
			if exists || seen.Contains(link) {
				stats.Duplicate++
				continue
			}
			if seen.Len() < cfg.MaxPages && len(pending) < cfg.MaxPages {
				pending[link] = struct{}{}
				nextDepth = append(nextDepth, task{URL: link, Depth: r.Page.Depth + 1})
			}
		}
	}
	startedAt := time.Now()
	currentDepth := 0
	if len(queue) > 0 {
		currentDepth = queue[0].Depth
	}
	var progressCh <-chan time.Time
	if cfg.Progress {
		interval := cfg.ProgressInterval
		if interval <= 0 {
			interval = 2 * time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		progressCh = ticker.C
	}
	for len(queue) > 0 || active > 0 || len(nextDepth) > 0 {
		if ctx.Err() != nil {
			for active > 0 {
				r := <-results
				active--
				record(r)
			}
			break
		}
		if len(queue) == 0 && active == 0 {
			for _, job := range nextDepth {
				if reserve(job.URL) {
					queue = append(queue, job)
				}
			}
			nextDepth = nil
			clear(pending)
			saveCheckpoint()
			if len(queue) == 0 {
				break
			}
			currentDepth = queue[0].Depth
			log.Info("starting depth", "depth", currentDepth, "queued", len(queue))
		}
		var send chan<- task
		var next task
		if len(queue) > 0 {
			send, next = jobs, queue[0]
		}
		select {
		case send <- next:
			inFlight[next.URL] = next
			queue = queue[1:]
			active++
		case r := <-results:
			active--
			record(r)
		case <-progressCh:
			elapsed := time.Since(startedAt).Seconds()
			var pagesPerSec float64
			if elapsed > 0 {
				pagesPerSec = float64(count) / elapsed
			}
			fmt.Fprintf(progressOut, "Progress: fetched=%d failed=%d in_flight=%d queue_size=%d depth=%d pages_per_sec=%.2f\n",
				stats.Fetched, stats.Failed, active, len(queue), currentDepth, pagesPerSec)
		case <-ctx.Done():
			for active > 0 {
				r := <-results
				active--
				record(r)
			}
			goto done
		}
	}
done:
	close(jobs)
	// Results closes only after every worker exits.
	for range results {
	}
	stats.PeakInFlight = max(c.client.PeakInFlight(), c.renderer.PeakInFlight())
	saveCheckpoint()
	log.Info("crawl finished", "visited", count, "fetched", stats.Fetched, "failed", stats.Failed, "duplicates", stats.Duplicate, "robots_blocked", stats.RobotsBlocked, "peak_in_flight", stats.PeakInFlight)
	if writeErr != nil {
		return count, stats, writeErr
	}
	if checkpointErr != nil {
		return count, stats, checkpointErr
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
	var resp fetcher.Response
	var err error
	if c.renderer != nil {
		resp, err = c.renderer.Render(ctx, t.URL, state.limiter.Wait)
	} else {
		resp, err = c.client.FetchWithWait(ctx, t.URL, state.limiter.Wait)
	}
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
	parsed, err := parser.ParseWithOptions(u, resp.ContentType, resp.Body, parser.Options{ExtractText: c.extractText})
	if err != nil {
		return fail(err)
	}
	p.Title, p.Text, p.Links = parsed.Title, parsed.Text, parsed.Links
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
		state.robots, state.err = robots.LoadWithPolicy(ctx, c.client, key, c.robotsPolicy)
		if state.err != nil {
			if c.log != nil {
				c.log.Warn("robots.txt load failed", "origin", key, "policy", c.robotsPolicy, "error", state.err)
			}
			return
		}
		delay := max(c.delay, state.robots.FindGroup(c.agent).CrawlDelay)
		state.limiter = rate.NewLimiter(rate.Every(delay), 1)
		if c.log != nil {
			c.log.Debug("robots.txt loaded", "origin", key, "crawl_delay", delay)
		}
	})
	return state
}

func hostAllowed(scope string, allowed map[string]bool, u *url.URL) bool {
	if u == nil {
		return false
	}
	if scope == "any" {
		return true
	}
	h := parser.NormalizeHost(u)
	if allowed[h] {
		return true
	}
	if scope == "subdomains" {
		targetHost, targetPort := splitHostPortNormalized(h)
		for seedHost := range allowed {
			sHost, sPort := splitHostPortNormalized(seedHost)
			if targetPort == sPort && strings.HasSuffix(targetHost, "."+sHost) {
				return true
			}
		}
	}
	return false
}

func splitHostPortNormalized(hostPort string) (string, string) {
	if strings.HasPrefix(hostPort, "[") {
		if idx := strings.LastIndex(hostPort, "]:"); idx >= 0 {
			return hostPort[:idx+1], hostPort[idx+2:]
		}
		return hostPort, ""
	}
	if idx := strings.LastIndexByte(hostPort, ':'); idx >= 0 {
		return hostPort[:idx], hostPort[idx+1:]
	}
	return hostPort, ""
}

func isCanceledError(msg string) bool {
	return strings.Contains(msg, context.Canceled.Error()) || strings.Contains(msg, context.DeadlineExceeded.Error())
}
