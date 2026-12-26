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

const (
	// PolicyStrict blocks an origin when robots.txt cannot be retrieved or returns 401/403/429/5xx.
	PolicyStrict = "strict"
	// PolicyAllowOnError falls back to allowing all paths when robots.txt fails to load.
	PolicyAllowOnError = "allow-on-error"
	// PolicyIgnore skips fetching robots.txt and allows all paths.
	PolicyIgnore = "ignore"
)

// Load follows up to five redirects within the normalized seed origin using strict error handling.
// A failed lookup prevents page requests for this origin during the crawl.
func Load(ctx context.Context, client *fetcher.Client, origin string) (*robotstxt.RobotsData, error) {
	return LoadWithPolicy(ctx, client, origin, PolicyStrict)
}

// LoadWithPolicy loads robots.txt for an origin according to policy (strict, allow-on-error, or ignore).
func LoadWithPolicy(ctx context.Context, client *fetcher.Client, origin, policy string) (*robotstxt.RobotsData, error) {
	if policy == PolicyIgnore {
		return robotstxt.FromString("")
	}
	allowFallback := policy == PolicyAllowOnError
	target := origin + "/robots.txt"
	seen := make(map[string]bool)
	for {
		if seen[target] {
			if allowFallback {
				return robotstxt.FromString("")
			}
			return nil, fmt.Errorf("redirect loop at %s", target)
		}
		if len(seen) > 5 {
			if allowFallback {
				return robotstxt.FromString("")
			}
			return nil, fmt.Errorf("too many redirects")
		}
		seen[target] = true
		resp, err := client.Fetch(ctx, target)
		if err != nil {
			if allowFallback && ctx.Err() == nil {
				return robotstxt.FromString("")
			}
			return nil, err
		}
		switch {
		case resp.RedirectURL != "":
			u, err := url.Parse(resp.RedirectURL)
			if err != nil || u.User != nil || u.Scheme+"://"+parser.NormalizeHost(u) != origin {
				if allowFallback {
					return robotstxt.FromString("")
				}
				return nil, fmt.Errorf("redirect outside origin or invalid destination")
			}
			target = parser.Normalize(u)
		case resp.Status >= 200 && resp.Status < 300:
			return robotstxt.FromString(string(resp.Body))
		case resp.Status >= 400 && resp.Status < 500 && resp.Status != http.StatusUnauthorized &&
			resp.Status != http.StatusForbidden && resp.Status != http.StatusTooManyRequests:
			return robotstxt.FromString("")
		default:
			if allowFallback {
				return robotstxt.FromString("")
			}
			return nil, fmt.Errorf("HTTP %d", resp.Status)
		}
	}
}
