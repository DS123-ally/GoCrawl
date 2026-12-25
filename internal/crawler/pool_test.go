package crawler

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DS123-ally/GoCrawl/internal/fetcher"
	"github.com/DS123-ally/GoCrawl/internal/models"
)

func TestWorkerLimit(t *testing.T) {
	const workers = 5
	const total = 100
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var active, peak, completed atomic.Int32
	var releaseOnce sync.Once
	barrier := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); current > old; old = peak.Load() {
			if peak.CompareAndSwap(old, current) {
				break
			}
		}
		if current >= workers {
			releaseOnce.Do(func() { close(barrier) })
		}
		select {
		case <-barrier:
			w.WriteHeader(http.StatusOK)
			completed.Add(1)
		case <-ctx.Done():
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	client := fetcher.New(15*time.Second, "GoCrawlTest")
	pool, err := StartPool(ctx, workers, func(ctx context.Context, job models.Job) models.Result {
		resp, err := client.Fetch(ctx, job.URL)
		page := models.Result{URL: job.URL, Depth: job.Depth, Status: resp.Status}
		if err != nil {
			page.Error = err.Error()
		}
		return page
	})
	if err != nil {
		t.Fatal(err)
	}
	if cap(pool.Jobs) != workers {
		t.Errorf("jobs buffer = %d, want %d", cap(pool.Jobs), workers)
	}
	go func() {
		defer close(pool.Jobs)
		for i := 0; i < total; i++ {
			select {
			case pool.Jobs <- models.Job{URL: fmt.Sprintf("%s/page/%d", server.URL, i)}:
			case <-ctx.Done():
				return
			}
		}
	}()
	seen := make(map[string]bool)
	for result := range pool.Results {
		if result.Page.Error != "" || result.Page.Status != http.StatusOK || seen[result.Job.URL] {
			t.Errorf("unexpected result: %+v", result)
		}
		seen[result.Job.URL] = true
	}
	if peak.Load() != workers || completed.Load() != total || active.Load() != 0 || len(seen) != total || pool.starts.Load() != workers {
		t.Fatalf("peak=%d completed=%d active=%d unique=%d starts=%d; want %d,%d,0,%d,%d", peak.Load(), completed.Load(), active.Load(), len(seen), pool.starts.Load(), workers, total, total, workers)
	}
	t.Logf("workers=%d jobs=%d observed peak=%d", pool.starts.Load(), len(seen), peak.Load())
	if client.PeakInFlight() != workers {
		t.Fatalf("HTTP peak=%d, want %d", client.PeakInFlight(), workers)
	}
}

func TestCancellationDrainsQueuedJobs(t *testing.T) {
	const workers = 2
	const total = 100
	deadline, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	ctx, cancel := context.WithCancel(deadline)
	defer cancel()
	var calls atomic.Int32
	pool, err := StartPool(ctx, workers, func(ctx context.Context, job models.Job) models.Result {
		if calls.Add(1) == workers {
			cancel()
		}
		<-ctx.Done()
		return models.Result{URL: job.URL, Depth: job.Depth, Error: ctx.Err().Error()}
	})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(pool.Jobs)
		for i := 0; i < total; i++ {
			// Submit the remaining jobs after cancellation to verify pool draining.
			select {
			case pool.Jobs <- models.Job{URL: fmt.Sprintf("https://example.com/%d", i), Depth: 1}:
			case <-deadline.Done():
				return
			}
		}
	}()
	seen := make(map[string]bool)
	for {
		select {
		case result, open := <-pool.Results:
			if !open {
				if len(seen) != total || calls.Load() != workers || pool.starts.Load() != workers {
					t.Fatalf("results=%d fetches=%d starts=%d, want %d,%d,%d", len(seen), calls.Load(), pool.starts.Load(), total, workers, workers)
				}
				return
			}
			if seen[result.Job.URL] || result.Page.URL != result.Job.URL || result.Page.Depth != 1 || result.Page.Error != context.Canceled.Error() {
				t.Errorf("unexpected canceled result: %+v", result)
			}
			seen[result.Job.URL] = true
		case <-deadline.Done():
			t.Fatal("worker pool did not drain canceled jobs and close its result channel")
		}
	}
}
