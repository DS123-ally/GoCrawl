// Package renderer fetches and renders JavaScript-driven pages using a headless Chromium browser.
package renderer

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/DS123-ally/GoCrawl/internal/fetcher"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"
)

// Options configures the headless browser renderer.
type Options struct {
	BrowserPath  string
	UserAgent    string
	Timeout      time.Duration
	Wait         time.Duration
	Headers      http.Header
	Cookies      []*http.Cookie
	MaxBodyBytes int64
}

// Renderer manages a shared headless Chromium/Edge/Chrome process for concurrent tab rendering.
type Renderer struct {
	allocCancel   context.CancelFunc
	browserCtx    context.Context
	browserCancel context.CancelFunc
	opts          Options
	active        atomic.Int64
	peak          atomic.Int64
}

// New starts a headless browser instance using BrowserPath or an auto-discovered Chromium binary.
func New(ctx context.Context, opts Options) (*Renderer, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 10 * time.Second
	}
	if opts.MaxBodyBytes <= 0 {
		opts.MaxBodyBytes = fetcher.MaxBodyBytes
	}
	execPath, err := findBrowser(opts.BrowserPath)
	if err != nil {
		return nil, err
	}
	allocOpts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(execPath),
		chromedp.Flag("headless", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
	)
	if opts.UserAgent != "" {
		allocOpts = append(allocOpts, chromedp.UserAgent(opts.UserAgent))
	}
	allocCtx, allocCancel := chromedp.NewExecAllocator(ctx, allocOpts...)
	browserCtx, browserCancel := chromedp.NewContext(allocCtx)
	if _, err := chromedp.Run(browserCtx, chromedp.Evaluate[int]("1")); err != nil {
		browserCancel()
		allocCancel()
		return nil, fmt.Errorf("start headless browser (%s): %w", execPath, err)
	}
	return &Renderer{
		allocCancel:   allocCancel,
		browserCtx:    browserCtx,
		browserCancel: browserCancel,
		opts:          opts,
	}, nil
}

// Close shuts down the headless browser process.
func (r *Renderer) Close() {
	if r == nil {
		return
	}
	if r.browserCancel != nil {
		r.browserCancel()
	}
	if r.allocCancel != nil {
		r.allocCancel()
	}
}

// PeakInFlight reports the largest number of simultaneous browser render operations.
func (r *Renderer) PeakInFlight() int {
	if r == nil {
		return 0
	}
	return int(r.peak.Load())
}

// Render navigates a headless tab to target, waits for optional hydration, and returns the rendered DOM HTML.
func (r *Renderer) Render(ctx context.Context, target string, wait func(context.Context) error) (fetcher.Response, error) {
	if ctx.Err() != nil {
		return fetcher.Response{}, ctx.Err()
	}
	if wait != nil {
		if err := wait(ctx); err != nil {
			return fetcher.Response{}, err
		}
	}
	active := r.active.Add(1)
	defer r.active.Add(-1)
	for peak := r.peak.Load(); active > peak; peak = r.peak.Load() {
		if r.peak.CompareAndSwap(peak, active) {
			break
		}
	}

	tabCtx, tabCancel := chromedp.NewContext(r.browserCtx)
	defer tabCancel()

	runCtx, runCancel := context.WithTimeout(tabCtx, r.opts.Timeout)
	defer runCancel()
	stopWatch := context.AfterFunc(ctx, runCancel)
	defer stopWatch()

	started := time.Now()
	if len(r.opts.Headers) > 0 || len(r.opts.Cookies) > 0 {
		setup := chromedp.Func(func(callCtx context.Context, t *chromedp.Target) error {
			if _, err := cdp.Call(callCtx, t, network.Enable, network.EnableParams{}); err != nil {
				return err
			}
			if len(r.opts.Headers) > 0 {
				headers := make(network.Headers, len(r.opts.Headers))
				for k, vals := range r.opts.Headers {
					if len(vals) > 0 && !strings.EqualFold(k, "User-Agent") {
						headers[k] = strings.Join(vals, ", ")
					}
				}
				if len(headers) > 0 {
					if _, err := cdp.Call(callCtx, t, network.SetExtraHTTPHeaders, network.SetExtraHTTPHeadersParams{Headers: headers}); err != nil {
						return err
					}
				}
			}
			if len(r.opts.Cookies) > 0 {
				if u, err := url.Parse(target); err == nil {
					for _, c := range r.opts.Cookies {
						if c != nil {
							if _, err := cdp.Call(callCtx, t, network.SetCookie, network.SetCookieParams{
								Name:  c.Name,
								Value: c.Value,
								URL:   u.String(),
							}); err != nil {
								return err
							}
						}
					}
				}
			}
			return nil
		})
		if err := chromedp.Do(runCtx, setup); err != nil {
			return r.renderError(ctx, runCtx, 0, time.Since(started), err)
		}
	}

	navResp, err := chromedp.Run(runCtx, chromedp.NavigateResponse(target))
	if err != nil {
		return r.renderError(ctx, runCtx, 0, time.Since(started), err)
	}

	status := http.StatusOK
	contentType := "text/html; charset=utf-8"
	if navResp != nil {
		if navResp.Status != 0 {
			status = int(navResp.Status)
		}
		if navResp.MimeType != "" {
			contentType = navResp.MimeType
		}
	}

	steps := []chromedp.Action[chromedp.Void]{
		chromedp.WaitReady(chromedp.CSS("body")),
	}
	if r.opts.Wait > 0 {
		steps = append(steps, chromedp.Sleep(r.opts.Wait))
	}
	if err := chromedp.Do(runCtx, steps...); err != nil {
		return r.renderError(ctx, runCtx, status, time.Since(started), err)
	}

	html, err := chromedp.Run(runCtx, chromedp.OuterHTML(chromedp.CSS("html")))
	dur := time.Since(started)
	if err != nil {
		return r.renderError(ctx, runCtx, status, dur, err)
	}

	res := fetcher.Response{
		Status:      status,
		ContentType: contentType,
		Attempts:    1,
		Duration:    dur,
	}
	if int64(len(html)) > r.opts.MaxBodyBytes {
		return res, fmt.Errorf("%w (limit %d bytes)", fetcher.ErrBodyTooLarge, r.opts.MaxBodyBytes)
	}
	res.Body = []byte(html)
	return res, nil
}

func (r *Renderer) renderError(ctx, runCtx context.Context, status int, dur time.Duration, err error) (fetcher.Response, error) {
	res := fetcher.Response{
		Status:   status,
		Attempts: 1,
		Duration: dur,
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return res, context.DeadlineExceeded
	}
	return res, err
}

func findBrowser(explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		if _, err := os.Stat(explicit); err != nil {
			return "", fmt.Errorf("browser-path %q: %w", explicit, err)
		}
		return explicit, nil
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		candidates = []string{
			"msedge.exe",
			"chrome.exe",
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		}
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"google-chrome",
			"chromium",
		}
	default:
		candidates = []string{
			"google-chrome",
			"chromium",
			"chromium-browser",
			"microsoft-edge",
		}
	}
	for _, candidate := range candidates {
		if strings.ContainsAny(candidate, `/\`) {
			if _, err := os.Stat(candidate); err == nil {
				return candidate, nil
			}
			continue
		}
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("no Chromium/Chrome/Edge executable found; install Chrome/Edge or pass --browser-path")
}
