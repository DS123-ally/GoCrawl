// Package crawler manages concurrent crawl workers.
package crawler

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/DS123-ally/GoCrawl/internal/models"
)

// WorkResult identifies the job and its completed page result.
type WorkResult struct {
	Job  models.Job
	Page models.Result
}

// Pool has a fixed number of workers and a bounded queue of pending jobs.
// The scheduler owns Jobs: close it once no more jobs will be submitted.
// The pool closes Results after every submitted job has produced a result.
type Pool struct {
	Jobs    chan<- models.Job
	Results <-chan WorkResult
	starts  atomic.Int32
}

// StartPool starts exactly workers goroutines. Each handles one job at a time.
func StartPool(ctx context.Context, workers int, fetch func(context.Context, models.Job) models.Result) (*Pool, error) {
	if workers < 1 || fetch == nil {
		return nil, fmt.Errorf("worker pool requires at least one worker and a fetch function")
	}
	jobs := make(chan models.Job, workers)
	results := make(chan WorkResult)
	pool := &Pool{Jobs: jobs, Results: results}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pool.starts.Add(1)
			for job := range jobs {
				var page models.Result
				if err := ctx.Err(); err != nil {
					page = models.Result{URL: job.URL, Depth: job.Depth, Error: err.Error()}
				} else {
					page = fetch(ctx, job)
				}
				results <- WorkResult{Job: job, Page: page}
			}
		}()
	}
	go func() {
		wg.Wait()
		close(results)
	}()
	return pool, nil
}
