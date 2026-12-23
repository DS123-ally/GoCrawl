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
