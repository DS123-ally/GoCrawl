// Package sitemap discovers crawl seed URLs from robots.txt Sitemap directives and XML sitemaps.
package sitemap

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/xml"
	"io"
	"net/url"
	"strings"

	"github.com/DS123-ally/GoCrawl/internal/fetcher"
)

const (
	maxIndexDepth   = 2
	maxSitemapFiles = 20
	maxRedirects    = 5
)

type urlSet struct {
	URLs []struct {
		Loc string `xml:"loc"`
	} `xml:"url"`
}

type sitemapIndex struct {
	Sitemaps []struct {
		Loc string `xml:"loc"`
	} `xml:"sitemap"`
}

type sitemapJob struct {
	url   string
	depth int
}

// Discover finds page URLs for an origin using robots.txt Sitemap directives,
// falling back to <origin>/sitemap.xml when no directives are present.
// Missing or unreadable sitemaps are ignored so normal seed crawling continues.
func Discover(ctx context.Context, client *fetcher.Client, origin string, maxURLs int) ([]string, error) {
	if client == nil || origin == "" {
		return nil, nil
	}
	candidates := discoverFromRobots(ctx, client, origin)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if len(candidates) == 0 {
		candidates = []string{strings.TrimRight(origin, "/") + "/sitemap.xml"}
	}

	queue := make([]sitemapJob, 0, len(candidates))
	for _, u := range candidates {
		queue = append(queue, sitemapJob{url: u, depth: 0})
	}
	seenSitemaps := make(map[string]struct{})
	var discovered []string

	for len(queue) > 0 && len(seenSitemaps) < maxSitemapFiles {
		if ctx.Err() != nil {
			return discovered, ctx.Err()
		}
		if maxURLs > 0 && len(discovered) >= maxURLs {
			break
		}
		job := queue[0]
		queue = queue[1:]
		if _, ok := seenSitemaps[job.url]; ok {
			continue
		}
		seenSitemaps[job.url] = struct{}{}

		body, contentType, err := fetchSitemap(ctx, client, job.url)
		if err != nil {
			if ctx.Err() != nil {
				return discovered, ctx.Err()
			}
			continue
		}
		body, err = maybeGunzip(job.url, contentType, body)
		if err != nil {
			continue
		}
		pages, nested := parseXML(body)
		for _, p := range pages {
			discovered = append(discovered, p)
			if maxURLs > 0 && len(discovered) >= maxURLs {
				return discovered, nil
			}
		}
		if job.depth < maxIndexDepth {
			for _, child := range nested {
				if _, ok := seenSitemaps[child]; !ok {
					queue = append(queue, sitemapJob{url: child, depth: job.depth + 1})
				}
			}
		}
	}
	return discovered, nil
}

func discoverFromRobots(ctx context.Context, client *fetcher.Client, origin string) []string {
	target := strings.TrimRight(origin, "/") + "/robots.txt"
	body, _, err := fetchSitemap(ctx, client, target)
	if err != nil {
		return nil
	}
	var sitemaps []string
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if len(line) < len("sitemap:") || !strings.EqualFold(line[:len("sitemap:")], "sitemap:") {
			continue
		}
		val := strings.TrimSpace(line[len("sitemap:"):])
		if u, err := url.Parse(val); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			sitemaps = append(sitemaps, u.String())
		}
	}
	return sitemaps
}

func fetchSitemap(ctx context.Context, client *fetcher.Client, target string) ([]byte, string, error) {
	current := target
	visited := map[string]struct{}{current: {}}
	for hop := 0; ; hop++ {
		resp, err := client.Fetch(ctx, current)
		if err != nil {
			return nil, "", err
		}
		if resp.RedirectURL != "" {
			if hop >= maxRedirects {
				return nil, "", io.EOF
			}
			u, err := url.Parse(resp.RedirectURL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return nil, "", io.EOF
			}
			next := u.String()
			if _, ok := visited[next]; ok {
				return nil, "", io.EOF
			}
			visited[next] = struct{}{}
			current = next
			continue
		}
		if resp.Status < 200 || resp.Status >= 300 {
			return nil, "", io.EOF
		}
		return resp.Body, resp.ContentType, nil
	}
}

func maybeGunzip(target, contentType string, body []byte) ([]byte, error) {
	isGzipMagic := len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b
	if !isGzipMagic && !strings.Contains(strings.ToLower(contentType), "gzip") && !strings.HasSuffix(strings.ToLower(target), ".gz") {
		return body, nil
	}
	if !isGzipMagic {
		return body, nil
	}
	r, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, fetcher.MaxBodyBytes))
}

func parseXML(body []byte) (pages []string, nested []string) {
	var idx sitemapIndex
	if err := xml.Unmarshal(body, &idx); err == nil && len(idx.Sitemaps) > 0 {
		for _, s := range idx.Sitemaps {
			if loc := strings.TrimSpace(s.Loc); loc != "" {
				nested = append(nested, loc)
			}
		}
		return nil, nested
	}
	var set urlSet
	if err := xml.Unmarshal(body, &set); err == nil && len(set.URLs) > 0 {
		for _, u := range set.URLs {
			if loc := strings.TrimSpace(u.Loc); loc != "" {
				pages = append(pages, loc)
			}
		}
	}
	return pages, nil
}
