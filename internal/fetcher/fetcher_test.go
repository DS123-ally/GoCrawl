package fetcher

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryRecoveryAndLimit(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		failures   int32
		retries    int
		wantHits   int32
		wantStatus int
	}{
		{"recovers", 503, 1, 2, 2, 200},
		{"exhausted", 429, 3, 1, 2, 429},
		{"disabled", 503, 1, 0, 1, 503},
		{"permanent", 404, 3, 2, 1, 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits, waits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(5 * time.Millisecond)
				if hits.Add(1) <= tc.failures {
					w.WriteHeader(tc.status)
					return
				}
				fmt.Fprint(w, "recovered")
			}))
			defer server.Close()
			client := New(5*time.Second, "GoCrawlTest")
			client.Retries = tc.retries
			resp, err := client.FetchWithWait(context.Background(), server.URL, func(context.Context) error {
				waits.Add(1)
				return nil
			})
			if err != nil || resp.Status != tc.wantStatus || hits.Load() != tc.wantHits || waits.Load() != tc.wantHits {
				t.Fatalf("status=%d err=%v hits=%d waits=%d", resp.Status, err, hits.Load(), waits.Load())
			}
			if resp.Attempts != int(tc.wantHits) || resp.Duration < time.Duration(tc.wantHits)*5*time.Millisecond {
				t.Fatalf("attempts=%d duration=%v, want %d attempts with accumulated HTTP time", resp.Attempts, resp.Duration, tc.wantHits)
			}
		})
	}
}

func TestRetryAfterCancellation(t *testing.T) {
	for _, value := range []string{"60", time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)} {
		t.Run(value, func(t *testing.T) {
			var hits atomic.Int32
			ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
			defer cancel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Retry-After", value)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer server.Close()
			client := New(5*time.Second, "GoCrawlTest")
			client.Retries = 2
			resp, err := client.Fetch(ctx, server.URL)
			if !errors.Is(err, context.DeadlineExceeded) || hits.Load() != 1 || resp.Status != 503 {
				t.Fatalf("status=%d hits=%d err=%v", resp.Status, hits.Load(), err)
			}
			if resp.Attempts != 1 || resp.Duration < 0 {
				t.Fatalf("lost metrics during canceled backoff: %+v", resp)
			}
		})
	}
}

func TestRetryTimeout(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, "recovered")
	}))
	defer server.Close()
	client := New(100*time.Millisecond, "GoCrawlTest")
	client.Retries = 1
	resp, err := client.Fetch(context.Background(), server.URL)
	if err != nil || resp.Status != 200 || hits.Load() != 2 {
		t.Fatalf("status=%d hits=%d err=%v", resp.Status, hits.Load(), err)
	}
	if resp.Attempts != 2 || resp.Duration < 100*time.Millisecond {
		t.Fatalf("lost timed-out attempt metrics: attempts=%d duration=%v", resp.Attempts, resp.Duration)
	}
}

func TestRequestMetrics(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		time.Sleep(25 * time.Millisecond)
		fmt.Fprint(w, "body")
	}))
	defer server.Close()
	client := New(5*time.Second, "GoCrawlTest")
	resp, err := client.Fetch(context.Background(), server.URL)
	if err != nil || string(resp.Body) != "body" || resp.Attempts != 1 || resp.Duration < 25*time.Millisecond {
		t.Fatalf("attempts=%d duration=%v body=%s err=%v", resp.Attempts, resp.Duration, resp.Body, err)
	}
	resp, err = client.FetchWithWait(context.Background(), server.URL, func(context.Context) error { return context.Canceled })
	if !errors.Is(err, context.Canceled) || resp.Attempts != 0 || resp.Duration != 0 {
		t.Fatalf("unstarted request has metrics: %+v err=%v", resp, err)
	}
}

func TestFetch(t *testing.T) {
	var destinationHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, r.UserAgent())
		case "/missing":
			http.NotFound(w, r)
		case "/redirect":
			http.Redirect(w, r, "/destination", http.StatusFound)
		case "/destination":
			destinationHits.Add(1)
		case "/oversize":
			// Flush first so the response has no declared Content-Length.
			w.(http.Flusher).Flush()
			fmt.Fprint(w, strings.Repeat("x", MaxBodyBytes+1))
		}
	}))
	defer server.Close()
	client := New(5*time.Second, "GoCrawlTest")
	t.Run("success", func(t *testing.T) {
		resp, err := client.Fetch(context.Background(), server.URL+"/ok")
		if err != nil || resp.Status != 200 || resp.ContentType != "text/html" || string(resp.Body) != "GoCrawlTest" {
			t.Fatalf("unexpected response: %+v, %v", resp, err)
		}
	})
	t.Run("not found", func(t *testing.T) {
		resp, err := client.Fetch(context.Background(), server.URL+"/missing")
		if err != nil || resp.Status != 404 {
			t.Fatalf("status=%d err=%v", resp.Status, err)
		}
	})
	t.Run("redirect", func(t *testing.T) {
		resp, err := client.Fetch(context.Background(), server.URL+"/redirect")
		if err != nil || resp.Status != 302 || resp.RedirectURL != server.URL+"/destination" || destinationHits.Load() != 0 {
			t.Fatalf("unexpected redirect: %+v, %v, hits=%d", resp, err, destinationHits.Load())
		}
	})
	t.Run("oversized body", func(t *testing.T) {
		resp, err := client.Fetch(context.Background(), server.URL+"/oversize")
		if !errors.Is(err, ErrBodyTooLarge) || resp.Status != 200 || len(resp.Body) != 0 {
			t.Fatalf("status=%d bytes=%d err=%v", resp.Status, len(resp.Body), err)
		}
	})
}

func TestFetchTimeoutAndCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	t.Run("timeout", func(t *testing.T) {
		_, err := New(100*time.Millisecond, "GoCrawlTest").Fetch(context.Background(), server.URL)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected deadline error, got %v", err)
		}
	})
	t.Run("cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := New(5*time.Second, "GoCrawlTest").Fetch(ctx, server.URL)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	})
}

func TestClientCustomHeadersAndCookies(t *testing.T) {
	var gotAuth, gotUA, gotCookie string
	var gotMulti []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotUA = r.Header.Get("User-Agent")
		gotMulti = append([]string(nil), r.Header.Values("X-Tag")...)
		gotCookie = r.Header.Get("Cookie")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := New(5*time.Second, "DefaultUA")
	client.Headers = http.Header{
		"Authorization": []string{"Bearer xyz"},
		"User-Agent":    []string{"OverrideUA"},
		"X-Tag":         []string{"a", "b"},
	}
	client.Cookies = []*http.Cookie{
		{Name: "sid", Value: "123"},
		{Name: "pref", Value: "compact"},
	}
	resp, err := client.Fetch(context.Background(), server.URL)
	if err != nil || resp.Status != http.StatusOK {
		t.Fatalf("Fetch failed: status=%d err=%v", resp.Status, err)
	}
	if gotAuth != "Bearer xyz" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if gotUA != "OverrideUA" {
		t.Fatalf("User-Agent = %q", gotUA)
	}
	if len(gotMulti) != 2 || gotMulti[0] != "a" || gotMulti[1] != "b" {
		t.Fatalf("X-Tag = %#v", gotMulti)
	}
	if gotCookie != "sid=123; pref=compact" {
		t.Fatalf("Cookie = %q", gotCookie)
	}
}

func TestCustomMaxBodyBytes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strings.Repeat("a", 128)))
	}))
	defer server.Close()

	client := New(time.Second, "GoCrawlTest")
	client.MaxBodyBytes = 64
	_, err := client.Fetch(context.Background(), server.URL)
	if !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("expected ErrBodyTooLarge, got %v", err)
	}

	client.MaxBodyBytes = 256
	resp, err := client.Fetch(context.Background(), server.URL)
	if err != nil || len(resp.Body) != 128 {
		t.Fatalf("expected 128 bytes, got len=%d err=%v", len(resp.Body), err)
	}
}
