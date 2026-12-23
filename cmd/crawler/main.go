package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/DS123-ally/GoCrawl/internal/config"
	"github.com/DS123-ally/GoCrawl/internal/crawler"
	"github.com/DS123-ally/GoCrawl/internal/fetcher"
	"github.com/DS123-ally/GoCrawl/internal/models"
	"github.com/DS123-ally/GoCrawl/internal/parser"
	"github.com/DS123-ally/GoCrawl/internal/visited"
	"github.com/temoto/robotstxt"
	"golang.org/x/time/rate"
)

type task = models.Job
type page = models.Result
type hostState struct {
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
	if err := os.MkdirAll(filepath.Dir(cfg.Output), 0755); err != nil {
		fatal(err)
	}
	file, err := os.Create(cfg.Output)
	if err != nil {
		fatal(err)
	}
	defer file.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	fmt.Fprintf(os.Stderr, "Crawling %d seed URL(s) with %d workers...\n", len(cfg.Seeds), cfg.Workers)
	count, err := run(ctx, cfg.Seeds, cfg.Workers, cfg.MaxPages, cfg.MaxDepth, cfg.Delay, cfg.Timeout, cfg.UserAgent, json.NewEncoder(io.MultiWriter(file, os.Stdout)))
	if err != nil {
		fatal(err)
	}
	fmt.Fprintf(os.Stderr, "Visited %d URLs; results saved to %s\n", count, cfg.Output)
}

func fatal(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }

func run(ctx context.Context, seeds []string, workers, maxPages, maxDepth int, delay, timeout time.Duration, agent string, enc *json.Encoder) (int, error) {
	allowed := make(map[string]bool)
	seen := visited.New(maxPages)
	queue := make([]task, 0)
	for _, raw := range seeds {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return 0, fmt.Errorf("invalid seed URL %q", raw)
		}
		allowed[parser.NormalizeHost(u)] = true
		key := parser.Normalize(u)
		if seen.AddIfNew(key) {
			queue = append(queue, task{URL: key, Depth: 0})
		}
	}
	c := &pageFetcher{agent: agent, delay: delay, hosts: make(map[string]*hostState), client: fetcher.New(timeout, agent)}
	pool, err := crawler.StartPool(ctx, workers, c.fetch)
	if err != nil {
		return 0, err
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
			case r.Job.RedirectHops >= 5:
				r.Page.Error = "too many redirects"
			default:
				link := parser.Normalize(u)
				if ctx.Err() == nil && seen.AddIfNew(link) {
					queue = append(queue, task{URL: link, Depth: r.Page.Depth, RedirectHops: r.Job.RedirectHops + 1})
				}
			}
		}
		if err := enc.Encode(r.Page); err != nil && writeErr == nil {
			writeErr = err
		}
		if ctx.Err() != nil || r.Page.Depth >= maxDepth {
			return
		}
		for _, link := range r.Page.Links {
			u, _ := url.Parse(link)
			if !allowed[parser.NormalizeHost(u)] || seen.Len() >= maxPages || len(pending) >= maxPages {
				continue
			}
			if _, exists := pending[link]; !exists {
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
				if seen.AddIfNew(job.URL) {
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
	if writeErr != nil {
		return count, writeErr
	}
	return count, ctx.Err()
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
	if err := state.limiter.Wait(ctx); err != nil {
		return fail(err)
	}
	resp, err := c.client.Fetch(ctx, t.URL)
	p.Status = resp.Status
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
	defer c.mu.Unlock()
	if state, ok := c.hosts[key]; ok {
		return state
	}
	interval := c.delay
	if interval == 0 {
		interval = time.Nanosecond
	}
	state := &hostState{limiter: rate.NewLimiter(rate.Every(interval), 1)}
	c.hosts[key] = state
	resp, err := c.client.Fetch(ctx, key+"/robots.txt")
	if err == nil {
		switch {
		case resp.Status >= 500 || resp.Status == http.StatusUnauthorized || resp.Status == http.StatusForbidden:
			err = fmt.Errorf("HTTP %d", resp.Status)
		case resp.Status >= 400:
			state.robots, err = robotstxt.FromString("")
		case resp.Status >= 300:
			err = fmt.Errorf("robots.txt redirect (HTTP %d) requires review", resp.Status)
		default:
			state.robots, err = robotstxt.FromString(string(resp.Body))
		}
	}
	state.err = err
	return state
}
