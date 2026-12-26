// Package fetcher performs bounded HTTP requests without following redirects.
package fetcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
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
	RetryAfter  string
	Attempts    int
	// Duration totals time spent in HTTP attempts, including response reads.
	Duration time.Duration
}

// Client reuses a single HTTP client across goroutines.
type Client struct {
	http      *http.Client
	userAgent string
	// Retries is the maximum number of additional attempts. Set before use.
	Retries int
	// MaxBodyBytes caps response body reads per request. Zero defaults to MaxBodyBytes.
	MaxBodyBytes int64
	// Headers and Cookies are applied to every outgoing request. Set before use.
	Headers http.Header
	Cookies []*http.Cookie
	active  atomic.Int64
	peak    atomic.Int64
}

// PeakInFlight reports the largest number of simultaneous HTTP attempts.
// Requests remain active until their response bodies have been consumed.
func (c *Client) PeakInFlight() int {
	return int(c.peak.Load())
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

// Fetch retrieves a URL with configured retries. HTTP status codes are returned as data, while
// transport errors, unreadable bodies and oversized bodies return errors.
func (c *Client) Fetch(ctx context.Context, target string) (Response, error) {
	return c.FetchWithWait(ctx, target, nil)
}

// FetchWithWait applies the origin's request limit before each attempt.
func (c *Client) FetchWithWait(ctx context.Context, target string, wait func(context.Context) error) (Response, error) {
	var result Response
	var err error
	var attempts int
	var duration time.Duration
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if wait != nil {
			if err := wait(ctx); err != nil {
				return result, err
			}
		}
		result, err = c.fetchOnce(ctx, target)
		attempts += result.Attempts
		duration += result.Duration
		result.Attempts, result.Duration = attempts, duration
		if attempt >= c.Retries || !retryable(result, err) || ctx.Err() != nil {
			return result, err
		}
		delay := time.Second << min(attempt, 5)
		if seconds, parseErr := strconv.ParseInt(result.RetryAfter, 10, 64); parseErr == nil && seconds > 0 {
			// Saturate to avoid overflow for unusually large server values.
			delay = max(delay, time.Duration(min(seconds, int64((1<<63-1)/int64(time.Second))))*time.Second)
		} else if date, parseErr := http.ParseTime(result.RetryAfter); parseErr == nil {
			delay = max(delay, time.Until(date))
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return result, ctx.Err()
		case <-timer.C:
		}
	}
}

func retryable(resp Response, err error) bool {
	if err != nil {
		var netErr net.Error
		return (errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary())) ||
			errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF)
	}
	switch resp.Status {
	case 408, 429, 500, 502, 503, 504:
		return true
	}
	return false
}

func (c *Client) fetchOnce(ctx context.Context, target string) (result Response, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Response{}, err
	}
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return Response{}, fmt.Errorf("unsupported URL scheme %q", req.URL.Scheme)
	}
	req.Header.Set("User-Agent", c.userAgent)
	for name, values := range c.Headers {
		if strings.EqualFold(name, "User-Agent") && len(values) > 0 {
			req.Header.Set("User-Agent", values[len(values)-1])
			continue
		}
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	for _, cookie := range c.Cookies {
		if cookie != nil {
			req.AddCookie(cookie)
		}
	}
	active := c.active.Add(1)
	defer c.active.Add(-1)
	for peak := c.peak.Load(); active > peak; peak = c.peak.Load() {
		if c.peak.CompareAndSwap(peak, active) {
			break
		}
	}
	result.Attempts = 1
	started := time.Now()
	defer func() { result.Duration = time.Since(started) }()
	resp, err := c.http.Do(req)
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()
	result.Status = resp.StatusCode
	result.ContentType = resp.Header.Get("Content-Type")
	result.RetryAfter = resp.Header.Get("Retry-After")
	switch resp.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		location, err := resp.Location()
		if err != nil {
			return result, fmt.Errorf("redirect location: %w", err)
		}
		result.RedirectURL = location.String()
		return result, nil
	}
	limit := c.maxBodyBytes()
	if resp.ContentLength > limit {
		return result, bodyTooLargeError(limit)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return result, err
	}
	if int64(len(body)) > limit {
		return result, bodyTooLargeError(limit)
	}
	result.Body = body
	return result, nil
}

func (c *Client) maxBodyBytes() int64 {
	if c.MaxBodyBytes > 0 {
		return c.MaxBodyBytes
	}
	return MaxBodyBytes
}

func bodyTooLargeError(limit int64) error {
	if limit == MaxBodyBytes {
		return ErrBodyTooLarge
	}
	return fmt.Errorf("%w (limit %d bytes)", ErrBodyTooLarge, limit)
}
