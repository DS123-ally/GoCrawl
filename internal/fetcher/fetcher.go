// Package fetcher performs bounded HTTP requests without following redirects.
package fetcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const MaxBodyBytes = 5 * 1024 * 1024

var ErrBodyTooLarge = errors.New("response body exceeds 5 MiB")

// Response carries HTTP metadata even when reading the body fails.
type Response struct {
	Status      int
	ContentType string
	RedirectURL string
	Body        []byte
}

// Client reuses a single HTTP client across goroutines.
type Client struct {
	http      *http.Client
	userAgent string
}

func New(timeout time.Duration, userAgent string) *Client {
	return &Client{
		http: &http.Client{
			Timeout: timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		userAgent: userAgent,
	}
}

// Fetch issues one request. HTTP status codes are returned as data, while
// transport errors, unreadable bodies and oversized bodies return errors.
func (c *Client) Fetch(ctx context.Context, target string) (Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Response{}, err
	}
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return Response{}, fmt.Errorf("unsupported URL scheme %q", req.URL.Scheme)
	}
	req.Header.Set("User-Agent", c.userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	result := Response{Status: resp.StatusCode, ContentType: resp.Header.Get("Content-Type")}
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		location, err := resp.Location()
		if err != nil {
			return result, fmt.Errorf("redirect location: %w", err)
		}
		result.RedirectURL = location.String()
		return result, nil
	}
	if resp.ContentLength > MaxBodyBytes {
		return result, ErrBodyTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxBodyBytes+1))
	if err != nil {
		return result, err
	}
	if len(body) > MaxBodyBytes {
		return result, ErrBodyTooLarge
	}
	result.Body = body
	return result, nil
}
