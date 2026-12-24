// Package robots loads crawl rules for a single origin.
package robots

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/DS123-ally/GoCrawl/internal/fetcher"
	"github.com/DS123-ally/GoCrawl/internal/parser"
	"github.com/temoto/robotstxt"
)

// Load follows up to five redirects within the normalized seed origin.
// A failed lookup prevents page requests for this origin during the crawl.
func Load(ctx context.Context, client *fetcher.Client, origin string) (*robotstxt.RobotsData, error) {
	target := origin + "/robots.txt"
	seen := make(map[string]bool)
	for {
		if seen[target] {
			return nil, fmt.Errorf("redirect loop at %s", target)
		}
		if len(seen) > 5 {
			return nil, fmt.Errorf("too many redirects")
		}
		seen[target] = true
		resp, err := client.Fetch(ctx, target)
		if err != nil {
			return nil, err
		}
		switch {
		case resp.RedirectURL != "":
			u, err := url.Parse(resp.RedirectURL)
			if err != nil || u.User != nil || u.Scheme+"://"+parser.NormalizeHost(u) != origin {
				return nil, fmt.Errorf("redirect outside origin or invalid destination")
			}
			target = parser.Normalize(u)
		case resp.Status >= 200 && resp.Status < 300:
			return robotstxt.FromString(string(resp.Body))
		case resp.Status >= 400 && resp.Status < 500 && resp.Status != http.StatusUnauthorized &&
			resp.Status != http.StatusForbidden && resp.Status != http.StatusTooManyRequests:
			return robotstxt.FromString("")
		default:
			return nil, fmt.Errorf("HTTP %d", resp.Status)
		}
	}
}
