package main

import (
	"bytes"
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
	"github.com/DS123-ally/GoCrawl/internal/fetcher"
	"github.com/DS123-ally/GoCrawl/internal/models"
	"github.com/PuerkitoBio/goquery"
	"github.com/temoto/robotstxt"
	"golang.org/x/time/rate"
)

type task = models.Job
type page = models.Result
type result struct {
	page         page
	links        []string
	redirectHops int
}
type hostState struct {
	limiter *rate.Limiter
	robots  *robotstxt.RobotsData
	err     error
}
type crawler struct {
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
	seen := make(map[string]bool)
	queue := make([]task, 0)
	for _, raw := range seeds {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return 0, fmt.Errorf("invalid seed URL %q", raw)
		}
		allowed[strings.ToLower(u.Host)] = true
		key := normalize(u)
		if !seen[key] && len(seen) < maxPages {
			seen[key] = true
			queue = append(queue, task{URL: key, Depth: 0})
		}
	}
	c := &crawler{agent: agent, delay: delay, hosts: make(map[string]*hostState), client: fetcher.New(timeout, agent)}
	jobs, results := make(chan task), make(chan result)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range jobs {
				results <- c.fetch(ctx, t)
			}
		}()
	}
	active, count := 0, 0
	var writeErr error
	record := func(r result) {
		count++
		if r.page.RedirectURL != "" && r.page.Error == "" {
			u, err := url.Parse(r.page.RedirectURL)
			switch {
			case err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https"):
				r.page.Error = "invalid redirect destination"
			case !allowed[strings.ToLower(u.Host)]:
				r.page.Error = "redirect outside seed hosts"
			case r.redirectHops >= 5:
				r.page.Error = "too many redirects"
			default:
				link := normalize(u)
				if ctx.Err() == nil && !seen[link] && len(seen) < maxPages {
					seen[link] = true
					queue = append(queue, task{URL: link, Depth: r.page.Depth, RedirectHops: r.redirectHops + 1})
				}
			}
		}
		if err := enc.Encode(r.page); err != nil && writeErr == nil {
			writeErr = err
		}
		if ctx.Err() != nil || r.page.Depth >= maxDepth {
			return
		}
		for _, link := range r.links {
			u, _ := url.Parse(link)
			if allowed[strings.ToLower(u.Host)] && !seen[link] && len(seen) < maxPages {
				seen[link] = true
				queue = append(queue, task{URL: link, Depth: r.page.Depth + 1})
			}
		}
	}
	for len(queue) > 0 || active > 0 {
		if ctx.Err() != nil {
			queue = nil
		}
		var send chan task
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
			for active > 0 {
				r := <-results
				active--
				record(r)
			}
		}
	}
	close(jobs)
	wg.Wait()
	if writeErr != nil {
		return count, writeErr
	}
	return count, ctx.Err()
}

func (c *crawler) fetch(ctx context.Context, t task) result {
	p := page{URL: t.URL, Depth: t.Depth}
	fail := func(err error) result { p.Error = err.Error(); return result{page: p} }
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
		return result{page: p, redirectHops: t.RedirectHops}
	}
	if resp.Status >= 400 {
		return fail(fmt.Errorf("HTTP %d", resp.Status))
	}
	if !strings.Contains(strings.ToLower(resp.ContentType), "text/html") {
		return result{page: p}
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(resp.Body))
	if err != nil {
		return fail(err)
	}
	p.Title = strings.TrimSpace(doc.Find("title").First().Text())
	links := make([]string, 0)
	doc.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
		href, _ := s.Attr("href")
		if strings.TrimSpace(href) == "" {
			return
		}
		ref, err := url.Parse(strings.TrimSpace(href))
		if err != nil {
			return
		}
		resolved := u.ResolveReference(ref)
		if resolved.Scheme == "http" || resolved.Scheme == "https" {
			links = append(links, normalize(resolved))
		}
	})
	p.Links = links
	return result{page: p, links: links}
}

func (c *crawler) host(ctx context.Context, u *url.URL) *hostState {
	key := strings.ToLower(u.Scheme + "://" + u.Host)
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

func normalize(u *url.URL) string {
	copy := *u
	copy.Fragment = ""
	copy.Host = strings.ToLower(copy.Host)
	if copy.Path == "" {
		copy.Path = "/"
	}
	return copy.String()
}
